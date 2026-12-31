#!/usr/bin/env python3
"""Checks the built site (zensical build) before it is published.

1. Every absolute link to https://crewkube.com/ in the docs, the blueprint READMEs, and the README reaches a page or
   file of the built site, and its #anchor an id on that page (zensical build --strict checks the relative links).
2. Every diagram in docs/assets/diagrams follows the light/dark rules: role="img", a <title>, text in currentColor
   from the svg's color, which a prefers-color-scheme: dark rule changes, and no hard-coded black or white text.

Usage: python3 hack/check-site.py SITE [DOCS_ROOT [APP]]

DOCS_ROOT is the repository whose Markdown and diagrams are checked, by default this one. An app on CrewKube
(publish_docs.py's APP, such as crewkubeops) passes its own repository and its folder name: then only its links
under https://crewkube.com/APP/ are checked against SITE, its own build; links to CrewKube's pages are CrewKube's to
check.
"""
import pathlib
import re
import sys

link = re.compile(r"https://crewkube\.com(/[^\s)\"'>`]*)?")


def page(site, path):
    """The built file for a site path such as /concepts/runs/ or /reference/openapi.yaml, or None."""
    p = site / path.lstrip("/")
    for candidate in (p, p / "index.html", p.with_suffix(".html")):
        if candidate.is_file():
            return candidate
    return None


def check(site, root, app=""):
    """The problems of the build in site for the repository at root, as text lines."""
    site, root, errors = pathlib.Path(site), pathlib.Path(root), []
    sources = [*root.glob("docs/**/*.md"), *root.glob("blueprints/*/README.md"),
               *(f for f in (root / "README.md", root / "CONTRIBUTING.md") if f.is_file())]
    prefix = f"/{app}" if app else ""
    for src in sources:
        for m in link.finditer(src.read_text(encoding="utf-8")):
            target = (m.group(1) or "/").rstrip(".,;:")
            if prefix:
                if target != prefix and not target.startswith(prefix + "/") and not target.startswith(prefix + "#"):
                    continue  # a CrewKube page, not in this build
                target = target[len(prefix):] or "/"
            path, _, anchor = target.partition("#")
            built = page(site, path or "/")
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
    return errors


if __name__ == "__main__":
    args = sys.argv[1:]
    errors = check(args[0] if args else "site",
                   args[1] if len(args) > 1 else pathlib.Path(__file__).resolve().parent.parent,
                   args[2] if len(args) > 2 else "")
    for e in errors:
        print(e)
    print(f"{len(errors)} problems" if errors else "site check: no problems")
    sys.exit(1 if errors else 0)
