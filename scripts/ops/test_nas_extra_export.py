#!/usr/bin/env python3
"""Offline regression test for supplemental SQLite WAL/SHM-safe archiving."""
import contextlib
import importlib.util
from pathlib import Path
import sqlite3
import tarfile
import tempfile
import unittest

ROOT = Path(__file__).parent


def load_module(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), ROOT / (name + ".py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


extra = load_module("nas-extra-export")


class NasExtraExportTests(unittest.TestCase):
    def test_sqlite_copy_removes_wal_sidecars_from_wal_mode_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            src = tmp_dir / "source.sqlite3"
            # Leave an active WAL writer open while copying to mimic live OracleGraph DB.
            with contextlib.closing(sqlite3.connect(src)) as live:
                live.execute("PRAGMA journal_mode=WAL")
                live.execute("CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT)")
                for idx in range(20):
                    live.execute("INSERT INTO items (val) VALUES (?)", (f"row-{idx}",))
                live.commit()

                payload_dir = tmp_dir / "payload"
                payload_dir.mkdir()
                dst = payload_dir / "oraclegraph.sqlite3"
                extra.sqlite_copy(src, dst)

            self.assertEqual([p.name for p in sorted(payload_dir.iterdir())], ["oraclegraph.sqlite3"])
            with contextlib.closing(sqlite3.connect(dst)) as check_db:
                self.assertEqual(check_db.execute("PRAGMA quick_check").fetchall(), [("ok",)])
                self.assertEqual(check_db.execute("SELECT COUNT(*) FROM items").fetchone()[0], 20)

            archive_path = tmp_dir / "payload.tar"
            with tarfile.open(archive_path, "w") as tar:
                for member in sorted(payload_dir.iterdir()):
                    tar.add(member, arcname=member.name, recursive=False)
            with tarfile.open(archive_path, "r") as tar:
                self.assertEqual(tar.getnames(), ["oraclegraph.sqlite3"])


if __name__ == "__main__":
    unittest.main()
