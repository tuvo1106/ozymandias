#!/usr/bin/env python3
"""Checks the comments a change adds or touches against ADR-0068.

    scripts/check-comments.py --staged      what is about to be committed
    scripts/check-comments.py BASE          the working tree against BASE

A comment block with no changed line is never reported, so old code complies when
someone edits it. Whether a comment only narrates the code is left to review.
"""

import io
import re
import subprocess
import sys
import tokenize

MAX_BODY_LINES = 5

HISTORY = re.compile(
    r"\b(?:it|this|that|which|they|there|these|comment|test|check|code|version) used to\b"
    r"|\bpreviously\b|\b(?:first|earlier|previous|old) version of (?:this|the)\b"
    r"|\breview (?:round|found|caught)|\ba review\b|\bwas a bug\b|\bbefore this (?:pr|change|commit|fix)\b",
    re.I,
)
UNLINKED = re.compile(r"\b(?:TODO|FIXME|XXX|HACK)\b|(?i:\bwork-?arounds?\b|\btemporary (?:fix|hack)\b)")
LINK = re.compile(r"#\d+|https?://|ADR-\d{4}")

SLASH = {"go", "ts", "tsx", "js", "mjs", "cjs", "css"}
HASH = {"sh", "yml", "yaml"}
CHECKED = SLASH | HASH | {"py"}


def scan_slash(src, ext):
    """Splits C-like source into comments and code.

    Returns [(first line, text, whole_line)] and the source with comments and the
    contents of strings blanked, so that what is left can be searched for braces.
    """
    comments, code, i, n = [], list(src), 0, len(src)

    def blank(a, b):
        for k in range(a, min(b, n)):
            if code[k] != "\n":
                code[k] = " "

    def string_end(k):
        quote = src[k]
        k += 1
        while k < n and src[k] != quote and (quote == "`" or src[k] != "\n"):
            if src[k] == "\\" and not (ext == "go" and quote == "`"):
                k += 1
            elif quote == "`" and ext != "go" and src.startswith("${", k):
                depth, k = 1, k + 2
                while k < n and depth:
                    if src[k] in "\"'`":
                        k = string_end(k) - 1
                    depth += {"{": 1, "}": -1}.get(src[k], 0) if k < n else 0
                    k += 1
                continue
            k += 1
        return k + 1

    while i < n:
        c, two = src[i], src[i : i + 2]
        before = src[src.rfind("\n", 0, i) + 1 : i]
        if two == "/*" or (two == "//" and ext != "css" and (not before or before[-1].isspace() or before[-1] in ";{},)")):
            end = src.find("*/", i + 2) + 2 if two == "/*" else src.find("\n", i)
            if end <= 1:
                end = n
            text = src[i:end]
            whole = not before.strip(" \t{")
            comments.append((src.count("\n", 0, i) + 1, text, whole))
            blank(i, end)
            i = end
        elif c == "'" and ext == "tsx" and before[-1:].isalnum():
            i += 1  # an apostrophe in JSX text
        elif c in "\"'" or (c == "`" and ext != "css"):
            end = string_end(i)
            blank(i + 1, end - 1)
            i = end
        elif c == "/" and src[i + 1 : i + 2] != ">" and ext not in ("go", "css") and re.search(r"(?:^|[(,=:\[!&|?{};]|\breturn)\s*$", before):
            m = re.compile(r"/(?:\\.|\[(?:\\.|[^\]\n])*\]|[^/\\\n\[])+/").match(src, i)
            end = m.end() if m else i + 1
            blank(i, end)
            i = end
        else:
            i += 1
    return comments, "".join(code)


def go_bodies(code):
    """The lines inside Go functions. gofmt puts a function's `func` and closing brace at column 0."""
    body, inside = set(), False
    for n, line in enumerate(code.splitlines(), 1):
        if inside and line.startswith("}"):
            inside = False
        elif inside:
            body.add(n)
        elif line.startswith("func ") and not line.rstrip().endswith("}"):
            inside = True
    return body


def js_bodies(code):
    """The lines inside JavaScript functions: those under a brace that follows `=>` or a parameter list."""
    body, stack, line, since = set(), [], 1, 0
    in_type = False  # the last closed brace was part of a return type: `f(): { a: string } {`
    for i, c in enumerate(code):
        if c == "\n":
            line += 1
            if any(function for function, _ in stack):
                body.add(line)
        elif c == "{":
            head = code[since:i]
            returns = bool(re.search(r"\)\s*:(?:[^=;]|=>)*$", head)) or (in_type and bool(re.fullmatch(r"[\s>\[\]|&]*(?:null|undefined)?\s*>?\s*", head)))
            stack.append((returns or bool(re.search(r"(?:=>\s*\(?|\))\s*$", head)), returns))
            since = i + 1
        elif c == "}":
            in_type = stack.pop()[1] if stack else False
            since = i + 1
    return body


def scan_python(src):
    """Like `scan`. By tokens and not `ast`, which rejects syntax newer than the Python that runs this."""
    comments, body = [], set()
    functions = []  # columns of the functions around the current line
    start = None  # the first token of the current statement
    for t in tokenize.generate_tokens(io.StringIO(src).readline):
        row, col = t.start
        if t.type == tokenize.COMMENT:
            comments.append((row, t.string, not t.line[:col].strip()))
            if any(col > f for f in functions):
                body.add(row)
        elif t.type == tokenize.NEWLINE:
            if start and re.match(r"(?:async\s+)?def\b", start.line[start.start[1] :]):
                functions.append(start.start[1])
            start = None
        elif start is None and t.type not in (tokenize.NL, tokenize.INDENT, tokenize.DEDENT, tokenize.ENDMARKER):
            start = t
            functions = [f for f in functions if col > f]
    return comments, body


def scan_hash(src, ext):
    """The comments of a shell or YAML file, leaving out heredocs and a `#` inside quotes on one line."""
    found, heredoc = [], None
    for n, line in enumerate(src.splitlines(), 1):
        if heredoc:
            heredoc = None if line.strip() == heredoc else heredoc
            continue
        code = re.sub(r"""\\.|"(?:\\.|[^"\\])*"|'[^']*'""", lambda m: "_" * len(m.group()), line)
        if m := re.match(r"\s*#(?!!)", line):
            found.append((n, line[m.end() - 1 :], True))
        elif m := re.search(r"\s#\s", code):
            code = code[: m.start()]
            found.append((n, line[m.start() + 1 :], False))
        if ext == "sh" and not re.match(r"\s*#", line) and (m := re.search(r"<<-?\s*([\"']?)(\w+)\1", line)) and "<<" in code:
            heredoc = m.group(2)
    return found


def scan(src, ext):
    """Returns [(first line, text, whole_line)] and the set of lines inside functions."""
    if ext == "py":
        return scan_python(src)
    if ext in SLASH:
        comments, code = scan_slash(src, ext)
        return comments, go_bodies(code) if ext == "go" else js_bodies(code) if ext != "css" else set()
    return scan_hash(src, ext), set()


def blocks(comments):
    """Joins whole-line comments on consecutive lines. Yields (first line, last line, lines of text)."""
    first = last = None
    texts = []
    for n, raw, whole in comments:
        lines = [re.sub(r"^\s*(?:/\*+|//|\*/|\*(?=\s|$)|#)|\*+/\s*$", "", t).strip() for t in raw.split("\n")]
        if first is not None and whole and n == last + 1:
            texts += lines
        else:
            if first is not None:
                yield first, last, texts
            first, texts = n, lines
        last = n + len(lines) - 1 if whole else -1
        if not whole:
            yield first, n + len(lines) - 1, texts
            first = None
    if first is not None:
        yield first, last, texts


def check(path, content, changed):
    """Yields (line, message) for each touched comment block of a file that breaks a rule."""
    ext = path.rsplit(".", 1)[-1]
    if ext not in CHECKED:
        return
    comments, body = scan(content, ext)
    for first, last, texts in blocks(comments):
        if not changed & set(range(first, last + 1)):
            continue
        text = " ".join(texts)
        if m := HISTORY.search(text):
            yield first, f'"{m.group(0)}": say what is true now; history goes in the commit or an ADR'
        if (m := UNLINKED.search(text)) and not LINK.search(text):
            yield first, f'"{m.group(0)}" without a link: fix it, or open an issue and link it'
        if len(texts) > 1 and not texts[0]:
            texts = texts[1:]
        if len(texts) > 1 and not texts[-1]:
            texts = texts[:-1]
        if len(texts) > MAX_BODY_LINES and first in body:
            yield first, f"{len(texts)} lines inside a function (at most {MAX_BODY_LINES}): move the reasoning to its doc comment or an ADR"


def git(*args):
    return subprocess.run(["git", "-c", "core.quotePath=false", *args], check=True, capture_output=True, encoding="utf-8", errors="replace").stdout


def changed_lines(diff):
    """Maps each path of a `git diff -U0` to the line numbers it adds."""
    files, path = {}, None
    for line in diff.splitlines():
        if line.startswith("+++ "):
            path = line[6:].rstrip("\t").strip('"') if line.startswith("+++ b/") else None
        elif path and (m := re.match(r"@@ -\S+ \+(\d+)(?:,(\d+))? @@", line)):
            first, n = int(m.group(1)), int(m.group(2) or 1)
            # A deletion touches the lines on both sides of it.
            files.setdefault(path, set()).update(range(first, first + n) if n else (first, first + 1))
    return files


def main(argv):
    if len(argv) != 2:
        sys.exit(__doc__)
    staged = argv[1] == "--staged"
    diff = git("diff", "-U0", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", "--diff-filter=d", "--cached" if staged else argv[1], "--", *(f":/*.{e}" for e in sorted(CHECKED)))
    root = git("rev-parse", "--show-toplevel").strip()
    bad = 0
    for path, changed in sorted(changed_lines(diff).items()):
        if path.startswith("scripts/check-comments"):
            continue  # this check and its test spell out what they reject
        if staged:
            content = git("show", f":{path}")
        else:
            with open(f"{root}/{path}", encoding="utf-8", errors="replace") as f:
                content = f.read()
        for line, message in check(path, content, changed):
            print(f"✗ {path}:{line}: {message}")
            bad += 1
    if bad:
        sys.exit(f"{bad} comment(s) break ADR-0068 (AGENTS.md, Comments)")
    print("✓ comment checks passed")


if __name__ == "__main__":
    main(sys.argv)
