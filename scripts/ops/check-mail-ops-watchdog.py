#!/usr/bin/env python3
"""Lightweight external-alert trigger for active Mail V2 service and backup freshness."""
import datetime as dt
import json
import os
import shutil
import socket
from pathlib import Path
import subprocess
import sys
import urllib.request

HEALTH_FILE = Path("/var/lib/atoman/mail-backup-health.json")
SERVICES = ("atoman-backend.service", "atoman-mail-outbox.service", "atoman-stalwart.service")
OPTIONAL_WORKER_SERVICES = ("atoman-music-import-worker.service", "atoman-video-worker.service")
CHECK_AGE_LIMIT = dt.timedelta(minutes=95)
BACKUP_AGE_LIMIT = 48
DISK_MAX_PCT = float(os.environ.get("WATCHDOG_DISK_MAX_PCT", "90"))


def check_disk_usage(paths=("/", "/var/backups"), max_pct=DISK_MAX_PCT, disk_usage=shutil.disk_usage):
    checked = set()
    for p in paths:
        target = Path(p)
        if not target.exists():
            continue
        stat = target.stat()
        if stat.st_dev in checked:
            continue
        checked.add(stat.st_dev)
        usage = disk_usage(target)
        if usage.total > 0:
            pct = (usage.used / usage.total) * 100.0
            if pct >= max_pct:
                raise RuntimeError(f"Disk usage high on {p}: {pct:.1f}% >= {max_pct:.1f}%")


def check(now=None, path=HEALTH_FILE, run=subprocess.run, open_url=urllib.request.urlopen, connect=socket.create_connection, disk_usage=shutil.disk_usage):
    now = now or dt.datetime.now(dt.timezone.utc)
    check_disk_usage(disk_usage=disk_usage)
    for service in SERVICES:
        proc = run(["systemctl", "is-active", "--quiet", service], timeout=8, check=False)
        if proc.returncode:
            raise RuntimeError("Required service inactive: " + service)
    for worker in OPTIONAL_WORKER_SERVICES:
        if Path("/etc/systemd/system") .joinpath(worker).is_file():
            proc = run(["systemctl", "is-active", "--quiet", worker], timeout=8, check=False)
            if proc.returncode:
                raise RuntimeError("Installed worker service inactive: " + worker)
    # Use the private JMAP listener, not the Docker control socket. Hardened
    # systemd services cannot necessarily inspect Docker under sandboxing.
    try:
        with connect(("127.0.0.1", 18580), timeout=5):
            pass
    except OSError:
        raise RuntimeError("Stalwart private JMAP endpoint not reachable") from None
    with open_url("http://127.0.0.1:8080/readyz", timeout=6) as response:
        if response.status != 200:
            raise RuntimeError("Backend readiness failed")
    with open_url("http://127.0.0.1:8080/metrics", timeout=6) as response:
        if response.status != 200:
            raise RuntimeError("Backend metrics endpoint failed")
    if path.is_symlink() or not path.is_file() or path.stat().st_size > 1024 * 1024:
        raise RuntimeError("Backup health record missing or unsafe")
    data = json.loads(path.read_text())
    stamp = dt.datetime.fromisoformat(data["checked_at"].replace("Z", "+00:00"))
    if stamp.tzinfo is None or not dt.timedelta(0) <= now - stamp < CHECK_AGE_LIMIT:
        raise RuntimeError("Paired mail backup health check is stale")
    if data.get("status") != "ok" or data.get("mail_capsule_publication_ready") is not True:
        raise RuntimeError("Paired mail backup or encrypted capsule not healthy")
    if not isinstance(data.get("age_hours"), (int, float)) or not 0 <= data["age_hours"] < BACKUP_AGE_LIMIT:
        raise RuntimeError("Latest paired mail backup is stale")
    # NAS full-site transfer is a separate recovery gate; this watchdog does NOT
    # claim it passed and does not alarm repeatedly on that already known backlog.
    return "ok"


def main():
    try:
        check()
    except Exception as error:
        print("MAIL_WATCHDOG_FAILURE: " + str(error), file=sys.stderr)
        return 1
    print("MAIL_WATCHDOG_OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
