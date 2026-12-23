#!/usr/bin/env python3
"""清理 GHCR 镜像包里的旧版本。默认只列不删，加 --delete 才真删。

规则（同一个版本可以有几个标签，要全部标签都过期才删）：
  pr-N       PR 关闭后删；
  sha-<7位>  留最近 20 个；
  无标签     超过 7 天、且不是任何保留版本的组成部分时删；
  其他标签   一律不删：正式版（v1.2.3、1.2.3、1.2、latest）、nightly、main、
             test-server / test-server-previous（deploy.yml 记录的测试机当前和上一个版本）。

多架构镜像的标签指向一份清单，清单再指向每个架构的镜像，后者在 GHCR 里都是“无标签版本”。
删之前要读出所有保留版本的清单，把它们引用的 digest 一起留下，否则 :latest 会拉不下来。
任何一步读取失败都直接退出，不删东西。

用法：
  image_cleanup.py --repo <owner>/<repo>            全量（每天一次）
  image_cleanup.py --repo <owner>/<repo> --pr <N>   只处理 pr-N（PR 关闭时）
环境变量 GH_TOKEN：Actions 的 GITHUB_TOKEN，要有 packages: write（只列时 read 即可）和 pull-requests: read。
"""
import argparse
import base64
import datetime as dt
import json
import os
import re
import sys
import urllib.error
import urllib.request
from collections import Counter
from concurrent.futures import ThreadPoolExecutor

KEEP_SHA = 20
UNTAGGED_DAYS = 7
DEPLOYED_TAG = "test-server"
PR_RE = re.compile(r"pr-([1-9][0-9]*)")
SHA_RE = re.compile(r"sha-[0-9a-f]{7}")
MANIFEST_TYPES = ", ".join(
    [
        "application/vnd.oci.image.index.v1+json",
        "application/vnd.docker.distribution.manifest.list.v2+json",
        "application/vnd.oci.image.manifest.v1+json",
        "application/vnd.docker.distribution.manifest.v2+json",
    ]
)


def parse_time(s):
    return dt.datetime.fromisoformat(s.replace("Z", "+00:00"))


def plan(versions, open_prs, now, children, only_pr=None):
    """决定删哪些。versions 是 [{id, digest, tags, created_at, updated_at}]，
    children(digests) 返回这些清单引用的全部 digest。返回 (要删的 [(version, 原因)], 提醒)。"""
    if only_pr is not None:
        want = f"pr-{only_pr}"
        closed = lambda t: t == want or (PR_RE.fullmatch(t) and int(t[3:]) not in open_prs)
        doomed = [
            (v, f"PR #{only_pr} 已关闭")
            for v in versions
            if want in v["tags"] and only_pr not in open_prs and all(closed(t) for t in v["tags"])
        ]
        return doomed, []

    by_age = sorted(
        (v for v in versions if any(SHA_RE.fullmatch(t) for t in v["tags"])),
        key=lambda v: parse_time(v["created_at"]),
        reverse=True,
    )
    recent = {v["digest"] for v in by_age[:KEEP_SHA]}
    has_deployed = any(DEPLOYED_TAG in v["tags"] for v in versions)
    notes = []
    if not has_deployed:
        notes.append(
            f"没有 {DEPLOYED_TAG} 标签，不知道测试机在用哪个版本：这次不删 sha-* 和无标签版本"
        )

    def expired(v, tag):
        m = PR_RE.fullmatch(tag)
        if m:
            return int(m.group(1)) not in open_prs
        return bool(SHA_RE.fullmatch(tag)) and has_deployed and v["digest"] not in recent

    doomed, kept, old_untagged = [], [], []
    cutoff = now - dt.timedelta(days=UNTAGGED_DAYS)
    for v in versions:
        if v["tags"]:
            if all(expired(v, t) for t in v["tags"]):
                doomed.append((v, "标签已过期：" + " ".join(v["tags"])))
            else:
                kept.append(v)
        # 标签被挪走时 updated_at 会变，取较晚的那个，从失去标签算起。
        elif max(parse_time(v["created_at"]), parse_time(v["updated_at"])) < cutoff:
            old_untagged.append(v)
        else:
            kept.append(v)
    if has_deployed and old_untagged:
        used = children([v["digest"] for v in kept])
        doomed += [
            (v, f"无标签超过 {UNTAGGED_DAYS} 天") for v in old_untagged if v["digest"] not in used
        ]
    return doomed, notes


class NotFound(Exception):
    pass


def request(url, headers, method="GET"):
    req = urllib.request.Request(url, headers=headers, method=method)
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return r.read(), r.headers
        except urllib.error.HTTPError as e:
            if e.code == 404:
                raise NotFound(url) from e
            if e.code < 500 or attempt == 2:
                # 只带状态码和地址，不带请求头。
                raise RuntimeError(f"{method} {url} 返回 {e.code}") from e
        except (urllib.error.URLError, TimeoutError):
            if attempt == 2:
                raise


class GitHub:
    def __init__(self, repo, token):
        self.api = os.environ.get("GITHUB_API_URL", "https://api.github.com")
        self.repo = repo
        self.owner, self.name = repo.split("/")
        self.token = token
        kind = self.get(f"/users/{self.owner}")["type"]
        scope = "orgs" if kind == "Organization" else "users"
        self.package = f"/{scope}/{self.owner}/packages/container/{self.name.lower()}"
        self._registry = None

    def headers(self):
        return {
            "Authorization": f"Bearer {self.token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
        }

    def get(self, path):
        return json.loads(request(self.api + path, self.headers())[0])

    def pages(self, path):
        out = []
        for page in range(1, 1000):
            part = self.get(f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}")
            out += part
            if len(part) < 100:
                return out
        raise RuntimeError(f"{path} 页数过多")

    @staticmethod
    def version(raw):
        return {
            "id": raw["id"],
            "digest": raw["name"],
            "tags": raw["metadata"]["container"]["tags"],
            "created_at": raw["created_at"],
            "updated_at": raw["updated_at"],
        }

    def versions(self):
        return [self.version(v) for v in self.pages(f"{self.package}/versions")]

    def open_prs(self):
        return {p["number"] for p in self.pages(f"/repos/{self.repo}/pulls?state=open")}

    def children(self, digests):
        """读清单，返回它们引用的 digest。读不到就抛错，由调用方放弃这次清理。"""
        if self._registry is None:
            basic = base64.b64encode(f"x:{self.token}".encode()).decode()
            url = f"https://ghcr.io/token?service=ghcr.io&scope=repository:{self.repo.lower()}:pull"
            self._registry = json.loads(request(url, {"Authorization": f"Basic {basic}"})[0])["token"]
        headers = {"Authorization": f"Bearer {self._registry}", "Accept": MANIFEST_TYPES}
        base = f"https://ghcr.io/v2/{self.repo.lower()}/manifests/"

        def one(digest):
            doc = json.loads(request(base + digest, headers)[0])
            return [m["digest"] for m in doc.get("manifests", [])]

        with ThreadPoolExecutor(8) as pool:
            return {c for found in pool.map(one, digests) for c in found}

    def delete(self, v):
        """删之前再看一眼标签，列表之后又被打上标签的不删。返回是否删了。"""
        path = f"{self.package}/versions/{v['id']}"
        try:
            if self.version(self.get(path))["tags"] != v["tags"]:
                return False
            request(self.api + path, self.headers(), "DELETE")
        except NotFound:
            return False
        return True


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--repo", required=True)
    p.add_argument("--pr", type=int)
    p.add_argument("--delete", action="store_true")
    a = p.parse_args()
    gh = GitHub(a.repo, os.environ["GH_TOKEN"])
    try:
        versions = gh.versions()
    except NotFound:
        print("镜像包还不存在，没有要清理的")
        return
    doomed, notes = plan(
        versions, gh.open_prs(), dt.datetime.now(dt.timezone.utc), gh.children, a.pr
    )

    for n in notes:
        print(f"::warning::{n}")
    print(f"共 {len(versions)} 个版本，{'要删' if a.delete else '只列不删：会删'} {len(doomed)} 个")
    print(dict(Counter(re.sub(r"：.*", "", why) for _, why in doomed)))
    for v, why in doomed:
        print(f"  {v['digest'][:19]}  {v['updated_at']}  {why}")
    print("留下的标签：" + " ".join(sorted(
        t for v in versions if v not in [d for d, _ in doomed] for t in v["tags"]
    )))
    if not a.delete:
        return
    failed = 0
    for v, _ in doomed:
        try:
            if not gh.delete(v):
                print(f"跳过 {v['digest'][:19]}：已不存在，或标签刚变过")
        except RuntimeError as e:
            failed += 1
            print(f"::warning::{e}")
    if failed:
        sys.exit(f"::error::{failed} 个版本没删掉。403 多半是这个仓库对镜像包没有 admin 权限")


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8")
    main()
