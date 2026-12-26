"""发布前严格核对四个平台、文件集合和校验和，不信任下载的清单路径。"""
from hashlib import file_digest
from pathlib import Path
import sys


def verify(folder, version):
    names = {f"mt_{version}_{target}" for target in (
        "linux_amd64.tar.gz", "linux_arm64.tar.gz", "darwin_arm64.tar.gz", "windows_amd64.zip")}
    if {p.name for p in folder.iterdir()} != names | {"SHA256SUMS.txt"}:
        raise ValueError("附件必须恰好是本次构建的四个压缩包和校验清单")
    expected = []
    for name in sorted(names):
        with (folder / name).open("rb") as f:
            expected.append(file_digest(f, "sha256").hexdigest() + "  " + name)
    if sorted((folder / "SHA256SUMS.txt").read_text().splitlines()) != sorted(expected):
        raise ValueError("附件与校验清单不一致")


if __name__ == "__main__":
    verify(Path("dist/release"), sys.argv[1])
