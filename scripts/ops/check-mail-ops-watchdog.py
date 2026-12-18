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
METRICS_STATE_FILE = Path(os.environ.get("WATCHDOG_METRICS_STATE_FILE", "/var/lib/atoman/api-metrics-state.json"))
QUIESCE_MARKER = Path(os.environ.get("WATCHDOG_QUIESCE_MARKER", "/run/atoman-mail-backup-quiesce.json"))
MAX_QUIESCE_WINDOW = dt.timedelta(seconds=360)
SERVICES = ("atoman-backend.service", "atoman-mail-outbox.service", "atoman-stalwart.service")
OPTIONAL_WORKER_SERVICES = ("atoman-music-import-worker.service", "atoman-video-worker.service")
CHECK_AGE_LIMIT = dt.timedelta(minutes=95)
BACKUP_AGE_LIMIT = 48
DISK_MAX_PCT = float(os.environ.get("WATCHDOG_DISK_MAX_PCT", "90"))
METRICS_5XX_MAX_DELTA = int(os.environ.get("WATCHDOG_MAX_5XX_DELTA", "20"))


def parse_metrics_snapshot(metrics_text):
    status_5xx = None
    uptime = None
    for line in metrics_text.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        if stripped.startswith('atoman_http_requests_status_total{class="5xx"}'):
            parts = stripped.split()
            if len(parts) == 2:
                status_5xx = int(float(parts[1]))
        elif stripped.startswith("atoman_uptime_seconds"):
            parts = stripped.split()
            if len(parts) == 2:
                uptime = float(parts[1])
    return status_5xx, uptime


def check_metrics_5xx_delta(metrics_text, state_path=METRICS_STATE_FILE, max_delta=METRICS_5XX_MAX_DELTA):
    if not metrics_text:
        return
    status_5xx, uptime = parse_metrics_snapshot(metrics_text)
    if status_5xx is None:
        return

    prev_5xx = None
    prev_uptime = None
    if state_path is not None and Path(state_path).is_file():
        try:
            saved = json.loads(Path(state_path).read_text())
            prev_5xx = saved.get("status_5xx")
            prev_uptime = saved.get("uptime_seconds")
        except (OSError, ValueError):
            prev_5xx = None
            prev_uptime = None

    if state_path is not None:
        try:
            Path(state_path).parent.mkdir(parents=True, exist_ok=True)
            Path(state_path).write_text(json.dumps({
                "status_5xx": status_5xx,
                "uptime_seconds": uptime,
            }))
        except OSError:
            pass

    if prev_5xx is None:
        return
    if (uptime is not None and prev_uptime is not None and uptime < prev_uptime) or status_5xx < prev_5xx:
        delta = status_5xx
    else:
        delta = status_5xx - prev_5xx
    if delta >= max_delta:
        raise RuntimeError(f"Backend 5xx spike detected: +{delta} errors since last check (limit {max_delta})")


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


def is_backup_quiesced(now, run=subprocess.run, quiesce_marker=QUIESCE_MARKER):
    if quiesce_marker is None or quiesce_marker.is_symlink() or not quiesce_marker.is_file():
        return False
    try:
        if quiesce_marker.stat().st_size > 8192:
            return False
        data = json.loads(quiesce_marker.read_text())
        started = dt.datetime.fromisoformat(str(data["started_at"]).replace("Z", "+00:00"))
        expires = dt.datetime.fromisoformat(str(data["expires_at"]).replace("Z", "+00:00"))
    except (OSError, KeyError, TypeError, ValueError):
        return False
    if started.tzinfo is None or expires.tzinfo is None:
        return False
    if not dt.timedelta(0) < (expires - started) <= MAX_QUIESCE_WINDOW:
        return False
    if not (started - dt.timedelta(seconds=5) <= now <= expires):
        return False
    if not set(SERVICES) <= set(data.get("units") or []):
        return False
    proc = run(
        ["systemctl", "show", "-p", "ActiveState", "--value", "atoman-backup.service"],
        capture_output=True, text=True, timeout=8, check=False,
    )
    if proc.returncode:
        return False
    return proc.stdout.strip() in {"activating", "active"}


def check(now=None, path=HEALTH_FILE, run=subprocess.run, open_url=urllib.request.urlopen, connect=socket.create_connection, disk_usage=shutil.disk_usage, metrics_state_path=METRICS_STATE_FILE, max_5xx_delta=METRICS_5XX_MAX_DELTA, quiesce_marker=QUIESCE_MARKER):
    now = now or dt.datetime.now(dt.timezone.utc)
    check_disk_usage(disk_usage=disk_usage)
    quiesced = is_backup_quiesced(now, run=run, quiesce_marker=quiesce_marker)
    if not quiesced:
        for service in SERVICES:
            proc = run(["systemctl", "is-active", "--quiet", service], timeout=8, check=False)
            if proc.returncode:
                raise RuntimeError("Required service inactive: " + service)
        for worker in OPTIONAL_WORKER_SERVICES:
            if Path("/etc/systemd/system").joinpath(worker).is_file():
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
            read_fn = getattr(response, "read", None)
            if callable(read_fn):
                raw_metrics = read_fn()
                if isinstance(raw_metrics, bytes):
                    raw_metrics = raw_metrics.decode("utf-8", errors="ignore")
                if isinstance(raw_metrics, str) and raw_metrics:
                    check_metrics_5xx_delta(raw_metrics, state_path=metrics_state_path, max_delta=max_5xx_delta)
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
    return "quiesced" if quiesced else "ok"


def main():
    try:
        status = check()
    except Exception as error:
        print("MAIL_WATCHDOG_FAILURE: " + str(error), file=sys.stderr)
        return 1
    print("MAIL_WATCHDOG_QUIESCED" if status == "quiesced" else "MAIL_WATCHDOG_OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
