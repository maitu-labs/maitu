"""发版、快速开始、镜像清理脚本的离线测试：python3 -m unittest discover -s .github/scripts/tests"""
import datetime as dt
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent))
import image_cleanup  # noqa: E402
import quickstart  # noqa: E402
import release_notes  # noqa: E402

README = """# 标题
## 快速开始

说明。

```bash
mkdir -p maitu/data && cd maitu
docker run -d --name maitu -p 127.0.0.1:8080:8080 ghcr.io/maitu-labs/maitu:latest
sleep 5; sudo cat data/setup-token
```

```bash
第二段不要
```

## 能做什么
"""

CHANGELOG = """# 更新记录

## [未发布]

## [1.1.0] - 2027-01-05

### 新增
- 一条。
[不是链接定义] 的正文要留下。

## [1.0.0] - 待发布

- 第一版。

[未发布]: https://example.invalid/compare
[1.0.0]: https://example.invalid/tag
"""


class Quickstart(unittest.TestCase):
    def test_extract_first_block_only(self):
        code = quickstart.extract(README)
        self.assertTrue(code.startswith("mkdir"))
        self.assertNotIn("第二段", code)
        self.assertEqual(quickstart.image(code), "ghcr.io/maitu-labs/maitu:latest")

    def test_replace_image(self):
        out = quickstart.with_image(quickstart.extract(README), "ghcr.io/a/b:v1.0.0")
        self.assertIn(" ghcr.io/a/b:v1.0.0\n", out)
        self.assertNotIn("maitu-labs", out)

    def test_rejects_bad_readme(self):
        for old, new in [
            ("## 快速开始", "## 开始"),
            ("127.0.0.1:8080:8080", "8080:8080"),
            ("-p 127.0.0.1:8080:8080", ""),
            ("setup-token", "x"),
            ("```bash\nmkdir", "```\nmkdir"),
        ]:
            with self.subTest(old), self.assertRaises(ValueError):
                quickstart.extract(README.replace(old, new))


class ReleaseNotes(unittest.TestCase):
    def body(self, tag):
        return release_notes.changelog_body(CHANGELOG, tag)

    def test_takes_only_its_section(self):
        body = self.body("v1.1.0")
        self.assertIn("一条", body)
        self.assertIn("[不是链接定义] 的正文要留下。", body)
        self.assertNotIn("第一版", body)

    def test_prerelease_falls_back_to_base_version(self):
        self.assertEqual(self.body("v1.0.0-rc.1"), "- 第一版。")

    def test_prefers_own_prerelease_section(self):
        text = CHANGELOG + "\n## [1.0.0-rc.2] - 2027-01-01\n\n- 候选。\n"
        self.assertEqual(release_notes.changelog_body(text, "v1.0.0-rc.2"), "- 候选。")

    def test_rejects_missing_unreleased_and_similar_versions(self):
        for tag in ("v1.0.0", "v1.0.1", "v1.1", "v11.0", "v2.0.0-rc.1"):
            with self.subTest(tag), self.assertRaises(ValueError):
                self.body(tag)

    def test_render(self):
        out = release_notes.render(CHANGELOG, README, "v1.1.0", "ghcr.io/a/b", "abc", "now")
        self.assertIn("-p 127.0.0.1:8080:8080 ghcr.io/a/b:v1.1.0", out)
        self.assertIn("setup-token", out)
        self.assertIn("等几秒令牌文件才会出现", out)
        self.assertIn("先运行 `docker rm maitu`", out)
        self.assertIn("`ghcr.io/a/b:v1.1.0-duckdb`", out)
        self.assertNotIn("预发布", out)
        rc = release_notes.render(CHANGELOG, README, "v1.0.0-rc.1", "ghcr.io/a/b", "abc", "now")
        self.assertIn("预发布", rc)

    def test_relative_links_point_to_the_tag(self):
        text = CHANGELOG.replace(
            "- 一条。",
            "- 见[部署说明](docs/deploy.md#3-数据备份)、[说明](./README.md)、[外部](https://example.invalid/a)、"
            "[本页](#新增)、[邮件](mailto:a@example.invalid)，写法是 `[名](docs/x.md)`。",
        )
        out = release_notes.render(text, README, "v1.1.0", "ghcr.io/a/b", "abc", "now")
        self.assertIn("[部署说明](https://github.com/a/b/blob/v1.1.0/docs/deploy.md#3-数据备份)", out)
        self.assertIn("[说明](https://github.com/a/b/blob/v1.1.0/README.md)", out)
        for kept in (
            "[外部](https://example.invalid/a)",
            "[本页](#新增)",
            "[邮件](mailto:a@example.invalid)",
            "`[名](docs/x.md)`",
        ):
            self.assertIn(kept, out)

    def test_real_changelog_has_no_relative_links_left(self):
        root = pathlib.Path(__file__).resolve().parents[3]
        changelog = (root / "CHANGELOG.md").read_text(encoding="utf-8")
        out = release_notes.render(changelog, README, "v1.0.0-rc.1", "ghcr.io/a/b", "abc", "now")
        self.assertNotRegex(out, r"\]\((?!https?://|#)")


NOW = dt.datetime(2027, 1, 31, tzinfo=dt.timezone.utc)


def ver(digest, *tags, days=30, updated=None):
    at = lambda d: (NOW - dt.timedelta(days=d)).isoformat().replace("+00:00", "Z")
    return {
        "id": digest,
        "digest": digest,
        "tags": list(tags),
        "created_at": at(days),
        "updated_at": at(days if updated is None else updated),
    }


def no_children(digests):
    return set()


class ImageCleanup(unittest.TestCase):
    def doomed(self, versions, open_prs=(), children=no_children, only_pr=None):
        got, self.notes = image_cleanup.plan(versions, set(open_prs), NOW, children, only_pr)
        return {v["digest"] for v, _ in got}

    deployed = ver("cur", "test-server", days=40)

    def test_never_deletes_other_tags(self):
        keep = ["v1.0.0", "1.0.0", "1.0", "latest", "v1.0.0-rc.1",
                "v1.0.0-duckdb", "v1.0.0-rc.1-duckdb", "latest-duckdb", "nightly", "main",
                "test-server", "test-server-previous", "pr-x", "pr-01", "sha-123", "sha-12345678"]
        versions = [ver(f"d{i}", t, days=400) for i, t in enumerate(keep)]
        self.assertEqual(self.doomed(versions), set())

    def test_pr_tags(self):
        versions = [self.deployed, ver("a", "pr-1"), ver("b", "pr-2"), ver("c", "pr-1", "pr-2"),
                    ver("d", "pr-1", "v1.0.0")]
        self.assertEqual(self.doomed(versions, open_prs=[2]), {"a"})

    def test_keeps_recent_20_sha(self):
        shas = [ver(f"s{i}", f"sha-{i:07x}", days=i) for i in range(25)]
        self.assertEqual(self.doomed([self.deployed, *shas]), {f"s{i}" for i in range(20, 25)})

    def test_old_sha_in_use_is_kept(self):
        shas = [ver(f"s{i}", f"sha-{i:07x}", days=i) for i in range(20)]
        used = [ver("cur", "sha-aaaaaaa", "test-server", days=90),
                ver("prev", "sha-bbbbbbb", "test-server-previous", days=91),
                ver("old", "sha-ccccccc", days=92)]
        self.assertEqual(self.doomed(shas + used), {"old"})

    def test_untagged_by_age_and_reference(self):
        asked = []

        def children(digests):
            asked.extend(digests)
            return {"arch"}

        versions = [self.deployed, ver("arch"), ver("orphan"), ver("young", days=6),
                    ver("just-untagged", days=60, updated=1), ver("gone", "pr-1")]
        self.assertEqual(self.doomed(versions, children=children), {"orphan", "gone"})
        # 只问保留版本的组成，过期标签的组成部分随后按无标签处理。
        self.assertEqual(set(asked), {"cur", "young", "just-untagged"})

    def test_without_deployed_tag_only_pr_is_deleted(self):
        shas = [ver(f"s{i}", f"sha-{i:07x}", days=i) for i in range(25)]
        self.assertEqual(self.doomed([*shas, ver("u"), ver("p", "pr-1")]), {"p"})
        self.assertTrue(self.notes)

    def test_manifest_error_stops_everything(self):
        def broken(digests):
            raise RuntimeError("读不到")

        with self.assertRaises(RuntimeError):
            self.doomed([self.deployed, ver("u")], children=broken)

    def test_single_pr_mode(self):
        versions = [ver("a", "pr-1"), ver("b", "pr-2"), ver("c", "pr-1", "pr-3"),
                    ver("d", "pr-1", "sha-1234567"), ver("u")]
        self.assertEqual(self.doomed(versions, open_prs=[3], only_pr=1), {"a"})
        # 关闭后马上又打开的不删。
        self.assertEqual(self.doomed(versions, open_prs=[1, 3], only_pr=1), set())


class FakeRequest:
    """代替 image_cleanup.request：按地址返回数据，记下删除请求。"""

    def __init__(self, routes):
        self.routes, self.deleted = routes, []

    def __call__(self, url, headers, method="GET"):
        path = url.removeprefix("https://api.github.com")
        if method == "DELETE":
            self.deleted.append(path)
            return b"", {}
        if path not in self.routes:
            raise image_cleanup.NotFound(url)
        return json.dumps(self.routes[path]).encode(), {}


class GitHubApi(unittest.TestCase):
    def client(self, owner_type, routes):
        fake = FakeRequest({"/users/Own": {"type": owner_type}, **routes})
        for patcher in (
            mock.patch.object(image_cleanup, "request", fake),
            mock.patch.dict(os.environ, {"GITHUB_API_URL": "https://api.github.com"}),
        ):
            patcher.start()
            self.addCleanup(patcher.stop)
        return image_cleanup.GitHub("Own/Repo", "t"), fake

    def test_package_path_by_owner_type(self):
        self.assertEqual(self.client("User", {})[0].package, "/users/Own/packages/container/repo")
        self.assertEqual(
            self.client("Organization", {})[0].package, "/orgs/Own/packages/container/repo"
        )

    def test_delete_only_if_tags_unchanged(self):
        base = "/orgs/Own/packages/container/repo/versions/"
        raw = lambda *tags: {"id": 1, "name": "d", "created_at": "", "updated_at": "",
                             "metadata": {"container": {"tags": list(tags)}}}
        gh, fake = self.client("Organization", {base + "1": raw("pr-1"), base + "2": raw("main")})
        self.assertTrue(gh.delete({"id": 1, "tags": ["pr-1"]}))
        self.assertFalse(gh.delete({"id": 2, "tags": ["pr-1"]}))
        self.assertFalse(gh.delete({"id": 3, "tags": []}))
        self.assertEqual(fake.deleted, [base + "1"])


class CheckNoTpc(unittest.TestCase):
    def check(self, content):
        script = pathlib.Path(__file__).resolve().parent.parent / "check-no-tpc.sh"
        with tempfile.TemporaryDirectory() as d:
            (pathlib.Path(d) / "mt").write_bytes(content)
            return subprocess.run(
                [shutil.which("bash"), script.as_posix(), "mt"], cwd=d, capture_output=True
            ).returncode

    def test_detects_linked_extension(self):
        icu = b"\x00N6duckdb12IcuExtensionE\x00\xff"
        self.assertEqual(self.check(icu + b"dsdgen tpch_queries"), 0)
        self.assertEqual(self.check(icu + b"N6duckdb13TpchExtensionE\x00"), 1)
        self.assertEqual(self.check(icu + b"N6duckdb14TpcdsExtensionE\x00"), 1)

    def test_fails_without_control(self):
        self.assertEqual(self.check(b"no duckdb here"), 1)
        self.assertEqual(self.check(b""), 1)


if __name__ == "__main__":
    unittest.main()
