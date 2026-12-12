"""Exercise the Demo launcher with stand-ins for Xcode and its result reader."""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[3] / "Demo" / "run-ui-tests.sh"


class DemoLaunchTests(unittest.TestCase):
    def setUp(self) -> None:
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.products = self.root / "tmp/ui-ios/Build/Products"
        self.products.mkdir(parents=True)
        self.manifest = self.products / "FeedbackDemo_SDK-iOS_iphonesimulator27.2-arm64.xctestrun"
        self.manifest.touch()  # Left by a previous build.
        (self.products / "FeedbackDemo_SDK-iPad_iphonesimulator27.2-arm64.xctestrun").touch()
        self.tool("xcrun", """if [[ $1 == lldb ]]; then echo "$@" >> calls; else echo '{"testNodes":[]}'; fi""")

    def tool(self, name: str, body: str) -> None:
        executable = self.root / name
        executable.write_text("#!/bin/bash\nset -eu\n" + body)
        executable.chmod(0o755)

    def run_demo(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["bash", str(SCRIPT), "ios", "FeedbackDemo", "SDK-iOS", "platform=iOS Simulator,id=demo", "4"],
            env={**os.environ, "PATH": f"{self.root}:{os.environ['PATH']}"},
            cwd=self.root,
            check=False,
            capture_output=True,
            text=True,
        )

    def test_warms_lldb_between_build_and_simulator_launch(self) -> None:
        self.tool(
            "xcodebuild",
            """
echo "$@" >> calls
if [[ $1 == build-for-testing ]]; then
  touch tmp/ui-ios/Build/Products/FeedbackDemo_SDK-iOS_iphonesimulator27.2-arm64.xctestrun
else
  mkdir tmp/ui-ios.xcresult
fi
""",
        )
        result = self.run_demo()
        self.assertEqual(result.returncode, 0, result.stderr)
        build, warmup, launch = (self.root / "calls").read_text().splitlines()
        self.assertTrue(build.startswith("build-for-testing "))
        self.assertIn("-testPlan SDK-iOS", build)
        self.assertEqual(warmup, "lldb --version")
        args = launch.split()
        self.assertEqual(args[0], "test-without-building")
        self.assertEqual(self.root / args[args.index("-xctestrun") + 1], self.manifest)
        self.assertNotIn("-project", args)
        self.assertNotIn("-scheme", args)
        self.assertIn("-retry-tests-on-failure", args)

    def test_missing_plan_cannot_run_stale_products(self) -> None:
        self.tool("xcodebuild", 'echo "$@" >> calls')
        result = self.run_demo()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len((self.root / "calls").read_text().splitlines()), 1)
