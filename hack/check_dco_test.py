#!/usr/bin/env python3
"""Tests for check-dco.py: python3 hack/check_dco_test.py"""
import importlib.util
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("check_dco", Path(__file__).with_name("check-dco.py"))
check_dco = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check_dco)


class CheckDCOTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.cwd = os.getcwd()
        os.chdir(self.tmp.name)
        self.git("init", "-q", "-b", "main")
        self.commit("base", "Ada", "ada@example.com")
        self.base = self.git("rev-parse", "HEAD").strip()

    def tearDown(self):
        os.chdir(self.cwd)
        self.tmp.cleanup()

    def git(self, *args, env=None):
        return subprocess.run(["git", *args], check=True, capture_output=True, text=True,
                              env={**os.environ, **(env or {})}).stdout

    def commit(self, message, name, email):
        who = {"GIT_AUTHOR_NAME": name, "GIT_AUTHOR_EMAIL": email,
               "GIT_COMMITTER_NAME": name, "GIT_COMMITTER_EMAIL": email}
        self.git("commit", "-q", "--allow-empty", "-m", message, env=who)

    def test_signed(self):
        self.commit("Gate: a fix\n\nSigned-off-by: Ada <Ada@Example.com>", "Ada", "ada@example.com")
        self.assertEqual(check_dco.unsigned(self.base, "HEAD"), [])

    def test_missing_and_foreign(self):
        self.commit("No sign-off", "Ada", "ada@example.com")
        self.commit("Someone else's\n\nSigned-off-by: Bob <bob@example.com>", "Ada", "ada@example.com")
        self.commit("Good\n\nSigned-off-by: Ada <ada@example.com>", "Ada", "ada@example.com")
        got = [line.split(" ", 1)[1] for line in check_dco.unsigned(self.base, "HEAD")]
        self.assertEqual(got, ["Someone else's", "No sign-off"])

    def test_merges_skipped(self):
        self.git("checkout", "-q", "-b", "side")
        self.commit("Side\n\nSigned-off-by: Ada <ada@example.com>", "Ada", "ada@example.com")
        self.git("checkout", "-q", "main")
        self.commit("Main\n\nSigned-off-by: Ada <ada@example.com>", "Ada", "ada@example.com")
        self.git("merge", "-q", "--no-ff", "-m", "Merge side", "side",
                 env={"GIT_COMMITTER_NAME": "Ada", "GIT_COMMITTER_EMAIL": "ada@example.com",
                      "GIT_AUTHOR_NAME": "Ada", "GIT_AUTHOR_EMAIL": "ada@example.com"})
        self.assertEqual(check_dco.unsigned(self.base, "HEAD"), [])


if __name__ == "__main__":
    unittest.main()
