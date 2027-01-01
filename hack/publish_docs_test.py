#!/usr/bin/env python3
"""Tests for publish_docs.py: python3 hack/publish_docs_test.py"""
import json
import tempfile
import unittest
from pathlib import Path

from publish_docs import publish, remove


def build(root, name, marker):
    d = Path(root) / name
    (d / "concepts").mkdir(parents=True)
    (d / "index.html").write_text(marker)
    (d / "concepts" / "index.html").write_text(marker)
    (d / "CNAME").write_text("crewkube.com\n")
    return d


class PublishTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.web = self.dir / "website"
        self.web.mkdir()
        for name in ("README.md", "LICENSE", ".nojekyll"):
            (self.web / name).write_text("keep")
        (self.web / "old.html").write_text("stale root page")

    def tearDown(self):
        self.tmp.cleanup()

    def read(self, *parts):
        return self.web.joinpath(*parts).read_text()

    def test_release_then_dev_then_newer_release(self):
        publish(self.web, "0.6", build(self.dir, "v6", "six /0.6/"), build(self.dir, "r6", "six root"))
        self.assertEqual(self.read("index.html"), "six root")
        self.assertEqual(self.read("0.6", "concepts", "index.html"), "six /0.6/")
        self.assertFalse((self.web / "old.html").exists(), "stale root files are removed")
        self.assertEqual(self.read("README.md"), "keep")
        self.assertTrue((self.web / "CNAME").exists())
        self.assertFalse((self.web / "0.6" / "CNAME").exists(), "only the root names the domain")

        publish(self.web, "dev", build(self.dir, "vd", "main /dev/"), build(self.dir, "rd", "main root"))
        self.assertEqual(self.read("index.html"), "six root", "dev never replaces the root")
        self.assertEqual(self.read("dev", "index.html"), "main /dev/")

        publish(self.web, "0.7", build(self.dir, "v7", "seven /0.7/"), build(self.dir, "r7", "seven root"))
        self.assertEqual(self.read("index.html"), "seven root")
        self.assertEqual(self.read("0.6", "index.html"), "six /0.6/", "older releases stay")
        self.assertEqual(self.read("dev", "index.html"), "main /dev/")
        self.assertEqual(json.loads(self.read("versions.json")), [
            {"version": "0.7", "title": "0.7", "aliases": ["latest"]},
            {"version": "0.6", "title": "0.6", "aliases": []},
            {"version": "dev", "title": "dev (main)", "aliases": []},
        ])

    def test_remove_an_older_release(self):
        publish(self.web, "0.6", build(self.dir, "v6", "six /0.6/"), build(self.dir, "r6", "six root"))
        publish(self.web, "0.7", build(self.dir, "v7", "seven /0.7/"), build(self.dir, "r7", "seven root"))
        publish(self.web, "dev", build(self.dir, "vd", "main /dev/"), build(self.dir, "rd", "main root"))
        with self.assertRaises(SystemExit, msg="the newest release serves the root"):
            remove(self.web, "0.7")
        for bad in ("dev", "0.5", "../x"):
            with self.assertRaises(SystemExit):
                remove(self.web, bad)
        remove(self.web, "0.6")
        self.assertFalse((self.web / "0.6").exists())
        self.assertEqual(self.read("index.html"), "seven root")
        self.assertEqual(self.read("dev", "index.html"), "main /dev/")
        self.assertEqual(json.loads(self.read("versions.json")), [
            {"version": "0.7", "title": "0.7", "aliases": ["latest"]},
            {"version": "dev", "title": "dev (main)", "aliases": []},
        ])

    def test_older_release_keeps_the_root(self):
        publish(self.web, "0.10", build(self.dir, "v10", "ten"), build(self.dir, "r10", "ten root"))
        publish(self.web, "0.9", build(self.dir, "v9", "nine"), build(self.dir, "r9", "nine root"))
        self.assertEqual(self.read("index.html"), "ten root", "0.10 is newer than 0.9")
        self.assertEqual(json.loads(self.read("versions.json"))[0]["version"], "0.10")

    def test_apps_and_crewkube_keep_each_other(self):
        publish(self.web, "0.6", build(self.dir, "v6", "core /0.6/"), build(self.dir, "r6", "core root"))
        publish(self.web, "dev", build(self.dir, "ad", "ops /dev/"), build(self.dir, "ard", "ops root"), "crewkubeops")
        publish(self.web, "0.1", build(self.dir, "a1", "ops /0.1/"), build(self.dir, "ar1", "ops root"), "crewkubeops")
        self.assertEqual(self.read("crewkubeops", "index.html"), "ops root")
        self.assertEqual(self.read("crewkubeops", "dev", "index.html"), "ops /dev/")
        self.assertFalse((self.web / "crewkubeops" / "CNAME").exists(), "only the site root names the domain")
        self.assertEqual([e["version"] for e in json.loads(self.read("crewkubeops", "versions.json"))], ["0.1", "dev"])
        self.assertEqual([e["version"] for e in json.loads(self.read("versions.json"))], ["0.6"], "CrewKube's list is its own")
        self.assertEqual(self.read("index.html"), "core root", "an app never touches CrewKube's root")

        publish(self.web, "0.7", build(self.dir, "v7", "core /0.7/"), build(self.dir, "r7", "core root 7"))
        self.assertEqual(self.read("index.html"), "core root 7")
        self.assertEqual(self.read("crewkubeops", "0.1", "index.html"), "ops /0.1/", "CrewKube's root keeps the app")
        self.assertEqual(self.read("crewkubeops", "index.html"), "ops root")

    def test_dev_before_the_first_release_serves_the_root(self):
        entries = publish(self.web, "dev", build(self.dir, "v", "app dev"), build(self.dir, "r", "app dev root"),
                          "crewkubeops")
        self.assertEqual([e["version"] for e in entries], ["dev"])
        self.assertEqual((self.web / "crewkubeops" / "index.html").read_text(), "app dev root")
        self.assertFalse((self.web / "crewkubeops" / "CNAME").exists())

    def test_refuses_bad_app_folders(self):
        for app in ("0.6", "dev", "../x", "Ops"):
            with self.assertRaises(SystemExit, msg=app):
                publish(self.web, "0.1", build(self.dir, "v" + app.replace("/", "_"), "x"), build(self.dir, "r" + app.replace("/", "_"), "x"), app)

    def test_refuses_other_versions(self):
        with self.assertRaises(SystemExit):
            publish(self.web, "0.7.1", build(self.dir, "v", "x"), build(self.dir, "r", "x"))


if __name__ == "__main__":
    unittest.main()
