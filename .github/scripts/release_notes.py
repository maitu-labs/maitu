#!/usr/bin/env python3
"""生成正式版的发版说明：CHANGELOG 对应版本那一段 + 安装命令（取自 README 快速开始，镜像换成这个版本）。

用法：release_notes.py --tag v1.2.3 --image ghcr.io/<owner>/<repo> --commit <提交号> --build-date <时间>
      [--changelog CHANGELOG.md] [--readme README.md]

- 正式版必须有自己的“## [1.2.3]”一段，且标题里不能还写着“待发布”；
- 预发布（v1.2.3-rc.1）没有自己的一段时，用 1.2.3 那段。
"""
import argparse
import re
import sys

import quickstart


def section(changelog, version):
    """返回 (标题行, 正文)；没有这个版本时返回 None。"""
    m = re.search(
        rf"^(## \[{re.escape(version)}\][^\n]*)\n(.*?)(?=^## |\Z)", changelog, re.M | re.S
    )
    if not m:
        return None
    # 文件末尾的“[1.0.0]: https://…”是标题的链接定义，不属于正文。
    body = re.sub(r"^\[[^\]\n]+\]: \S+[ \t]*\n?", "", m.group(2), flags=re.M).strip()
    return m.group(1).strip(), body


def changelog_body(changelog, tag):
    version = tag.removeprefix("v")
    base, _, pre = version.partition("-")
    found = section(changelog, version) or (section(changelog, base) if pre else None)
    if not found:
        raise ValueError(f"CHANGELOG 里没有 [{version}] 这一段，先补上再发版")
    title, body = found
    if not body:
        raise ValueError(f"CHANGELOG 里 [{version}] 这一段是空的")
    if not pre and "待发布" in title:
        raise ValueError(f"CHANGELOG 里 [{version}] 的标题还写着“待发布”，先改成发布日期")
    return body


def render(changelog, readme, tag, image, commit, build_date):
    parts = []
    if "-" in tag:
        parts.append("> 这是预发布版本，供试用和验证，`:latest` 和 `:latest-duckdb` 不会指向它。\n")
    parts.append(changelog_body(changelog, tag) + "\n")
    run = quickstart.with_image(quickstart.extract(readme), f"{image}:{tag}")
    parts.append(
        "## 安装\n\n"
        "Docker（linux/amd64、linux/arm64）。只允许本机访问，最后一行打印初始化令牌，"
        "打开 <http://127.0.0.1:8080> 填上令牌、设置口令：\n\n"
        f"```bash\n{run.rstrip()}\n```\n\n"
        f"全市场数据多、常跑回测和多因子的，可以用 DuckDB 版，镜像换成 `{image}:{tag}-duckdb`。"
        "两种的数据文件不能直接互换：普通版换到 DuckDB 版会自动转换，但可能要几个小时；"
        "DuckDB 版不能换回普通版。\n\n"
        "已经在用旧版本的，先看 README 的“升级与备份”。\n\n"
        "单文件程序：下方附件有 Linux（amd64、arm64）、Windows（amd64）、macOS（arm64），"
        "都是普通版，用 `SHA256SUMS.txt` 核对。压缩包和两种镜像（`/usr/share/doc/maitu/`）里都附有 "
        "LICENSE 和 THIRD_PARTY_NOTICES。\n"
    )
    parts.append(f"提交 `{commit}`，构建于 {build_date}。\n")
    return "\n".join(parts)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--tag", required=True)
    p.add_argument("--image", required=True)
    p.add_argument("--commit", required=True)
    p.add_argument("--build-date", required=True)
    p.add_argument("--changelog", default="CHANGELOG.md")
    p.add_argument("--readme", default="README.md")
    a = p.parse_args()
    try:
        with open(a.changelog, encoding="utf-8") as f:
            changelog = f.read()
        with open(a.readme, encoding="utf-8") as f:
            readme = f.read()
        out = render(changelog, readme, a.tag, a.image, a.commit, a.build_date)
    except (OSError, ValueError) as e:
        sys.exit(f"::error::{e}")
    sys.stdout.write(out)


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8", newline="\n")
    main()
