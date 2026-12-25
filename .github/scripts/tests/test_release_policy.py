"""不联网检查发布门禁，并直接执行版本计算和下载后的验包步骤。"""
import os
from pathlib import Path
import runpy
import hashlib
import json
import subprocess
import tempfile
import textwrap
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
RELEASE = (ROOT / ".github/workflows/build-release.yml").read_text(encoding="utf-8")
DUCK = (ROOT / ".github/workflows/duckdb-image.yml").read_text(encoding="utf-8")


class ReleasePolicy(unittest.TestCase):
    def test_same_sha_only(self):
        state = runpy.run_path(str(ROOT / ".github/scripts/wait-ci.py"))["conclusion"]
        run = dict(head_sha="abc", head_branch="main", head_repository={"full_name": "a/b"},
                   status="completed", event="push", conclusion="success")
        for override in (dict(head_sha="xyz"), dict(head_branch="other"), dict(event="pull_request"),
                         dict(head_repository={"full_name": "fork/b"})):
            self.assertEqual(state([run | override], "a/b", "abc"), "missing")
        self.assertEqual(state([run | dict(status="in_progress")], "a/b", "abc"), "pending")
        self.assertEqual(state([run | dict(event="workflow_dispatch")], "a/b", "abc"), "success")
        for value in ("success", "failure", "cancelled"):
            self.assertEqual(state([run | dict(conclusion=value)], "a/b", "abc"), value)

    def test_gate_checks_built_commit_even_if_main_has_advanced(self):
        run = dict(head_sha="built", head_branch="main", head_repository={"full_name": "a/b"},
                   status="completed", event="push", conclusion="success")
        with patch.dict(os.environ, GITHUB_REPOSITORY="a/b", GITHUB_SHA="newer", CI_SHA="built"), \
                patch("subprocess.check_output", return_value=json.dumps({"workflow_runs": [run]})) as api:
            runpy.run_path(str(ROOT / ".github/scripts/wait-ci.py"), run_name="__main__")
            self.assertIn("head_sha=built&branch=main", api.call_args.args[0][-1])

    def test_plugin_skip_not_hidden_by_subtest(self):
        module = runpy.run_path(str(ROOT / ".github/scripts/race-report.py"))
        events = [json.dumps(dict(Action="pass", Package="market-thermometer/internal/plugin/ext", Test=t))
                  for t in module["REQUIRED"]]
        module["report"](events)
        with self.assertRaises(SystemExit):
            module["report"](events[1:] + [events[0].replace('"}', '/sub"}')])

    def test_tampered_archive(self):
        verify = runpy.run_path(str(ROOT / ".github/scripts/verify-assets.py"))["verify"]
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            lines = []
            for target in ("linux_amd64.tar.gz", "linux_arm64.tar.gz", "darwin_arm64.tar.gz", "windows_amd64.zip"):
                name = "mt_v1_" + target
                (folder / name).write_bytes(b"archive")
                lines.append(hashlib.sha256(b"archive").hexdigest() + "  " + name)
            (folder / "SHA256SUMS.txt").write_text("\n".join(lines))
            verify(folder, "v1")
            (folder / name).write_bytes(b"changed")
            with self.assertRaises(ValueError):
                verify(folder, "v1")

    def test_gates(self):
        self.assertIn("uses: ./.github/workflows/ci.yml", RELEASE)
        deploy = (ROOT / ".github/workflows/deploy.yml").read_text(encoding="utf-8")
        gate = deploy.split("      - name: Deploy over SSH")[0].split("      - name: ")[-1]
        self.assertIn("if: github.event_name == 'workflow_run'", gate)
        self.assertIn("CI_SHA: ${{ github.event.workflow_run.head_sha }}", gate)
        self.assertIn("run: python3 .github/scripts/wait-ci.py", gate)
        self.assertNotIn("wait-ci.py", DUCK)
        self.assertIn("needs: [version, build-binaries, verify-go", RELEASE)

    def test_smoke_digest(self):
        self.assertEqual(DUCK.count("uses: docker/build-push-action@"), 1)
        self.assertIn("docker pull", DUCK)
        self.assertIn("docker pull", RELEASE)
        self.assertIn("actions/attest@", RELEASE)
        self.assertEqual(RELEASE.count("actions/attest@"), 3)
        public = (ROOT / ".github/scripts/verify-public.sh").read_text(encoding="utf-8")
        self.assertIn("manifests", public)
        self.assertIn("docker pull", public)

    def test_pinned_inputs(self):
        for name in ("Dockerfile", "Dockerfile.runtime", "Dockerfile.duckdb"):
            for line in (ROOT / name).read_text(encoding="utf-8").splitlines():
                if line.startswith("FROM "):
                    self.assertRegex(line, r"@sha256:[0-9a-f]{64}")
                if "pnpm@" in line:
                    self.assertRegex(line, r"pnpm@11\.\d+\.\d+")

    def test_install_checks_before_extracting(self):
        readme = (ROOT / "README.md").read_text(encoding="utf-8")
        self.assertNotIn("tar -xzf mt_*", readme)
        self.assertLess(readme.index("set -eu"), readme.index("gh attestation verify"))
        self.assertLess(readme.index("--source-digest"), readme.index('tar -xzf "$archive"'))

    def test_release_assets(self):
        self.assertIn("verify-assets.py", RELEASE)
        self.assertIn("subject-path: dist/release/mt_*", RELEASE)

    def test_candidate_then_stable(self):
        script = textwrap.dedent(RELEASE.split("      - name: Compute version & tags")[1]
                                 .split("        run: |\n")[1].split("      # 早点停下")[0])
        with tempfile.TemporaryDirectory() as tmp:
            for tag, pre, expected in [("v2.0.0", "true", False), ("v2.0.0-rc.1", "true", True),
                                       ("v1.1.0", "false", True), ("v2.0.0", "false", True)]:
                env = dict(os.environ, INPUT_VERSION=tag, INPUT_PRERELEASE=pre, INPUT_DRY_RUN="false",
                           GITHUB_REF="refs/heads/main", GITHUB_OUTPUT=tmp + "/out", EVENT_NAME="workflow_dispatch")
                result = subprocess.run(["bash", "-c", "git() { echo abcdef0; }\n" + script],
                                        env=env, capture_output=True)
                self.assertEqual(result.returncode == 0, expected, result.stdout + result.stderr)
