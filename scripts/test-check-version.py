#!/usr/bin/env python3
"""Essais de check-version.py (lancés par la CI) : python3 scripts/test-check-version.py"""
import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location("check_version", pathlib.Path(__file__).with_name("check-version.py"))
cv = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cv)

BASE = ["v0.9.0", "v0.29.0", "v0.30.0"]
BETA = BASE + ["v0.31.0-alpha.2", "v0.31.0-beta.1"]


class CheckVersion(unittest.TestCase):
    def ok(self, version, branch, tags, merged=(), want=None):
        self.assertEqual(cv.check(version, branch, tags, merged), want or "v" + version)

    def refused(self, text, version, branch, tags, merged=()):
        with self.assertRaisesRegex(cv.Refused, text):
            cv.check(version, branch, tags, merged)

    def test_form(self):
        self.ok(" v0.31.0-rc.1\r\n", "main", BASE, want="v0.31.0-rc.1")
        for bad in ("", "0.31", "0.31.0-rc1", "0.31.0-beta", "0.31.0-beta.0", "0.31.0-beta.01", "0.31.0-pre.1", "01.2.3", "0.31.0+x", "0.31.0\n0.32.0"):
            self.refused("invalide", bad, "main", BASE)

    def test_main(self):
        self.ok("0.31.0-alpha.1", "main", BASE)
        self.ok("0.31.0-alpha.10", "main", BASE + ["v0.31.0-alpha.2"])
        self.ok("0.31.0-beta.2", "main", BETA)
        self.ok("0.31.0", "main", BETA)
        self.ok("0.1.0", "main", [])
        self.refused("dernière étiquette v0.31.0-beta.1$", "0.31.0-alpha.3", "main", BETA)
        self.refused("release/0.30", "0.30.1", "main", BETA)
        self.refused("existe déjà", "0.30.0", "main", BASE)

    def test_release_branch(self):
        self.ok("0.30.1", "release/0.30", BETA, BASE)
        self.refused("dernière stable v0.30.1", "0.29.1", "release/0.29", BETA + ["v0.30.1"])
        self.refused("dernière stable v0.31.0", "0.30.1", "release/0.30", BETA + ["v0.31.0"])
        self.refused("série", "0.31.0", "release/0.30", BETA, BASE)
        self.refused("préversion", "0.30.1-rc.1", "release/0.30", BETA, BASE)
        self.refused("contient v0.31.0-beta.1", "0.30.1", "release/0.30", BETA, BETA)
        self.refused("à lancer sur main", "0.31.0", "essai", BASE)
        self.refused("à lancer sur main", "0.30.1", "release/0.30-bis", BASE)


if __name__ == "__main__":
    unittest.main()
