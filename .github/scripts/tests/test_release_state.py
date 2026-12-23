"""release-state.sh 的离线测试：真的 git（本地裸仓库当远端），假的 docker 和 gh。重点是失败后重跑。"""
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent.parent / "release-state.sh"
IMAGE = "ghcr.io/o/r"
PLAIN, DUCKDB, OLD = ("sha256:" + c * 64 for c in "abc")

# 镜像仓库的状态是一个目录：文件名是标签，内容是“digest 提交”。
DOCKER = r"""#!/usr/bin/env bash
[[ "$1 $2" == "buildx imagetools" ]] || exit 9
shift 2
if [[ "$1" == inspect ]]; then
	[[ ! -e "$STATE/registry-down" ]] || { echo "ERROR: connection refused" >&2; exit 1; }
	f="$STATE/tags/${2##*:}"
	[[ -f "$f" ]] || { echo "ERROR: $2: not found" >&2; exit 1; }
	read -r digest rev <"$f"
	if [[ "$4" == *Manifest* ]]; then
		echo "{\"digest\":\"$digest\"}"
	else
		echo "{\"linux/amd64\":{\"config\":{\"Labels\":{\"org.opencontainers.image.revision\":\"$rev\"}}},\"linux/arm64\":{\"config\":{\"Labels\":{\"org.opencontainers.image.revision\":\"$rev\"}}}}"
	fi
else
	[[ ! -e "$STATE/fail-${3##*:}" ]] || { echo "ERROR: push failed" >&2; exit 1; }
	echo "${4#*@} new" >"$STATE/tags/${3##*:}"
fi
"""
GH = r"""#!/usr/bin/env bash
[[ ! -e "$STATE/gh-down" ]] || exit 1
cat "$STATE/published"
"""


@unittest.skipUnless(shutil.which("jq"), "需要 jq")
class ReleaseState(unittest.TestCase):
    def setUp(self):
        self.dir = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        (self.dir / "bin").mkdir()
        self.tags = self.dir / "state" / "tags"
        self.tags.mkdir(parents=True)
        (self.dir / "state" / "published").write_text("nightly\n")
        for name, body in (("docker", DOCKER), ("gh", GH)):
            f = self.dir / "bin" / name
            f.write_bytes(body.encode())
            f.chmod(0o755)
        self.git("init", "-q", "--bare", "origin.git", cwd=self.dir)
        self.git("init", "-q", "work", cwd=self.dir)
        self.git("remote", "add", "origin", "../origin.git")
        self.old, self.new = self.commit("one"), self.commit("two")

    def git(self, *args, cwd=None):
        ident = ["-c", "user.name=t", "-c", "user.email=t@example.invalid"]
        out = subprocess.run(["git", *ident, *args], cwd=cwd or self.dir / "work",
                             check=True, capture_output=True, text=True)
        return out.stdout.strip()

    def commit(self, msg):
        self.git("commit", "-q", "--allow-empty", "-m", msg)
        return self.git("rev-parse", "HEAD")

    def tag(self, name, commit, annotated=True):
        self.git("tag", *(["-a", "-m", name] if annotated else []), name, commit)
        self.git("push", "-q", "origin", f"refs/tags/{name}")

    def remote_tag(self, name):
        out = self.git("ls-remote", "origin", f"refs/tags/{name}^{{}}")
        return out.split()[0] if out else None

    def put(self, tag, digest, commit="x"):
        (self.tags / tag).write_bytes(f"{digest} {commit}\n".encode())

    def digest(self, tag):
        f = self.tags / tag
        return f.read_text().split()[0] if f.exists() else None

    def flag(self, name):
        (self.dir / "state" / name).write_text("")

    def run_script(self, *args):
        env = {**os.environ, "STATE": (self.dir / "state").as_posix(), "GH_TOKEN": "x",
               "GITHUB_REPOSITORY": "o/r", "GIT_AUTHOR_NAME": "t", "GIT_COMMITTER_NAME": "t",
               "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_EMAIL": "t@example.invalid",
               "PATH": str(self.dir / "bin") + os.pathsep + os.environ["PATH"]}
        out = subprocess.run([shutil.which("bash"), SCRIPT.as_posix(), *args], env=env,
                             cwd=self.dir / "work", capture_output=True, text=True,
                             encoding="utf-8")
        self.output = out.stdout + out.stderr
        return out.returncode == 0

    def check(self, tag="v1.0.0"):
        return self.run_script("check", tag, self.new, IMAGE)

    def move(self, tag="v1.0.0"):
        return self.run_script("move-latest", tag, IMAGE, PLAIN, DUCKDB)

    # ---- 推送之前的检查 ----
    def test_first_release(self):
        self.assertTrue(self.check(), self.output)

    def test_resume_after_partial_release_of_same_commit(self):
        self.put("v1.0.0-duckdb", DUCKDB, self.new)
        self.assertTrue(self.check(), self.output)
        self.put("v1.0.0", PLAIN, self.new)
        self.tag("v1.0.0", self.new)
        self.assertTrue(self.check(), self.output)

    def test_stops_if_images_belong_to_another_commit(self):
        for name in ("v1.0.0", "v1.0.0-duckdb"):
            with self.subTest(name):
                self.put(name, OLD, self.old)
                self.assertFalse(self.check())
                self.assertIn("请换新版本号", self.output)
                (self.tags / name).unlink()

    def test_stops_if_git_tag_points_elsewhere(self):
        for name, annotated in (("v1.0.0", True), ("v1.0.1", False)):
            with self.subTest(name):
                self.tag(name, self.old, annotated)
                self.assertFalse(self.check(name))

    def test_stops_if_already_published(self):
        (self.dir / "state" / "published").write_text("v1.0.0\nnightly\n")
        self.tag("v1.0.0", self.new)
        self.assertFalse(self.check())
        self.assertIn("已经发布过", self.output)
        self.assertTrue(self.check("v1.0.0-rc.1"), self.output)

    def test_read_errors_are_not_treated_as_absent(self):
        self.flag("registry-down")
        self.assertFalse(self.check())
        (self.dir / "state" / "registry-down").unlink()
        self.flag("gh-down")
        self.assertFalse(self.check())
        (self.dir / "state" / "gh-down").unlink()
        shutil.rmtree(self.dir / "origin.git")
        self.assertFalse(self.check())

    # ---- 打 tag ----
    def test_push_tag_twice(self):
        self.assertTrue(self.run_script("push-tag", "v1.0.0", self.new), self.output)
        self.assertEqual(self.remote_tag("v1.0.0"), self.new)
        self.assertTrue(self.run_script("push-tag", "v1.0.0", self.new), self.output)
        self.assertIn("跳过", self.output)

    def test_push_tag_when_only_local_tag_exists(self):
        self.git("tag", "-a", "-m", "x", "v1.0.0", self.new)
        self.assertTrue(self.run_script("push-tag", "v1.0.0", self.new), self.output)
        self.assertEqual(self.remote_tag("v1.0.0"), self.new)

    def test_push_tag_refuses_other_commit(self):
        self.tag("v1.0.0", self.old)
        self.assertFalse(self.run_script("push-tag", "v1.0.0", self.new))
        self.assertEqual(self.remote_tag("v1.0.0"), self.old)

    # ---- 移动 latest ----
    def released(self, tag="v1.0.0"):
        self.tag(tag, self.new)
        self.put(tag, PLAIN)
        self.put(f"{tag}-duckdb", DUCKDB)

    def moving(self):
        return [self.digest(t) for t in ("1.0", "latest", "latest-duckdb")]

    def test_move_latest(self):
        self.released()
        self.assertTrue(self.move(), self.output)
        self.assertEqual(self.moving(), [PLAIN, PLAIN, DUCKDB])

    def test_nothing_moves_if_one_image_is_missing_or_changed(self):
        self.released()
        for t in ("latest", "latest-duckdb"):
            self.put(t, OLD)
        self.put("v1.0.0-duckdb", OLD)
        self.assertFalse(self.move())
        (self.tags / "v1.0.0-duckdb").unlink()
        self.assertFalse(self.move())
        self.assertEqual(self.moving(), [None, OLD, OLD])

    def test_retry_after_half_moved(self):
        self.released()
        self.flag("fail-latest-duckdb")
        self.assertFalse(self.move())
        (self.dir / "state" / "fail-latest-duckdb").unlink()
        self.assertTrue(self.move(), self.output)
        self.assertEqual(self.moving(), [PLAIN, PLAIN, DUCKDB])

    def test_late_retry_does_not_move_back(self):
        self.released()
        self.tag("v1.0.10", self.old)
        for t in ("1.0", "latest", "latest-duckdb"):
            self.put(t, OLD)
        self.assertTrue(self.move(), self.output)
        self.assertEqual(self.moving(), [OLD, OLD, OLD])

    def test_patch_of_older_minor_moves_only_its_minor(self):
        self.released()
        self.tag("v1.10.0", self.old)
        self.tag("v2.0.0-rc.1", self.old)
        for t in ("latest", "latest-duckdb"):
            self.put(t, OLD)
        self.assertTrue(self.move(), self.output)
        self.assertEqual(self.moving(), [PLAIN, OLD, OLD])

    def test_prerelease_cannot_move_latest(self):
        self.released("v1.0.0-rc.1")
        self.assertFalse(self.move("v1.0.0-rc.1"))
        self.assertIsNone(self.digest("latest"))

    # ---- Release 要不要标成 Latest ----
    def is_latest(self, tag):
        self.assertTrue(self.run_script("is-latest", tag), self.output)
        return self.output.strip()

    def test_release_latest_follows_same_rule_as_image(self):
        self.tag("v1.0.9", self.old)
        self.tag("v1.0.10", self.new)
        self.tag("v1.1.0-rc.1", self.new)
        self.assertEqual(self.is_latest("v1.0.10"), "true")
        self.assertEqual(self.is_latest("v1.0.9"), "false")
        self.assertEqual(self.is_latest("v1.1.0-rc.1"), "false")
        self.tag("v1.1.0", self.new)
        self.tag("v1.0.11", self.new)
        self.assertEqual(self.is_latest("v1.0.11"), "false")

    def test_is_latest_fails_if_remote_unreadable(self):
        shutil.rmtree(self.dir / "origin.git")
        self.assertFalse(self.run_script("is-latest", "v1.0.0"))

    def test_workflow_always_passes_explicit_latest(self):
        text = (SCRIPT.parent.parent / "workflows" / "build-release.yml").read_text(encoding="utf-8")
        self.assertIn('release-state.sh is-latest "${TAG}"', text)
        self.assertIn('EXTRA_ARGS+=("--latest=${LATEST}")', text)
        self.assertNotIn("(--latest)", text)


if __name__ == "__main__":
    unittest.main()
