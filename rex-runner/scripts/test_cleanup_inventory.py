import base64
import importlib.util
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

SCRIPT = Path(__file__).with_name("cleanup-inventory.py")
spec = importlib.util.spec_from_file_location("cleanup_inventory", SCRIPT)
inventory = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inventory)


class InventoryTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.base = Path(scratch.name)
        self.controller = self.base / "controller"
        self.controller.mkdir()
        self.runner = self.base / "runner"
        self.runner.write_bytes(b"installed")
        self.runner.chmod(0o751)
        self.candidate = self.base / "candidate"
        self.candidate.write_bytes(b"candidate")
        self.backup = self.base / "backup"
        self.catalog = self.base / "catalog.json"
        self.target = self.controller / inventory.NAME
        self.source_root = self.base / "source"
        self.source_root.mkdir()
        self.run_dir = self.source_root / "fixture-run"
        self.run_dir.mkdir()
        self.source_file = self.run_dir / "run.json"
        self.source = {
            "chat_id": "fixture-run",
            "app": "fixture-app",
            "dir": str(self.run_dir),
            "status": "done",
            "rex_block_id": "block:fixture",
            "rex_session_id": "session:fixture",
            "session_id": "agent-session-fixture",
        }
        self.original = json.dumps(self.source).encode()
        self.source_file.write_bytes(self.original)
        self.checked = {
            "path": str(self.source_file),
            "sha256": inventory.sha(self.original),
            **self.source,
        }

    def command(self, *args, ok=True):
        proc = subprocess.run([sys.executable, SCRIPT, *args], check=False, capture_output=True)
        if ok:
            self.assertEqual(proc.returncode, 0, proc.stderr.decode())
        else:
            self.assertNotEqual(proc.returncode, 0)
        return proc

    def transaction(self, action, *args, ok=True):
        return self.command(
            action,
            "--controller-root",
            self.controller,
            "--runner",
            self.runner,
            "--backup",
            self.backup,
            *args,
            ok=ok,
        )

    def stage(self, capture=None, ok=True):
        listing, ledger = self.base / "listing.json", self.base / "ledger.json"
        listing.write_text(json.dumps({"runs": [{"sources": [self.checked]}]}))
        ledger.write_text(
            json.dumps(
                {
                    "rows": [
                        {
                            "host": "fixture",
                            "dir": str(self.run_dir),
                            "current_manifest_hash": self.checked["sha256"],
                            "baseline_run_id": "fixture-run",
                            "app": "fixture-app",
                        }
                    ]
                }
            )
        )
        args = ["--capture", capture] if capture else []
        return self.command(
            "stage",
            "--source-root",
            self.source_root,
            "--checkout-host",
            "fixture-host",
            "--listing",
            listing,
            "--ledger",
            ledger,
            "--ledger-host",
            "fixture",
            "--baseline-time",
            "2026-01-01T00:00:00Z",
            *args,
            ok=ok,
        )

    def prepare(self):
        self.catalog.write_bytes(self.stage().stdout)
        self.transaction(
            "prepare",
            "--candidate",
            self.candidate,
            "--inventory",
            self.catalog,
            "--expected-runner-sha256",
            inventory.sha(b"installed"),
        )

    def test_apply_retry_undo_and_guarded_readback(self):
        self.prepare()
        self.assertFalse(self.target.exists())
        self.transaction("apply")
        self.transaction("apply")
        self.assertEqual(self.target.read_bytes(), self.catalog.read_bytes())
        self.assertEqual(self.runner.read_bytes(), b"candidate")
        self.assertEqual(self.runner.stat().st_mode & 0o777, 0o751)
        self.target.write_bytes(b"replaced")
        self.transaction("undo", ok=False)
        self.assertEqual(self.runner.read_bytes(), b"candidate")
        self.assertEqual(self.target.read_bytes(), b"replaced")
        self.target.write_bytes(self.catalog.read_bytes())
        self.transaction("undo")
        self.transaction("undo")
        self.assertFalse(self.target.exists())
        self.assertEqual(self.runner.read_bytes(), b"installed")
        self.assertEqual(self.source_file.read_bytes(), self.original)
        self.assertTrue(self.run_dir.is_dir())

    def test_resume_after_inventory_was_published(self):
        self.prepare()
        self.target.write_bytes(self.catalog.read_bytes())
        self.transaction("apply")
        self.assertEqual(self.target.read_bytes(), self.catalog.read_bytes())
        self.transaction("undo")
        self.assertEqual(self.runner.read_bytes(), b"installed")

    def test_bad_backup_never_changes_controller(self):
        self.prepare()
        (self.backup / "inventory.json").write_bytes(b"tampered")
        self.transaction("apply", ok=False)
        self.assertEqual(self.runner.read_bytes(), b"installed")
        self.assertFalse(self.target.exists())

    def test_live_or_ambiguous_run_only_gets_a_reference(self):
        allowed = ("", "1 init\n", "n/other\n")
        self.assertTrue(inventory.copy_candidate(self.source, self.run_dir, allowed, [], []))
        missing_session = {key: value for key, value in self.source.items() if key != "session_id"}
        self.assertFalse(inventory.copy_candidate(missing_session, self.run_dir, allowed, [], []))
        for probes, excluded, historical_pid in (
            (None, [], []),
            (("block:fixture", "", ""), [], []),
            (("", "7 codex resume agent-session-fixture", ""), [], []),
            (("", "", f"n{self.run_dir}/worktree"), [], []),
            (allowed, [self.run_dir.name], []),
            (allowed, [], [self.run_dir.name]),
        ):
            self.assertFalse(inventory.copy_candidate(self.source, self.run_dir, probes, excluded, historical_pid))

    def test_both_load_thresholds_are_strict(self):
        for values, expected in [
            ("{ 79.9 99.9 0 }", [79.9, 99.9]),
            ("{ 80 0 0 }", None),
            ("{ 0 100 0 }", None),
            ("{ broken }", None),
        ]:
            with patch.object(inventory.subprocess, "check_output", return_value=values):
                if expected:
                    self.assertEqual(inventory.load_gate(), expected)
                else:
                    with self.assertRaises(inventory.LoadBlocked):
                        inventory.load_gate()

    def test_checked_live_bytes_are_preserved_and_changed_bytes_become_references(self):
        capture = self.base / "capture.json"

        def write_capture(raw, checksum=None):
            data = {
                "source_root": str(self.source_root),
                "observed_at": "2026-01-02T00:00:00Z",
                "entries": [
                    {
                        "source": self.checked | {"sha256": checksum or inventory.sha(raw)},
                        "manifest_base64": base64.b64encode(raw).decode(),
                    }
                ],
            }
            capture.write_bytes(inventory.encode(data))

        write_capture(self.original)
        (entry,) = json.loads(self.stage(capture).stdout)["entries"]
        self.assertEqual(base64.b64decode(entry["manifest_base64"]), self.original)
        write_capture(self.original + b" ")
        (entry,) = json.loads(self.stage(capture).stdout)["entries"]
        self.assertNotIn("manifest_base64", entry)
        write_capture(self.original + b" ", self.checked["sha256"])
        self.stage(capture, ok=False)


if __name__ == "__main__":
    unittest.main()
