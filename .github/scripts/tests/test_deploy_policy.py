"""逐个检查预览入口、发布权限和部署签名。"""
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[3]


def workflow(name):
    return (ROOT / ".github/workflows" / (name + ".yml")).read_text(encoding="utf-8")


class DeployPolicy(unittest.TestCase):
    def test_pr_has_no_deployment_credentials_or_package_write(self):
        image = workflow("image")
        self.assertNotRegex(image, r"secrets\.(MAIN_)?DEPLOY_")
        self.assertNotIn("secrets.PREVIEW_", image)
        self.assertIn("if: github.event_name != 'pull_request'", image)
        self.assertNotIn("packages: write", image.split("  publish:")[0])
        self.assertIn("push: false", image)

    def test_preview_uses_main_scripts_and_preview_key(self):
        preview = workflow("preview")
        self.assertIn("workflow_run:", preview)
        self.assertIn("pull_request_target:", preview)
        self.assertIn("unlabeled, closed", preview)
        self.assertIn("workflow_run.head_repository.full_name == github.repository", preview)
        self.assertIn("workflow_run.pull_requests[0].number", preview)
        self.assertIn("workflow_run.head_sha", preview)
        self.assertIn("environment: preview", preview)
        self.assertNotRegex(preview, r"secrets\.(MAIN_)?DEPLOY_")
        self.assertIn("secrets.PREVIEW_SSH_KEY", preview)
        self.assertEqual(preview.count("uses: actions/checkout@"), 1)
        self.assertIn("ref: ${{ github.sha }}", preview)
        self.assertIn("preview-up", preview)
        self.assertIn("preview-down", preview)

    def test_deploy_requires_main_signature(self):
        self.assertIn("environment: deployment", workflow("deploy"))
        self.assertIn("cosign sign", workflow("image"))
        wrapper = (ROOT / "deploy/deploy-wrapper.sh").read_text(encoding="utf-8")
        self.assertIn("image.yml@refs/heads/main", wrapper)
        self.assertLess(wrapper.index("cosign verify"), wrapper.index("exec sudo"))
