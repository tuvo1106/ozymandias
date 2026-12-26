#!/usr/bin/env python3
"""Checks the comments a change adds or touches against ADR-0068.

    scripts/check-comments.py --staged      what is about to be committed
    scripts/check-comments.py BASE          the working tree against BASE

A comment block with no changed line is never reported, so old code complies when
someone edits it. Whether a comment only narrates the code is left to review.
"""

import re
import subprocess
import sys

MAX_BODY_LINES = 5

HISTORY = re.compile(
    r"\b(?:it|this|that|which|they|there|these|comment|test|check|code|version) used to\b"
    r"|\bpreviously\b|\b(?:first|earlier|previous|old) version of (?:this|the)\b"
    r"|\breview (?:round|found|caught)|\ba review\b|\bwas a bug\b|\bbefore this (?:pr|change|commit|fix)\b",
    re.I,
)
UNLINKED = re.compile(r"\b(?:TODO|FIXME|XXX|HACK)\b|\bwork-?arounds?\b|\btemporary (?:fix|hack)\b")
LINK = re.compile(r"#\d+|https?://|ADR-\d{4}")

SLASH = {"go", "ts", "tsx", "js", "mjs", "cjs", "css"}
HASH = {"py", "sh", "yml", "yaml"}


def comment_text(line, ext):
    """Returns (text, whole_line) for a line's comment, or None. A trailing comment is not whole-line."""
    if ext in SLASH:
        m = re.match(r"\s*(?://|/\*+|\*/|\*(?=\s|$))(.*)", line)
        trailing = re.search(r"\s//\s(.*)", line)
    else:
        m = re.match(r"\s*#(?!!)(.*)", line)
        trailing = re.search(r"\s#\s(.*)", line)
    if m:
        return m.group(1).strip(), True
    return (trailing.group(1).strip(), False) if trailing else None


def in_body(lines, start, ext):
    """Whether the comment block that starts at lines[start] is inside a function."""
    line = lines[start]
    if not line[:1].isspace():
        return False
    if ext == "go":  # gofmt puts only declarations at column 0
        for above in reversed(lines[:start]):
            if above[:1] not in ("", " ", "\t", "/", ")", "}"):
                return above.startswith("func ")
        return False
    # Docs there are /** */ and docstrings, so an indented // or # is in a body.
    return ext in ("ts", "tsx", "js", "mjs", "cjs", "py") and line.lstrip()[:2] != "/*"


def check(path, content, changed):
    """Yields (line, message) for each touched comment block of a file that breaks a rule."""
    ext = path.rsplit(".", 1)[-1]
    if ext not in SLASH | HASH:
        return
    lines = content.splitlines()
    i = 0
    while i < len(lines):
        found = comment_text(lines[i], ext)
        if not found:
            i += 1
            continue
        start, texts = i, [found[0]]
        i += 1
        while found[1] and i < len(lines) and (more := comment_text(lines[i], ext)) and more[1]:
            texts.append(more[0])
            i += 1
        if not changed & set(range(start + 1, i + 1)):
            continue
        text = " ".join(texts)
        if m := HISTORY.search(text):
            yield start + 1, f'"{m.group(0)}": say what is true now; history goes in the commit or an ADR'
        if (m := UNLINKED.search(text)) and not LINK.search(text):
            yield start + 1, f'"{m.group(0)}" without a link: fix it, or open an issue and link it'
        if len(texts) > MAX_BODY_LINES and in_body(lines, start, ext):
            yield start + 1, f"{len(texts)} lines inside a function (at most {MAX_BODY_LINES}): move the reasoning to its doc comment or an ADR"


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True, text=True).stdout


def changed_lines(diff):
    """Maps each path of a `git diff -U0` to the line numbers it adds."""
    files, path = {}, None
    for line in diff.splitlines():
        if line.startswith("+++ "):
            path = line[6:].rstrip("\t") if line.startswith("+++ b/") else None
        elif path and (m := re.match(r"@@ -\S+ \+(\d+)(?:,(\d+))? @@", line)):
            first, n = int(m.group(1)), int(m.group(2) or 1)
            files.setdefault(path, set()).update(range(first, first + n))
    return files


def main(argv):
    if len(argv) != 2:
        sys.exit(__doc__)
    staged = argv[1] == "--staged"
    diff = git("diff", "-U0", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", "--diff-filter=d", "--cached" if staged else argv[1])
    root = git("rev-parse", "--show-toplevel").strip()
    bad = 0
    for path, changed in sorted(changed_lines(diff).items()):
        if path.startswith("scripts/check-comments") or path.rsplit(".", 1)[-1] not in SLASH | HASH:
            continue  # this check and its test spell out what they reject
        if staged:
            content = git("show", f":{path}")
        else:
            with open(f"{root}/{path}", encoding="utf-8") as f:
                content = f.read()
        for line, message in check(path, content, changed):
            print(f"✗ {path}:{line}: {message}")
            bad += 1
    if bad:
        sys.exit(f"{bad} comment(s) break ADR-0068 (AGENTS.md, Comments)")
    print("✓ comment checks passed")


if __name__ == "__main__":
    main(sys.argv)
