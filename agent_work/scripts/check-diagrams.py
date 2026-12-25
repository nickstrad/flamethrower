#!/usr/bin/env python3
"""check-diagrams.py — hold docs/diagram/ to the code (AGENTS.md section 5).

Usage: agent_work/scripts/check-diagrams.py [--update] [REPO_ROOT]

For every diagram file docs/diagram/*.md other than README.md:

  1. It has exactly one ```mermaid block (what GitHub renders) and a ```text block (what a
     terminal shows) after it, at most 100 columns wide.
  2. The arrow numbers "(N)" in the mermaid block, in the text block and in the first
     column of the "## Arrows" table are the same set, with no table number repeated.
  3. Every box named in bold in the first column of the "## Boxes" table appears in the
     mermaid block and in the text block.
  4. Every code reference in backticks resolves:
       `path`                a repository path (its first segment is a top-level entry of
                             the repository) that exists;
       `path:Ident`          the file exists and defines or names Ident (a Go file: func,
                             type, var, const, struct field or method; other files: the
                             word appears);
       `path:Type.Method`    a Go file with a method Method on Type;
       `METHOD /route`       a route registered with that exact pattern in a Go file
                             under internal/httpapi or cmd.
  5. A text block under a marker <!-- c4-text: SCRIPT --> is exactly what SCRIPT (a
     drawing script in docs/diagram/diagrams/) prints. --update rewrites those blocks
     from their scripts first.
  6. A text block under a draw-visual marker <!-- draw-visual: SRC --> comes from SRC,
     and the mermaid block holds SRC's text exactly (one source for both renderings).
     If the draw-visual renderer is installed (DRAW_VISUAL_RENDER, default
     ~/.agents/skills/draw-visual/scripts/render.py), the embed must also be fresh.

And docs/diagram/README.md links every diagram file.

Exit 0 and "check-diagrams: OK" when everything holds; otherwise one line per problem
and exit 1.
"""
import os
import re
import subprocess
import sys

ARGS = [a for a in sys.argv[1:] if not a.startswith("--")]
UPDATE = "--update" in sys.argv[1:]
ROOT = os.path.abspath(ARGS[0] if ARGS else
                       subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True,
                                      text=True, check=True).stdout.strip())
DIR = os.path.join(ROOT, "docs", "diagram")
MAX_WIDTH = 100  # columns of a text block (every character drawn is one column wide)
ERRORS = []


def err(path, msg):
    ERRORS.append(f"check-diagrams: {os.path.relpath(path, ROOT)}: {msg}")


def blocks(text):
    """Fenced blocks as (lang, body, start offset, preceding text)."""
    out = []
    for m in re.finditer(r"^```([a-z]*)\n(.*?)^```[ \t]*$", text, re.S | re.M):
        out.append((m.group(1), m.group(2), m.start(), text[:m.start()]))
    return out


def section(text, heading):
    m = re.search(rf"^## {re.escape(heading)}\s*$(.*?)(?=^## |\Z)", text, re.S | re.M)
    return m.group(1) if m else None


def table_first_cells(sec):
    cells = []
    for line in sec.splitlines():
        if line.startswith("|") and not re.match(r"^\|\s*-", line):
            cells.append(line.split("|")[1].strip())
    return cells[1:]  # drop the header row


TOP = set(os.listdir(ROOT))
GO_IDENT = r"[A-Za-z_][A-Za-z0-9_]*"


def defines(path, ident):
    with open(path, encoding="utf-8", errors="replace") as f:
        src = f.read()
    if "." in ident:
        typ, meth = ident.split(".", 1)
        return re.search(rf"^func \(\w+ \*?{re.escape(typ)}\) {re.escape(meth)}[(\[]", src, re.M) is not None
    if not path.endswith(".go"):
        return re.search(rf"(?<![A-Za-z0-9_]){re.escape(ident)}(?![A-Za-z0-9_])", src) is not None
    pats = [rf"^func (\(\w+ \*?\w+\) )?{ident}[(\[]",   # function or method
            rf"^type {ident}\b", rf"^(var|const) {ident}\b",
            rf"^\t{ident}\b",                             # in a const/var block or a struct
            ]
    return any(re.search(p, src, re.M) for p in pats)


ROUTES = None


def routes():
    global ROUTES
    if ROUTES is None:
        ROUTES = set()
        for base in ("internal/httpapi", "cmd"):
            for d, _, fs in os.walk(os.path.join(ROOT, base)):
                for fn in fs:
                    if fn.endswith(".go") and not fn.endswith("_test.go"):
                        with open(os.path.join(d, fn), encoding="utf-8") as f:
                            ROUTES.update(re.findall(r'"((?:GET|PUT|POST|DELETE|PATCH|HEAD) /[^"]*)"', f.read()))
    return ROUTES


def check_ref(path, tok):
    m = re.fullmatch(r"(GET|PUT|POST|DELETE|PATCH|HEAD) (/\S*)", tok)
    if m:
        if tok not in routes():
            err(path, f"route `{tok}` is not registered in internal/httpapi or cmd")
        return
    m = re.fullmatch(rf"([A-Za-z0-9_.\-/]+?)(?::({GO_IDENT}(?:\.{GO_IDENT})?))?", tok)
    if not m:
        return
    p, ident = m.group(1), m.group(2)
    first = p.split("/")[0]
    if first not in TOP or (p == first and "." not in p and not ident and "/" not in tok):
        return  # not a repository path (a bucket key, a state-dir file, a symbol)
    full = os.path.join(ROOT, p)
    if not os.path.exists(full):
        err(path, f"`{tok}`: {p} does not exist")
        return
    if ident:
        if os.path.isdir(full):
            err(path, f"`{tok}`: {p} is a directory; name a file")
        elif not defines(full, ident):
            err(path, f"`{tok}`: {ident} is not defined in {p}")


C4TEXT = re.compile(r"^<!-- c4-text: (\S+) -->\n```text\n(.*?)^```[ \t]*$", re.S | re.M)


def drawn(path, rel):
    """What the drawing script rel (relative to the diagram file) prints, or None."""
    script = os.path.join(os.path.dirname(path), rel)
    if not os.path.exists(script):
        err(path, f"c4-text script {rel} does not exist")
        return None
    r = subprocess.run([sys.executable, "-I", "-B", script], capture_output=True, text=True)
    if r.returncode != 0:
        err(path, f"c4-text script {rel} failed: {r.stderr.strip()[-300:]}")
        return None
    return r.stdout.rstrip("\n") + "\n"


def check_file(path):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    if UPDATE:
        def repl(m):
            out = drawn(path, m.group(1))
            return m.group(0) if out is None else f"<!-- c4-text: {m.group(1)} -->\n```text\n{out}```"
        new = C4TEXT.sub(repl, text)
        if new != text:
            with open(path, "w", encoding="utf-8") as f:
                f.write(new)
            print(f"check-diagrams: {os.path.relpath(path, ROOT)}: text drawing updated")
            text = new
    for m in C4TEXT.finditer(text):
        out = drawn(path, m.group(1))
        if out is not None and out != m.group(2):
            err(path, f"text block differs from what {m.group(1)} prints (run with --update)")
    bs = blocks(text)
    mer = [b for b in bs if b[0] == "mermaid"]
    if len(mer) != 1:
        err(path, f"want exactly one ```mermaid block, found {len(mer)}")
        return
    txt = [b for b in bs if b[0] == "text" and b[2] > mer[0][2]]
    if not txt:
        err(path, "no ```text block after the ```mermaid block")
        return
    mbody, tbody, tpre = mer[0][1], txt[0][1], txt[0][3]
    wide = max((len(l) for l in tbody.splitlines()), default=0)
    if wide > MAX_WIDTH:
        err(path, f"text block is {wide} columns wide; the limit is {MAX_WIDTH}")

    arrows = section(text, "Arrows")
    if arrows is None:
        err(path, "no '## Arrows' section")
    else:
        nums = [c for c in table_first_cells(arrows)]
        bad = [c for c in nums if not re.fullmatch(r"\(\d+\)", c)]
        if bad:
            err(path, f"Arrows table: first cells not of the form (N): {bad}")
        tab = [c for c in nums if c not in bad]
        dup = sorted({c for c in tab if tab.count(c) > 1})
        if dup:
            err(path, f"Arrows table repeats {dup}")
        want = set(tab)
        for name, body in (("mermaid", mbody), ("text", tbody)):
            got = set(re.findall(r"\(\d+\)", body))
            if got != want:
                err(path, f"{name} block arrows {sorted(got - want, key=lambda s: int(s[1:-1]))} not in the table; "
                          f"table arrows {sorted(want - got, key=lambda s: int(s[1:-1]))} not in the {name} block")

    boxes = section(text, "Boxes")
    if boxes is None:
        err(path, "no '## Boxes' section")
    else:
        for c in table_first_cells(boxes):
            m = re.fullmatch(r"\*\*(.+?)\*\*", c)
            if not m:
                err(path, f"Boxes table: first cell {c!r} is not a bold name")
                continue
            for name, body in (("mermaid", mbody), ("text", tbody)):
                if m.group(1) not in body:
                    err(path, f"box '{m.group(1)}' is not in the {name} block")

    for sec in ("Boxes", "Arrows"):
        s = section(text, sec) or ""
        for tok in re.findall(r"`([^`\n]+)`", s):
            check_ref(path, tok)

    last = (tpre.rstrip().splitlines() or [""])[-1]
    dv = re.fullmatch(r"<!-- draw-visual: (\S+) -->", last.strip())
    if dv:
        rel = dv.group(1)
        src = os.path.join(os.path.dirname(path), rel)
        if not os.path.exists(src):
            err(path, f"draw-visual source {rel} does not exist")
        else:
            with open(src, encoding="utf-8") as f:
                if f.read() != mbody:
                    err(path, f"the mermaid block differs from {rel}")
            render = os.environ.get("DRAW_VISUAL_RENDER",
                                    os.path.expanduser("~/.agents/skills/draw-visual/scripts/render.py"))
            if os.path.exists(render):
                r = subprocess.run([render, "--check", path], capture_output=True, text=True,
                                   env={**os.environ, "DRAW_VISUAL_MAX_WIDTH": "100"})
                if r.returncode != 0:
                    err(path, "draw-visual embed is stale or too wide: " + (r.stdout + r.stderr).strip()[-300:])
            else:
                print(f"check-diagrams: {os.path.relpath(path, ROOT)}: embed freshness not checked "
                      f"(draw-visual renderer not installed at {render})")


def main():
    if not os.path.isdir(DIR):
        print("check-diagrams: no docs/diagram/")
        return 1
    files = sorted(f for f in os.listdir(DIR) if f.endswith(".md") and f != "README.md")
    readme = os.path.join(DIR, "README.md")
    idx = open(readme, encoding="utf-8").read() if os.path.exists(readme) else ""
    if not idx:
        err(readme, "missing")
    for f in files:
        if f"({f})" not in idx:
            err(readme, f"does not link {f}")
        check_file(os.path.join(DIR, f))
    for e in ERRORS:
        print(e)
    if ERRORS:
        return 1
    print(f"check-diagrams: OK ({len(files)} diagrams)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
