#!/usr/bin/env python3
"""Tests for check-site.py: python3 hack/check_site_test.py"""
import importlib.util
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("check_site", Path(__file__).with_name("check-site.py"))
check_site = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check_site)


class CheckSiteTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.site = self.dir / "site"
        (self.site / "incidents").mkdir(parents=True)
        (self.site / "index.html").write_text('<h1 id="top">Home</h1>')
        (self.site / "incidents" / "index.html").write_text('<h2 id="lifecycle">Lifecycle</h2>')
        self.repo = self.dir / "repo"
        (self.repo / "docs").mkdir(parents=True)

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, text):
        (self.repo / "docs" / "index.md").write_text(text)

    def test_crewkube_checks_every_link(self):
        self.write("[a](https://crewkube.com/incidents/#lifecycle) [b](https://crewkube.com/concepts/runs/)")
        errors = check_site.check(self.site, self.repo)
        self.assertEqual(len(errors), 1)
        self.assertIn("/concepts/runs/ is not a page", errors[0])

    def test_an_app_checks_only_its_own_links(self):
        self.write("[own](https://crewkube.com/crewkubeops/incidents/#lifecycle) "
                   "[home](https://crewkube.com/crewkubeops/) "
                   "[crewkube](https://crewkube.com/concepts/runs/) "
                   "[missing](https://crewkube.com/crewkubeops/nothing/) "
                   "[anchor](https://crewkube.com/crewkubeops/incidents/#nope)")
        errors = check_site.check(self.site, self.repo, "crewkubeops")
        self.assertEqual(len(errors), 2, errors)
        self.assertIn("/crewkubeops/nothing/ is not a page", errors[0])
        self.assertIn("names no id", errors[1])

    def test_a_prefix_is_a_whole_folder_name(self):
        self.write("[other](https://crewkube.com/crewkubeopsx/)")
        self.assertEqual(check_site.check(self.site, self.repo, "crewkubeops"), [])


if __name__ == "__main__":
    unittest.main()
