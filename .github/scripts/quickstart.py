#!/usr/bin/env python3
"""取出 README“快速开始”的第一段 bash 命令。冒烟测试和发版说明共用，命令只在 README 里写一份。

用法：
  quickstart.py README.md                    原样输出这段命令
  quickstart.py README.md --print-image      只输出其中的镜像地址
  quickstart.py README.md --image <ref>      把镜像地址换成 <ref> 再输出（发版说明用）

找不到章节或代码块、没有只监听 127.0.0.1、没有给出初始化令牌时报错退出，避免文档改坏了没人发现。
"""
import argparse
import re
import sys

IMAGE_RE = re.compile(r"ghcr\.io/[a-z0-9._/-]+(?::[A-Za-z0-9._-]+|@sha256:[0-9a-f]{64})")
PORT_RE = re.compile(r"(?:-p|--publish)[ =](\S+)")


def extract(readme):
    section = re.search(r"^## 快速开始\s*$(.*?)(?=^## |\Z)", readme, re.M | re.S)
    if not section:
        raise ValueError("README 里没有“## 快速开始”一节")
    block = re.search(r"^```bash\n(.*?)^```\s*$", section.group(1), re.M | re.S)
    if not block:
        raise ValueError("“快速开始”里没有 bash 代码块")
    code = block.group(1)
    if "docker run" not in code:
        raise ValueError("“快速开始”的第一段命令里没有 docker run")
    # 只看 docker run 之后的部分，前面有 mkdir -p。
    ports = PORT_RE.findall(code[code.index("docker run") :])
    if not ports or any(not p.startswith("127.0.0.1:") for p in ports):
        raise ValueError("快速开始的端口必须只监听 127.0.0.1")
    if "setup-token" not in code:
        raise ValueError("快速开始没有给出初始化令牌（setup-token）")
    image(code)
    return code


def image(code):
    refs = set(IMAGE_RE.findall(code))
    if len(refs) != 1:
        raise ValueError(f"快速开始里应该只有一个镜像地址，实际是 {sorted(refs)}")
    return refs.pop()


def with_image(code, ref):
    return code.replace(image(code), ref)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("readme")
    p.add_argument("--print-image", action="store_true")
    p.add_argument("--image")
    a = p.parse_args()
    try:
        with open(a.readme, encoding="utf-8") as f:
            code = extract(f.read())
    except ValueError as e:
        sys.exit(f"::error file={a.readme}::{e}")
    if a.print_image:
        print(image(code))
    else:
        sys.stdout.write(with_image(code, a.image) if a.image else code)


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8", newline="\n")
    main()
