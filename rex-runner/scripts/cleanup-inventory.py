#!/usr/bin/env python3
"""Capture and install a protected checkout-host inventory, with guarded undo."""

import argparse
import base64
import datetime
import fcntl
import hashlib
import json
import os
import re
import stat
import subprocess
import sys
import tempfile
from pathlib import Path

NAME = "cleanup-remote-inventory.json"
MAX_MANIFEST = 1 << 20
LOAD_BLOCKED = 75
SOURCE_FIELDS = (
    "chat_id",
    "app",
    "repo",
    "dir",
    "status",
    "stage",
    "updated_at",
    "created_at",
    "worker",
    "host",
    "remote_dir",
    "dispatch_id",
    "rex_block_id",
    "report_pending",
    "kept_reason",
)


class LoadBlocked(Exception):
    pass


def sha(data):
    return hashlib.sha256(data).hexdigest()


def encode(data):
    return json.dumps(data, indent=2, sort_keys=True).encode() + b"\n"


def read_file(path, limit=32 << 20):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        before = os.fstat(f.fileno())
        if not stat.S_ISREG(before.st_mode):
            raise ValueError(f"not a regular file: {path}")
        data = f.read(limit + 1)
        after = os.fstat(f.fileno())
        last = path.lstat()

    def identity(info):
        return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns

    if len(data) > limit or identity(before) != identity(after) or identity(after) != identity(last):
        raise ValueError(f"oversized or changed during read: {path}")
    return data


def load_gate():
    try:
        values = (
            subprocess.check_output(
                ["/usr/sbin/sysctl", "-n", "vm.loadavg"],
                text=True,
                timeout=3,
            )
            .strip()
            .strip("{}")
            .split()
        )
        one, five, _ = map(float, values)
    except (ValueError, OSError, subprocess.SubprocessError) as err:
        raise LoadBlocked("host load could not be read") from err
    if not (0 <= one < 80 and 0 <= five < 100):
        raise LoadBlocked(f"host load 1m={one:.2f}, 5m={five:.2f}")
    return [one, five]


def observers(rex):
    def run(argv):
        load_gate()
        return subprocess.check_output(argv, text=True, timeout=8)

    try:
        blocks = run([rex, "--autostart=false", "block", "ls", "-A", "-q", "--short=false"])
        ps = run(["/bin/ps", "-axww", "-o", "pid=,command="])
        cwd = run(["/usr/sbin/lsof", "-n", "-P", "-w", "-d", "cwd", "-Fn"])
        if not ps.strip() or not any(line.startswith("n/") for line in cwd.splitlines()):
            return None
        if any(not re.fullmatch(r"block:[A-Za-z0-9_-]+", block) for block in blocks.split()):
            return None
        return blocks, ps, cwd
    except (OSError, subprocess.SubprocessError) as _error:
        return None


def copy_candidate(manifest, folder, checks, excluded, historical_pid):
    if (
        checks is None
        or folder.name in excluded
        or folder.name in historical_pid
        or manifest.get("status") not in {"done", "kept", "failed", "stopped", "reaped"}
        or manifest.get("worker", False) is not False
        or manifest.get("host")
        or manifest.get("remote_dir")
        or manifest.get("dispatch_id")
        or manifest.get("report_pending")
        or manifest.get("dir") != str(folder)
        or manifest.get("chat_id") != folder.name
    ):
        return False
    block = manifest.get("rex_block_id")
    agent_session = manifest.get("session_id")
    if not block or not manifest.get("rex_session_id") or not agent_session:
        return False
    terms = (str(folder), str(folder.resolve()), block, agent_session)
    return all(term not in sample for term in terms for sample in checks)


def capture(args):
    start = load_gate()
    root = args.source_root
    if not root.is_absolute() or root.is_symlink() or not root.is_dir():
        raise ValueError("expected a real absolute source root")
    before = observers(args.rex)
    load_gate()
    observed = {}
    for folder in sorted(root.iterdir()):
        load_gate()
        if folder.is_symlink():
            raise ValueError(f"symlink entry in source inventory: {folder}")
        if not folder.is_dir():
            continue
        path = folder / "run.json"
        try:
            raw = read_file(path, MAX_MANIFEST)
        except FileNotFoundError:
            continue
        manifest = json.loads(raw)
        if not manifest.get("chat_id") or not manifest.get("app"):
            raise ValueError(f"incomplete source identity: {path}")
        projection = {key: manifest[key] for key in SOURCE_FIELDS if key in manifest}
        projection.update(path=str(path), sha256=sha(raw))
        observed[str(path)] = (manifest, projection, raw)
    after = observers(args.rex)
    entries = []
    for path, (manifest, projection, raw) in observed.items():
        load_gate()
        entry = {"source": projection}
        if all(
            copy_candidate(manifest, Path(path).parent, probes, args.exclude, args.historical_pid)
            for probes in (before, after)
        ):
            load_gate()
            if read_file(Path(path), MAX_MANIFEST) == raw:
                entry["manifest_base64"] = base64.b64encode(raw).decode()
        entries.append(entry)
    end = load_gate()
    stamp = datetime.datetime.now(datetime.timezone.utc).isoformat()  # noqa: UP017 (macOS system Python 3.9)
    sys.stdout.buffer.write(
        encode(
            {
                "observed_at": stamp,
                "source_root": str(root),
                "load_before": start,
                "load_after": end,
                "entries": entries,
            }
        )
    )


def stage(args):
    archived = json.loads(read_file(args.listing))
    ledger = json.loads(read_file(args.ledger))
    indexed = {
        row["dir"]: row
        for row in ledger["rows"]
        if row["host"] == args.ledger_host and row.get("current_manifest_hash")
    }
    baseline = {}
    for run in archived["runs"]:
        for source in run["sources"]:
            path = Path(source["path"])
            row = indexed.get(str(path.parent))
            if (
                not row
                or path != args.source_root / path.parent.name / "run.json"
                or source["sha256"] != row["current_manifest_hash"]
                or source["app"] != row["app"]
                or path.parent.name != row["baseline_run_id"]
                or str(path) in baseline
            ):
                raise ValueError(f"listing and reviewed ledger disagree: {path}")
            baseline[str(path)] = {"source": source, "observed_at": args.baseline_time}
    if not baseline or len(baseline) != len(indexed):
        raise ValueError("incomplete reviewed baseline")
    entries = dict(baseline)
    if args.capture:
        live = json.loads(read_file(args.capture))
        if live["source_root"] != str(args.source_root):
            raise ValueError("capture source root differs from baseline")
        seen = set()
        for entry in live["entries"]:
            source = entry["source"]
            path = Path(source["path"])
            if path != args.source_root / path.parent.name / "run.json" or source["path"] in seen:
                raise ValueError(f"invalid or duplicate captured path: {path}")
            seen.add(source["path"])
            prior = baseline.get(source["path"])
            if prior is not None and any(source[key] != prior["source"][key] for key in ("app", "chat_id")):
                raise ValueError(f"captured identity conflicts with reviewed baseline: {path}")
            encoded = entry.get("manifest_base64")
            if encoded is not None:
                raw = base64.b64decode(encoded, validate=True)
                if sha(raw) != source["sha256"]:
                    raise ValueError(f"captured manifest hash mismatch: {path}")
                if prior is None or source["sha256"] != prior["source"]["sha256"]:
                    # A new or changed observation remains a reference until reviewed.
                    entry.pop("manifest_base64")
            entries[source["path"]] = entry | {"observed_at": live["observed_at"]}
    inventory = {
        "version": 1,
        "checkout_host": args.checkout_host,
        "source_root": str(args.source_root),
        "entries": [entries[path] for path in sorted(entries)],
    }
    sys.stdout.buffer.write(encode(inventory))


def write_new(path, data, mode):
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, mode), "wb") as f:
        os.fchmod(f.fileno(), mode)
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def publish(path, data, mode, replace):
    fd, name = tempfile.mkstemp(prefix=".cleanup-inventory-", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as f:
            os.fchmod(f.fileno(), mode)
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        if replace:
            os.replace(name, path)
        else:
            os.link(name, path)
    finally:
        Path(name).unlink(missing_ok=True)
    sync_directory(path.parent)


def current_hash(path):
    try:
        return sha(read_file(path))
    except FileNotFoundError:
        if os.path.lexists(path):
            raise ValueError(f"inaccessible path: {path}") from None
        return None


def transaction(args):
    root = args.controller_root
    binary = args.runner
    if not root.is_absolute() or not binary.is_absolute():
        raise ValueError("absolute controller root and runner paths are required")
    target = root / NAME
    root_fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        # Serialize apply/undo commands sharing this controller root.
        fcntl.flock(root_fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        backup = args.backup
        if args.action == "prepare":
            installed = read_file(binary)
            if current_hash(target) is not None or sha(installed) != args.expected_runner_sha256:
                raise ValueError("controller inventory or installed runner differs from preflight")
            files = {
                "inventory.json": read_file(args.inventory),
                "runner.before": installed,
                "runner.after": read_file(args.candidate),
            }
            backup.mkdir(mode=0o700)
            for name, data in files.items():
                write_new(backup / name, data, 0o600)
            receipt = {
                "controller_root": str(root),
                "runner": str(binary),
                "runner_mode": stat.S_IMODE(binary.stat().st_mode),
                "sha256": {name: sha(data) for name, data in files.items()},
            }
            write_new(backup / "receipt.json", encode(receipt), 0o600)
            sync_directory(backup)
            sync_directory(backup.parent)
            print(json.dumps(receipt, sort_keys=True))
            return
        receipt = json.loads(read_file(backup / "receipt.json"))
        if receipt["controller_root"] != str(root) or receipt["runner"] != str(binary):
            raise ValueError("backup belongs to a different controller or runner")
        files = {name: read_file(backup / name) for name in ("inventory.json", "runner.before", "runner.after")}
        sums = {name: sha(data) for name, data in files.items()}
        if sums != receipt["sha256"]:
            raise ValueError("backup integrity check failed")
        old, new, want = (sums[key] for key in ("runner.before", "runner.after", "inventory.json"))
        have_inventory, have_runner = current_hash(target), current_hash(binary)
        if have_inventory not in {None, want} or have_runner not in {old, new}:
            raise ValueError("live inventory or runner changed; refusing to overwrite")
        if args.action == "apply":
            if have_inventory is None:
                publish(target, files["inventory.json"], 0o600, replace=False)
            if have_runner == old:
                publish(binary, files["runner.after"], receipt["runner_mode"], replace=True)
            expected = (want, new)
        else:
            if have_runner == new:
                publish(binary, files["runner.before"], receipt["runner_mode"], replace=True)
            if have_inventory == want:
                target.unlink()
                sync_directory(root)
            expected = (None, old)
        result = current_hash(target), current_hash(binary)
        if result != expected:
            raise ValueError("transaction readback did not match receipt")
        print(json.dumps({"inventory_sha256": result[0], "runner_sha256": result[1]}, sort_keys=True))
    finally:
        os.close(root_fd)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="action", required=True)
    remote = commands.add_parser("capture")
    remote.add_argument("--source-root", type=Path, required=True)
    remote.add_argument("--rex", required=True)
    remote.add_argument("--exclude", action="append", default=[])
    remote.add_argument("--historical-pid", action="append", default=[])
    staging = commands.add_parser("stage")
    for option in ("listing", "ledger", "source-root", "capture"):
        staging.add_argument("--" + option, type=Path, required=option != "capture")
    for option in ("checkout-host", "ledger-host", "baseline-time"):
        staging.add_argument("--" + option, required=True)
    for action in ("prepare", "apply", "undo"):
        command = commands.add_parser(action)
        for option in ("controller-root", "runner", "backup"):
            command.add_argument("--" + option, type=Path, required=True)
        if action == "prepare":
            command.add_argument("--candidate", type=Path, required=True)
            command.add_argument("--inventory", type=Path, required=True)
            command.add_argument("--expected-runner-sha256", required=True)
    args = parser.parse_args()
    try:
        {"capture": capture, "stage": stage}.get(args.action, transaction)(args)
    except LoadBlocked as err:
        print(err, file=sys.stderr)
        return LOAD_BLOCKED
    except (OSError, ValueError, KeyError, TypeError) as err:
        print(err, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
