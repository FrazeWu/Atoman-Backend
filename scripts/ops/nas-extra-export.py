#!/usr/bin/env python3
"""Consistent encrypted supplemental DB archive; only RAM work files."""
import contextlib
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys
import tarfile
import tempfile

RECIPIENT = "age1rfgu75985jpk7aml06uvdzm0ewa4p7j9ua7l8vut3ek5eueddgfs542fe8"


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def sqlite_copy(src, dst):
    if not src.is_file() or src.is_symlink():
        raise ValueError("Missing SQLite source")
    # Close SQLite connections explicitly and convert WAL backups to DELETE mode
    # so temporary -wal/-shm sidecars are never left behind to vanish during tar.
    with contextlib.closing(sqlite3.connect(src.as_uri() + "?mode=ro", uri=True, timeout=30)) as a:
        with contextlib.closing(sqlite3.connect(dst, timeout=30)) as b:
            a.backup(b, pages=512, sleep=0.05)
            b.execute("PRAGMA wal_checkpoint(TRUNCATE)")
            b.execute("PRAGMA journal_mode=DELETE")
            if b.execute("PRAGMA quick_check").fetchall() != [("ok",)]:
                raise ValueError("SQLite check failed")
    for suffix in ("-wal", "-shm", "-journal"):
        Path(str(dst) + suffix).unlink(missing_ok=True)


def main():
    if os.geteuid() != 0 or len(sys.argv) != 1:
        sys.exit(2)
    os.umask(0o077)
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    src = Path("/opt/oraclegraph/OracleGraph/data")
    trend = Path("/opt/trendradar-campus/app/output/news")
    with tempfile.TemporaryDirectory(prefix="atoman-extra-", dir="/dev/shm") as t:
        root = Path(t)
        plain = root / "payload"
        plain.mkdir(mode=0o700)
        rows = []
        items = [
            ("OracleGraph", src / "oraclegraph.sqlite3", "oraclegraph.sqlite3"),
            ("OracleGraph", src / "oraclegraph_public_catalog_v1.sqlite3", "oraclegraph_public_catalog_v1.sqlite3"),
        ]
        days = sorted(p for p in trend.glob("*.db") if re.fullmatch(r"\d{4}-\d{2}-\d{2}\.db", p.name))
        if not days:
            raise ValueError("TrendRadar news DBs missing")
        items.extend(("TrendRadar", p, "trendradar-" + p.name) for p in days)
        for module, p, name in items:
            dst = plain / name
            sqlite_copy(p, dst)
            rows.append({
                "module": module,
                "file": name,
                "bytes": dst.stat().st_size,
                "sha256": sha(dst),
                "verified": "sqlite_quick_check",
            })
        # Keep the default persistent PostgreSQL database as well; test databases
        # and disposable music QA databases are not production modules.
        env = json.loads(subprocess.check_output(["docker", "inspect", "atoman-dev-postgres-1"]))[0]["Config"]["Env"]
        user = dict(s.split("=", 1) for s in env if "=" in s).get("POSTGRES_USER", "postgres")
        dst = plain / "postgres.dump"
        with dst.open("xb") as f:
            subprocess.run(
                ["docker", "exec", "atoman-dev-postgres-1", "pg_dump", "-U", user, "-Fc", "--no-owner", "--no-acl", "postgres"],
                stdout=f,
                check=True,
            )
        with dst.open("rb") as f:
            subprocess.run(
                ["docker", "exec", "-i", "atoman-dev-postgres-1", "pg_restore", "--file=/dev/null"],
                stdin=f,
                stdout=subprocess.DEVNULL,
                check=True,
            )
        rows.append({
            "module": "PostgreSQL default database",
            "file": dst.name,
            "bytes": dst.stat().st_size,
            "sha256": sha(dst),
            "verified": "pg_restore_archive_parse",
        })
        manifest = {
            "format": "atoman-supplemental-db-v1",
            "created_at": dt.datetime.now(dt.timezone.utc).isoformat(),
            "files": rows,
        }
        (plain / "manifest.json").write_text(json.dumps(manifest, indent=2))
        encrypted = root / "backup.tar.age"
        archive_members = sorted(
            [plain / r["file"] for r in rows] + [plain / "manifest.json"],
            key=lambda p: p.name,
        )
        with encrypted.open("xb") as out:
            proc = subprocess.Popen(["age", "-r", RECIPIENT], stdin=subprocess.PIPE, stdout=out)
            try:
                import gzip
                with gzip.GzipFile(fileobj=proc.stdin, mode="wb", compresslevel=3, mtime=0) as gz:
                    with tarfile.open(fileobj=gz, mode="w|") as tar:
                        for f in archive_members:
                            tar.add(f, arcname=f.name, recursive=False)
            finally:
                proc.stdin.close()
            if proc.wait():
                raise RuntimeError("Encryption failed")
        receipt = {
            "format": "atoman-supplemental-encrypted-v1",
            "id": stamp,
            "bytes": encrypted.stat().st_size,
            "sha256": sha(encrypted),
            "modules": sorted(set(r["module"] for r in rows)),
            "file_count": len(rows),
            "created_at": manifest["created_at"],
        }
        (root / "receipt.json").write_text(json.dumps(receipt, indent=2))
        state = Path("/var/lib/atoman-nas-backup")
        with tempfile.NamedTemporaryFile(dir=state, mode="w", delete=False) as f:
            p = Path(f.name)
            os.fchmod(f.fileno(), 0o600)
            json.dump(receipt, f)
            f.flush()
            os.fsync(f.fileno())
        os.replace(p, state / "pending-extra.json")
        with tarfile.open(fileobj=sys.stdout.buffer, mode="w|") as tar:
            for name in ("receipt.json", "backup.tar.age"):
                tar.add(root / name, arcname=name, recursive=False)


if __name__ == "__main__":
    main()
