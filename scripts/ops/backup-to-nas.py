#!/usr/bin/env python3
"""Incremental full-site backup to local NAS (PostgreSQL snapshots + R2 S3 buckets).

Supports rclone remotes (e.g. nas-sftp:/volume1/backups/atoman) or local mounted
NAS directories (e.g. /mnt/nas/atoman). All credentials stay in environment or
rclone config; nothing sensitive is hardcoded here.
"""
import argparse
import datetime as dt
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys


def run_cmd(cmd, dry_run=False):
    if dry_run:
        print("[dry-run]", " ".join(cmd))
        return 0
    proc = subprocess.run(cmd, check=False)
    if proc.returncode != 0:
        raise RuntimeError(f"Command failed ({proc.returncode}): {' '.join(cmd)}")
    return proc.returncode


def sync_postgres(pg_source: str, target_root: str, transport: str, dry_run: bool):
    dest = f"{target_root.rstrip('/')}/postgres"
    if transport == "rclone":
        cmd = ["rclone", "sync", pg_source, dest, "--checksum", "--fast-list"]
    else:
        cmd = ["rsync", "-az", "--delete", f"{pg_source.rstrip('/')}/", f"{dest}/"]
    run_cmd(cmd, dry_run=dry_run)
    return dest


def sync_r2_bucket(rclone_source: str, target_root: str, subdir: str, dry_run: bool):
    dest = f"{target_root.rstrip('/')}/{subdir}"
    cmd = ["rclone", "sync", rclone_source, dest, "--fast-list", "--transfers", "4"]
    run_cmd(cmd, dry_run=dry_run)
    return dest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pg-source", default=os.environ.get("ATOMAN_PG_BACKUP_DIR", "/var/backups/atoman/postgres"))
    parser.add_argument("--nas-target", default=os.environ.get("ATOMAN_NAS_BACKUP_TARGET", ""))
    parser.add_argument("--r2-media-remote", default=os.environ.get("ATOMAN_R2_MEDIA_RCLONE_SOURCE", ""))
    parser.add_argument("--r2-mail-remote", default=os.environ.get("ATOMAN_R2_MAIL_RCLONE_SOURCE", ""))
    parser.add_argument("--transport", choices=["rclone", "rsync"], default=os.environ.get("ATOMAN_NAS_TRANSPORT", "rclone"))
    parser.add_argument("--health-file", default=os.environ.get("ATOMAN_NAS_HEALTH_FILE", "/var/lib/atoman/nas-backup-health.json"))
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()

    if not args.nas_target:
        print("ERROR: --nas-target or ATOMAN_NAS_BACKUP_TARGET is required", file=sys.stderr)
        return 2

    if args.transport == "rclone" and not args.dry_run and shutil.which("rclone") is None:
        print("ERROR: rclone is not installed on PATH", file=sys.stderr)
        return 2

    started_at = dt.datetime.now(dt.timezone.utc)
    synced = {}

    if Path(args.pg_source).exists() or args.dry_run:
        synced["postgres"] = sync_postgres(args.pg_source, args.nas_target, args.transport, args.dry_run)
    if args.r2_media_remote:
        synced["r2_media"] = sync_r2_bucket(args.r2_media_remote, args.nas_target, "r2-media", args.dry_run)
    if args.r2_mail_remote:
        synced["r2_mail"] = sync_r2_bucket(args.r2_mail_remote, args.nas_target, "r2-mail", args.dry_run)

    finished_at = dt.datetime.now(dt.timezone.utc)
    report = {
        "status": "ok",
        "started_at": started_at.isoformat().replace("+00:00", "Z"),
        "finished_at": finished_at.isoformat().replace("+00:00", "Z"),
        "nas_target": args.nas_target,
        "synced": synced,
        "dry_run": args.dry_run,
    }

    if not args.dry_run:
        health_path = Path(args.health_file)
        health_path.parent.mkdir(parents=True, exist_ok=True)
        health_path.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")

    print(json.dumps(report, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())
