#!/usr/bin/env python3
"""Tests for scripts/check-comments.py. Run by `make comments-check`."""

import importlib.util
import pathlib
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).with_name("check-comments.py")
spec = importlib.util.spec_from_file_location("check_comments", SCRIPT)
cc = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(cc)


def found(path, content, changed=None):
    n = len(content.splitlines())
    return [m for _, m in cc.check(path, content, set(range(1, n + 1)) if changed is None else changed)]


def block(n, indent, mark="//"):
    return "".join(f"{indent}{mark} why {i}\n" for i in range(n))


class History(unittest.TestCase):
    def test_reported_in_every_language(self):
        for path, src in {
            "a.go": "// It used to return nil.\nvar x int\n",
            "a.ts": "/**\n * A review found this\n */\nexport const x = 1\n",
            "a.py": "x = 1  # previously 2\n",
            "a.sh": "# the first version of this looped\n",
            "ci.yml": "# before this PR it was serial\n",
        }.items():
            self.assertEqual(len(found(path, src)), 1, path)

    def test_wrapped_over_two_lines(self):
        self.assertEqual(len(found("a.go", "// The comment used\n// to say so.\nvar x int\n")), 1)

    def test_present_tense_and_code_are_fine(self):
        for path, src in {
            "a.go": '// Used to compute the rate. The file is no longer listed.\nvar x = "it used to"\n',
            "a.sh": "#!/bin/sh\necho 'a review'\n",
            "a.md": "It used to.\n",
        }.items():
            self.assertEqual(found(path, src), [], path)


class Unlinked(unittest.TestCase):
    def test_needs_a_link(self):
        for word in ("TODO", "FIXME", "HACK", "workaround", "Work-around", "Temporary fix"):
            self.assertEqual(len(found("a.go", f"// {word}: later\n")), 1, word)
            for link in ("#12", "ADR-0068", "https://go.dev/issue/1"):
                self.assertEqual(found("a.go", f"// {word}: see {link}\n"), [], (word, link))


    def test_a_link_in_the_next_comment_does_not_count(self):
        for path, src in {"a.go": "var x int // TODO later\n// y is #12.\nvar y int\n", "a.py": "x = 1  # TODO later\n# y is #12.\ny = 1\n"}.items():
            self.assertEqual(len(found(path, src)), 1, path)


class Length(unittest.TestCase):
    def test_limit_inside_a_function(self):
        go = "func f(\n\ta int,\n) {{\n{}\tx()\n}}\n"
        self.assertEqual(found("a.go", go.format(block(5, "\t"))), [])
        self.assertEqual(len(found("a.go", go.format(block(6, "\t")))), 1)
        self.assertEqual(len(found("a.ts", f"export function f() {{\n{block(6, '  ')}}}\n")), 1)
        self.assertEqual(len(found("a.py", f"def f():\n{block(6, '    ', '#')}    pass\n")), 1)

    def test_docs_may_be_longer(self):
        for path, src in {
            "a.go": block(20, "") + "func F() {}\n\ntype T struct {\n" + block(20, "\t") + "\tA int\n}\n",
            "a.ts": "export interface T {\n  /**\n" + "   * why\n" * 20 + "   */\n  a: string\n}\n",
            "deploy.yaml": "a:\n" + block(20, "  ", "#") + "  b: 1\n",
        }.items():
            self.assertEqual(found(path, src), [], path)


    def test_data_is_not_a_function(self):
        for path, src in {
            "a.ts": "export interface T {\n" + block(6, "  ") + "  a: string\n}\nexport const X = {\n" + block(6, "  ") + "  a: 1,\n}\n",
            "b.py": "def f():\n    pass\n\n\nclass A:\n" + block(6, "    ", "#") + "    a = 1\n",
            "c.ts": "function f(): string {\n  return a\n}\n\nexport interface T {\n" + block(6, "  ") + "  a: string\n}\n",
            "b.ts": "export class A {\n" + block(6, "  ") + "  a = 1\n}\n",
            "a.py": "class A:\n    def f(self):\n        pass\n\n" + block(6, "    ", "#") + "    a = 1\n",
        }.items():
            self.assertEqual(found(path, src), [], path)

    def test_every_kind_of_function(self):
        for path, src in {
            "label.go": "func f() {\nouter:\n\tfor {\n" + block(6, "\t\t") + "\t}\n}\n",
            "raw.go": "func f() {\n\ts := `\nvar x\n}\n`\n" + block(6, "\t") + "\tg(s)\n}\n",
            "after.go": "func f() {}\n\nfunc g() {\n" + block(6, "\t") + "}\n",
            "method.ts": "class A {\n  f(a: string): Map<string, number> {\n" + block(6, "    ") + "  }\n}\n",
            "returns.ts": "function f(a: number): { a: string; b: { c: number } } {\n" + block(6, "  ") + "}\n",
            "callback.ts": "function f(): () => void {\n" + block(6, "  ") + "}\n",
            "tag.tsx": "function F() {\n  g(<p><A b={c} />{/* x */}</p>)\n" + block(6, "  ") + "}\n",
            "text.tsx": "function F() {\n  g(<p>Don't {xs.map((x) => {\n    h(x)\n  })}</p>)\n" + block(6, "  ") + "}\n",
            "generic.ts": "async function f(): Promise<{ a: string }> {\n" + block(6, "  ") + "}\n",
            "object.ts": "const f = () => ({\n" + block(6, "  ") + "  a: 1,\n})\n",
            "newer.py": "type A = int\nasync def f[T](a: T):\n    x = 1\n" + block(6, "    ", "#"),
            "arrow.tsx": "export const f = (a: string) => {\n  if (a) {\n" + block(6, "    ") + "  }\n}\n",
            "regex.ts": "function f() {\n  g(/[`'\"}]/)\n" + block(6, "  ") + "}\n",
            "template.ts": "function f() {\n  g(`a ${h({ b: `}` })} }`)\n" + block(6, "  ") + "}\n",
            "block.ts": "function f() {\n  /*\n" + "   * why\n" * 6 + "   */\n  g()\n}\n",
            "bare.go": "func f() {\n\t/*\n" + "\t\twhy\n" * 6 + "\t*/\n}\n",
            "a.py": "def f(\n    a,\n) -> None:\n    if a:\n" + block(6, "        ", "#") + "        pass\n",
        }.items():
            self.assertEqual(len(found(path, src)), 1, path)

    def test_delimiters_are_not_counted(self):
        self.assertEqual(found("a.ts", "function f() {\n  /*\n" + "   * why\n" * 5 + "   */\n}\n"), [])


class Syntax(unittest.TestCase):
    def test_block_and_jsx_comments(self):
        for path, src in {
            "a.go": "/*\nThis used to be.\n*/\nvar x int\n",
            "a.css": ".a {\n  /* This used to be. */\n  color: red;\n}\n",
            "b.tsx": "const a = <p>Don't <A b={c} />{/* TODO later */}</p>\n",
            "eof.py": "x = 1\n# TODO later",
            "a.sh": "cat <<EOF\n# TODO text\nEOF\necho 'a' # TODO later\n",
            "a.tsx": "const a = (\n  <p>\n    {/* TODO later */}\n    don't\n  </p>\n)\n",
        }.items():
            self.assertEqual(len(found(path, src)), 1, path)

    def test_strings_are_not_comments(self):
        for path, src in {
            "a.go": 'var a = "x // it used to"\nvar b = `\n// it used to\n`\n',
            "a.ts": "const a = 'x // it used to'\nconst b = `\n// it used to ${c}\n`\nconst u = `https://a`\n",
            "a.sh": 'echo "see # TODO x"\ncat >f <<-\'EOF\'\n# previously x\nEOF\necho \'it # used to\'\n',
            "a.yaml": "a: 'x # TODO x'\n",
            "a.py": 'a = "x # it used to"\nb = """\n# it used to\n"""\n',
        }.items():
            self.assertEqual(found(path, src), [], path)


class Changed(unittest.TestCase):
    def test_only_touched_blocks(self):
        src = "// It used to a.\nvar a int\n\n// It used to b.\n// More.\nvar b int\n"
        self.assertEqual(found("a.go", src, {2, 6}), [])
        self.assertEqual(len(found("a.go", src, {5})), 1)

    def test_against_git(self):
        with tempfile.TemporaryDirectory() as d:

            def run(*args):
                return subprocess.run(args, cwd=d, capture_output=True, encoding="utf-8")

            def git(*args):
                r = run("git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args)
                self.assertEqual(r.returncode, 0, r.stderr)

            f = pathlib.Path(d, "a b.go")
            git("init", "-q")
            pathlib.Path(d, "latin1.txt").write_bytes(b"caf\xe9 it used to\n")
            f.write_text("package a\n\n// It used to a.\nvar a int\n")
            git("add", ".")
            git("commit", "-qm", "old")
            f.write_text(f.read_text() + "\nvar b int\n")
            pathlib.Path(d, "latin1.txt").write_bytes(b"th\xe9 it used to\n")
            pathlib.Path(d, "latin1.go").write_bytes(b"package a\n\n// caf\xe9\nvar c int\n")
            git("add", ".")
            r = run(sys.executable, SCRIPT, "--staged")
            self.assertEqual(r.returncode, 0, r.stderr)
            f.write_text(f.read_text() + "\n// It used to c.\nvar c int\n")
            self.assertEqual(run(sys.executable, SCRIPT, "--staged").returncode, 0, "not staged yet")
            r = run(sys.executable, SCRIPT, "HEAD")
            self.assertEqual((r.returncode, "a b.go:8:" in r.stdout), (1, True), r.stdout + r.stderr)
            git("add", ".")
            f.write_text("package a\n\n// It used to a.\nvar a int\n")
            self.assertEqual(run(sys.executable, SCRIPT, "--staged").returncode, 1, "fixed, but not staged")
            pathlib.Path(d, "café.go").write_text("// TODO x\n")
            g = pathlib.Path(d, "g.go")
            g.write_text("package a\n\nfunc f() {\n" + block(3, "\t") + "\tx()\n" + block(3, "\t") + "}\n")
            git("add", ".")
            self.assertIn("café.go:1:", run(sys.executable, SCRIPT, "--staged").stdout)
            git("commit", "-qm", "more")
            g.write_text(g.read_text().replace("\tx()\n", ""))
            self.assertIn("g.go:4: 6 lines", run(sys.executable, SCRIPT, "HEAD").stdout)
            self.assertNotEqual(run(sys.executable, SCRIPT, "no-such-ref").returncode, 0)


if __name__ == "__main__":
    unittest.main()
