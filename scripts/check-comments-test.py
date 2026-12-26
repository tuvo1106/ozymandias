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
        for word in ("TODO", "FIXME", "HACK", "workaround", "work-around"):
            self.assertEqual(len(found("a.go", f"// {word}: later\n")), 1, word)
            for link in ("#12", "ADR-0068", "https://go.dev/issue/1"):
                self.assertEqual(found("a.go", f"// {word}: see {link}\n"), [], (word, link))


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


class Changed(unittest.TestCase):
    def test_only_touched_blocks(self):
        src = "// It used to a.\nvar a int\n\n// It used to b.\n// More.\nvar b int\n"
        self.assertEqual(found("a.go", src, {2, 6}), [])
        self.assertEqual(len(found("a.go", src, {5})), 1)

    def test_against_git(self):
        with tempfile.TemporaryDirectory() as d:

            def run(*args):
                return subprocess.run(args, cwd=d, capture_output=True, text=True)

            def git(*args):
                r = run("git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args)
                self.assertEqual(r.returncode, 0, r.stderr)

            f = pathlib.Path(d, "a b.go")
            git("init", "-q")
            f.write_text("package a\n\n// It used to a.\nvar a int\n")
            git("add", ".")
            git("commit", "-qm", "old")
            f.write_text(f.read_text() + "\nvar b int\n")
            git("add", ".")
            self.assertEqual(run(sys.executable, SCRIPT, "--staged").returncode, 0)
            f.write_text(f.read_text() + "\n// It used to c.\nvar c int\n")
            self.assertEqual(run(sys.executable, SCRIPT, "--staged").returncode, 0, "not staged yet")
            r = run(sys.executable, SCRIPT, "HEAD")
            self.assertEqual((r.returncode, "a b.go:8:" in r.stdout), (1, True), r.stdout + r.stderr)
            git("add", ".")
            f.write_text("package a\n\n// It used to a.\nvar a int\n")
            self.assertEqual(run(sys.executable, SCRIPT, "--staged").returncode, 1, "fixed, but not staged")
            self.assertNotEqual(run(sys.executable, SCRIPT, "no-such-ref").returncode, 0)


if __name__ == "__main__":
    unittest.main()
