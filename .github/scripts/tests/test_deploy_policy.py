"""部署凭据只在 main 上的部署步骤使用，所有 PR 只构建和冒烟。"""
from pathlib import Path
import re
import unittest


WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"


class DeployPolicyTest(unittest.TestCase):
    def test_only_main_deploy_can_read_credentials(self):
        deploy = (WORKFLOWS / "deploy.yml").read_text()
        self.assertNotIn("pull_request", deploy)
        job = deploy.split("\n  deploy:\n")[1].split("\n  record:\n")[0]
        guard = job.split("    if: >-\n")[1].split("    runs-on:")[0]
        self.assertEqual(" ".join(guard.split()), (
            "github.ref == 'refs/heads/main' && (github.event_name == 'workflow_dispatch' || "
            "(github.event_name == 'workflow_run' && github.event.workflow_run.event == 'push' && "
            "github.event.workflow_run.conclusion == 'success' && "
            "github.event.workflow_run.path == '.github/workflows/image.yml' && "
            "github.event.workflow_run.head_branch == 'main' && "
            "github.event.workflow_run.head_repository.full_name == github.repository))"
        ))
        self.assertIn("ref: ${{ github.sha }}", job)
        ssh = job.split("      - name: Deploy over SSH\n")[1].split("\n      - ")[0]
        for key in ("SSH_KEY", "HOST", "PORT", "USER", "KNOWN_HOSTS"):
            line = "          DEPLOY_%s: ${{ secrets.DEPLOY_%s }}" % (key, key)
            self.assertIn(line, ssh)
            deploy = deploy.replace(line, "", 1)

        # 除上述五处，只允许显式读取 GITHUB_TOKEN。也禁用动态索引、整个上下文和继承。
        for path in WORKFLOWS.iterdir():
            if path.suffix not in (".yml", ".yaml"):
                continue
            with self.subTest(workflow=path.name):
                source = deploy if path.name == "deploy.yml" else path.read_text()
                source = re.sub(r"(?m)^\s*#.*$", "", source)
                source = source.replace("secrets.GITHUB_TOKEN", "")
                self.assertNotRegex(source, r"(?i)\bsecrets\b\s*:\s*inherit")
                for expr in re.findall(r"\$\{\{(.*?)\}\}", source, re.S):
                    self.assertNotRegex(expr, r"(?i)\bsecrets\b")
                self.assertNotRegex(source, r"(?i)\bsecrets\s*[.\[]|\bDEPLOY_")

    def test_deploy_uses_only_the_current_repository(self):
        deploy = (WORKFLOWS / "deploy.yml").read_text()
        self.assertNotIn("inputs.image", deploy)
        self.assertNotIn("mistquay/market-thermometer", deploy)
        self.assertIn('image="ghcr.io/${GITHUB_REPOSITORY,,}"', deploy)
        self.assertIn('ref="$image@$digest"', deploy)

    def test_pr_smoke_has_no_write_permission(self):
        image = (WORKFLOWS / "image.yml").read_text()
        smoke, publish = image.split("\n  publish:\n")
        self.assertIn("pull_request:", smoke)
        self.assertIn("push: false", smoke)
        self.assertNotIn(": write", smoke)
        self.assertIn("if: github.event_name != 'pull_request' && github.ref == 'refs/heads/main'", publish)
        self.assertIn("push: true", publish)
        self.assertNotIn("cosign", image)
