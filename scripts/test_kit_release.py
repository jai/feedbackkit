"""scripts/kit-release.sh on fixture repositories: only paths that ship in the kit cut a candidate or reach its notes.

Needs git-cliff: GIT_CLIFF names the command (default: npx --yes git-cliff@2.14.2, as the script).
"""

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "kit-release.sh"
CLIFF = Path(__file__).resolve().parent.parent / "cliff.toml"
# The bash lint-kit runs the script with: /bin/bash is 3.2 on its macOS runner, 5 on Ubuntu.
BASH = "/bin/bash" if Path("/bin/bash").exists() else "bash"


class Repo:
    def __init__(self, test: unittest.TestCase) -> None:
        self.cwd = Path(tempfile.mkdtemp(prefix="kit-release-"))
        test.addCleanup(shutil.rmtree, self.cwd, ignore_errors=True)
        self.git("init", "--quiet", "--template=", "--initial-branch=main")
        for key, value in [
            ("user.name", "Release fixture"),
            ("user.email", "fixture@example.com"),
            ("commit.gpgSign", "false"),
            ("tag.gpgSign", "false"),
            ("core.hooksPath", "/dev/null"),
        ]:
            self.git("config", key, value)
        # git-cliff reads the cliff.toml beside the script; the fixture holds a copy as a kit path.
        self.commit(
            "fix(kit): explain feedback send failures (#83)",
            {
                "Sources/FeedbackKit/Send.swift": "send v1\n",
                "rex-runner/internal/triage.go": "triage v1\n",
                ".github/workflows/rex-runner.yml": "name: rex-runner\n",
                ".github/workflows/release.yml": "name: release\n",
                "cliff.toml": CLIFF.read_text(),
            },
        )
        self.git("tag", "v0.52.1")

    def git(self, *args: str) -> str:
        return subprocess.run(["git", *args], cwd=self.cwd, check=True, capture_output=True, text=True).stdout.strip()

    def commit(self, message: str, files: dict[str, str]) -> str:
        for path, contents in files.items():
            (self.cwd / path).parent.mkdir(parents=True, exist_ok=True)
            (self.cwd / path).write_text(contents)
        self.git("add", ".")
        self.git("commit", "--quiet", "-m", message)
        return self.git("rev-parse", "--short", "HEAD")

    def run(self, *args: str) -> str:
        env = {**os.environ, "NO_COLOR": "1"}
        return subprocess.run(
            [BASH, str(SCRIPT), *args], cwd=self.cwd, env=env, check=True, capture_output=True, text=True
        ).stdout.strip()

    def candidate(self) -> str:
        return self.run("candidate")

    def notes(self, tag: str) -> list[str]:
        return [line for line in self.run("notes", tag).splitlines() if line.startswith("- ")]


RUNNER_FIXES = [
    ("fix(rex-runner): name Claude first-run stalls (#85)", "stalls"),
    ("fix(rex-runner): fall back to a Claude judge when Codex triage fails (#86)", "judge"),
    ("fix(rex-runner): don't close an issue at a release that reverts its fix (#87)", "reverts"),
    ("fix(rex-runner): skip triage for release clock FYI copies (#89)", "fyi"),
]


def runner_fixes(repo: Repo) -> None:
    for message, body in RUNNER_FIXES:
        repo.commit(message, {"rex-runner/internal/triage.go": f"triage {body}\n"})


class KitReleaseTest(unittest.TestCase):
    def test_main_after_v0_52_1_with_only_runner_fixes_cuts_nothing(self) -> None:
        # main on 14 Dec: v0.52.1, then #85, #86, #87 and #89, all fix(rex-runner), and no kit change.
        repo = Repo(self)
        runner_fixes(repo)
        self.assertEqual(repo.candidate(), "")

    def test_runner_fixes_and_a_non_releasing_kit_change_cut_nothing(self) -> None:
        # The kit's files differ from v0.52.1, so git-cliff decides: the runner's fixes are out of its scope.
        repo = Repo(self)
        runner_fixes(repo)
        repo.commit("ci(release): count only kit paths", {".github/workflows/release.yml": "name: release v2\n"})
        self.assertEqual(repo.candidate(), "")

    def test_a_fix_to_the_runner_workflow_cuts_nothing(self) -> None:
        repo = Repo(self)
        repo.commit("fix(rex-runner): run the race tests", {".github/workflows/rex-runner.yml": "name: rex v2\n"})
        repo.commit("docs: explain the runner", {".github/workflows/release.yml": "name: release v2\n"})
        self.assertEqual(repo.candidate(), "")

    def test_a_kit_fix_bumps_the_patch(self) -> None:
        repo = Repo(self)
        head = repo.commit("fix(kit): retry a failed send", {"Sources/FeedbackKit/Send.swift": "send v2\n"})
        self.assertEqual(repo.candidate(), f"rc-kit-v0.52.2-{head}")

    def test_a_mixed_range_bumps_by_the_kit_and_its_notes_list_only_the_kit(self) -> None:
        repo = Repo(self)
        runner_fixes(repo)
        repo.commit("feat(rex-runner): triage with a judge", {"rex-runner/internal/judge.go": "judge\n"})
        repo.commit("fix(kit): retry a failed send", {"Sources/FeedbackKit/Send.swift": "send v2\n"})
        head = repo.commit("fix(rex-runner): log the judge", {"rex-runner/internal/judge.go": "judge v2\n"})
        # A patch, not the minor the runner's feat would make.
        self.assertEqual(repo.candidate(), f"rc-kit-v0.52.2-{head}")
        self.assertEqual(repo.notes("v0.52.2"), ["- retry a failed send"])

    def test_a_commit_that_changes_the_kit_and_the_runner_counts(self) -> None:
        repo = Repo(self)
        head = repo.commit(
            "feat(kit): let app owners purge deleted chats (#82)",
            {"Sources/FeedbackKit/Purge.swift": "purge\n", "rex-runner/internal/purge.go": "purge\n"},
        )
        self.assertEqual(repo.candidate(), f"rc-kit-v0.53.0-{head}")
        self.assertEqual(repo.notes("v0.53.0"), ["- let app owners purge deleted chats (#82)"])

    def test_a_kit_change_and_its_revert_cut_nothing_even_after_a_later_kit_commit(self) -> None:
        repo = Repo(self)
        repo.commit("fix(kit): retry a failed send", {"Sources/FeedbackKit/Send.swift": "send v2\n"})
        repo.git("revert", "--no-edit", "HEAD")
        self.assertEqual(repo.candidate(), "")
        repo.commit("ci(release): count only kit paths", {".github/workflows/release.yml": "name: release v2\n"})
        self.assertEqual(repo.candidate(), "")

    def test_a_candidate_tested_before_is_not_cut_again(self) -> None:
        repo = Repo(self)
        head = repo.commit("fix(kit): retry a failed send", {"Sources/FeedbackKit/Send.swift": "send v2\n"})
        repo.git("tag", f"rc-kit-v0.52.2-{head}")
        self.assertEqual(repo.candidate(), "")


if __name__ == "__main__":
    unittest.main()
