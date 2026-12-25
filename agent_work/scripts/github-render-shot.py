#!/root/Software/web-tools/.venv/bin/python
"""github-render-shot.py — screenshot how GitHub renders the Mermaid blocks of pushed files.

Usage: agent_work/scripts/github-render-shot.py BRANCH OUTDIR FILE.md...
  e.g. agent_work/scripts/github-render-shot.py completeness/c4 /tmp/shots docs/diagram/*.md

Opens https://github.com/nickstrad/flamethrower/blob/BRANCH/FILE in headless Chromium
(the Playwright install of /root/Software/web-tools on vm-1; the repository is public, so
no login), waits for GitHub's Mermaid iframes to render, prints for each iframe how many
SVGs it drew and the start of its text (an error message shows here), and saves one PNG
per iframe as OUTDIR/<file stem>-<n>.png. Exit 1 if a page has no Mermaid iframe or an
iframe drew no SVG. The branch must be pushed first. Open the PNGs and look at them: a
rendered diagram can still be wrong.
"""
import os
import sys
import time

os.environ.setdefault("PLAYWRIGHT_BROWSERS_PATH", "/root/Software/web-tools/.playwright-browsers")
from playwright.sync_api import sync_playwright  # noqa: E402

REPO = "https://github.com/nickstrad/flamethrower/blob/"


def main():
    if len(sys.argv) < 4:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    branch, outdir, files = sys.argv[1], sys.argv[2], sys.argv[3:]
    os.makedirs(outdir, exist_ok=True)
    bad = 0
    with sync_playwright() as p:
        browser = p.chromium.launch()
        page = browser.new_page(viewport={"width": 1400, "height": 1000})
        for f in files:
            stem = os.path.splitext(os.path.basename(f))[0]
            page.goto(REPO + branch + "/" + f, wait_until="load", timeout=90000)
            time.sleep(8)  # GitHub renders Mermaid in an iframe after load
            frames = page.locator("iframe")
            n = frames.count()
            if n == 0:
                print(f"{f}: no Mermaid iframe")
                bad = 1
                continue
            for i in range(n):
                frames.nth(i).scroll_into_view_if_needed(timeout=10000)
                time.sleep(2)
                frames.nth(i).screenshot(path=os.path.join(outdir, f"{stem}-{i}.png"), timeout=20000)
            for fr in page.frames:
                if fr == page.main_frame:
                    continue
                svgs = fr.evaluate("document.querySelectorAll('svg').length")
                txt = fr.evaluate("document.body ? document.body.innerText.slice(0, 160) : ''")
                print(f"{f}: iframe svgs={svgs} text: {' '.join(txt.split())}")
                if svgs == 0:
                    bad = 1
        browser.close()
    return bad


if __name__ == "__main__":
    sys.exit(main())
