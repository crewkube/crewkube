#!/usr/bin/env python3
"""Checks the built site (zensical build) before it is published.

1. Every absolute link to https://crewkube.com/ in the docs, the blueprint READMEs, and the README reaches a page or
   file of the built site, and its #anchor an id on that page (zensical build --strict checks the relative links).
2. Every diagram in docs/assets/diagrams follows the light/dark rules: role="img", a <title>, text in currentColor
   from the svg's color, which a prefers-color-scheme: dark rule changes, and no hard-coded black or white text.

Usage: python3 hack/check-site.py site
"""
import pathlib
import re
import sys

site = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else "site")
root = pathlib.Path(__file__).resolve().parent.parent
errors = []


def page(path):
    """The built file for a site path such as /concepts/runs/ or /reference/openapi.yaml, or None."""
    p = site / path.lstrip("/")
    for candidate in (p, p / "index.html", p.with_suffix(".html")):
        if candidate.is_file():
            return candidate
    return None


sources = [*root.glob("docs/**/*.md"), *root.glob("blueprints/*/README.md"), root / "README.md", root / "CONTRIBUTING.md"]
link = re.compile(r"https://crewkube\.com(/[^\s)\"'>`]*)?")
for src in sources:
    for m in link.finditer(src.read_text(encoding="utf-8")):
        target = (m.group(1) or "/").rstrip(".,;:")
        path, _, anchor = target.partition("#")
        built = page(path)
        if built is None:
            errors.append(f"{src.relative_to(root)}: {m.group(0)} is not a page of the site")
        elif anchor and built.suffix == ".html" and f'id="{anchor}"' not in built.read_text(encoding="utf-8"):
            errors.append(f"{src.relative_to(root)}: {m.group(0)} names no id on that page")

for svg in sorted((root / "docs/assets/diagrams").glob("*.svg")):
    text = svg.read_text(encoding="utf-8")
    name = svg.name
    if 'role="img"' not in text or "<title" not in text:
        errors.append(f"{name}: needs role=\"img\" and a <title>")
    if 'fill="currentColor"' not in text or "prefers-color-scheme:dark" not in text.replace(" ", ""):
        errors.append(f"{name}: text must use currentColor with a prefers-color-scheme: dark color")
    if re.search(r'<text[^>]*fill="(#000|#000000|#fff|#ffffff|black|white)"', text, re.I):
        errors.append(f"{name}: text with a fixed black or white fill disappears in one of the modes")

for e in errors:
    print(e)
print(f"{len(errors)} problems" if errors else "site check: no problems")
sys.exit(1 if errors else 0)
