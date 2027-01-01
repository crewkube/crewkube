#!/usr/bin/env python3
"""Places one docs build into the crewkube/website checkout (used by .github/workflows/docs.yml).

Layout of crewkube.com:
  /            the newest release (built without a version, so its URLs stay as they are)
  /<X.Y>/      every release, one folder each (0.7, 0.8, ...)
  /dev/        main, once main has moved past the newest release
  /versions.json  the list the version selector reads
  /<app>/      an app on CrewKube (such as crewkubeops), the same layout inside, published by the
               app's own pipeline; a folder with its own versions.json belongs to an app

    publish_docs.py WEBSITE VERSION VERSIONED_BUILD ROOT_BUILD [APP]
    publish_docs.py --remove WEBSITE VERSION


VERSION is X.Y or dev. VERSIONED_BUILD goes to /[APP/]VERSION/; ROOT_BUILD replaces /[APP/] only
when VERSION is the newest release, or dev while there is no release yet (an app before its first
release); it is ignored for dev after a release and for older releases. --remove takes an older release (X.Y)
off the site: its folder and its entry in versions.json; the newest release serves the root and
stays. Each pipeline
changes only its own folder: CrewKube's never touches an app's folder, an app's never anything else.
"""
import json
import re
import shutil
import sys
from pathlib import Path

RELEASE = re.compile(r"^\d+\.\d+$")
# Files of the website repository itself, never replaced by a build.
KEEP = {".git", "README.md", "LICENSE", ".nojekyll", "versions.json"}


def key(version):
    return tuple(int(part) for part in version.split("."))


def versions_list(entries, version):
    """Adds version to the selector's list: releases newest first, the newest one aliased latest, dev last."""
    names = {e["version"] for e in entries} | {version}
    releases = sorted((v for v in names if RELEASE.match(v)), key=key, reverse=True)
    out = [{"version": v, "title": v, "aliases": ["latest"] if i == 0 else []} for i, v in enumerate(releases)]
    if "dev" in names:
        out.append({"version": "dev", "title": "dev (main)", "aliases": []})
    return out


def copy_tree(src, dst):
    if dst.exists():
        shutil.rmtree(dst)
    shutil.copytree(src, dst)
    (dst / "CNAME").unlink(missing_ok=True)  # only the root names the domain


APP = re.compile(r"^[a-z][a-z0-9-]{0,62}$")


def is_app(item):
    return item.is_dir() and (item / "versions.json").exists()


def publish(website, version, versioned, root, app=""):
    if not (RELEASE.match(version) or version == "dev"):
        raise SystemExit(f"not a docs version: {version!r} (want X.Y or dev)")
    if app and (not APP.match(app) or RELEASE.match(app) or app == "dev"):
        raise SystemExit(f"not an app folder: {app!r}")
    website = Path(website) / app
    website.mkdir(exist_ok=True)
    path = website / "versions.json"
    entries = json.loads(path.read_text()) if path.exists() else []
    entries = versions_list(entries, version)
    copy_tree(Path(versioned), website / version)
    if entries[0]["version"] == version:  # the newest release (or dev before any) also serves the root
        for item in website.iterdir():
            if item.name in KEEP or RELEASE.match(item.name) or item.name == "dev" or is_app(item):
                continue
            shutil.rmtree(item) if item.is_dir() else item.unlink()
        shutil.copytree(Path(root), website, dirs_exist_ok=True)
        if app:
            (website / "CNAME").unlink(missing_ok=True)
    path.write_text(json.dumps(entries, indent=2) + "\n")
    return entries


def remove(website, version):
    if not RELEASE.match(version):
        raise SystemExit(f"not a release: {version!r} (want X.Y)")
    website = Path(website)
    path = website / "versions.json"
    entries = json.loads(path.read_text()) if path.exists() else []
    releases = [e["version"] for e in entries if RELEASE.match(e["version"])]
    if version not in releases:
        raise SystemExit(f"{version} is not on the site")
    if version == releases[0]:
        raise SystemExit(f"{version} is the newest release, which serves the root; publish a newer one first")
    shutil.rmtree(website / version, ignore_errors=True)
    entries = [e for e in entries if e["version"] != version]
    path.write_text(json.dumps(entries, indent=2) + "\n")
    return entries


if __name__ == "__main__":
    if len(sys.argv) == 4 and sys.argv[1] == "--remove":
        for e in remove(*sys.argv[2:]):
            print(e["version"], *e["aliases"])
        raise SystemExit(0)
    if len(sys.argv) not in (5, 6):
        raise SystemExit(__doc__)
    for e in publish(*sys.argv[1:]):
        print(e["version"], *e["aliases"])
