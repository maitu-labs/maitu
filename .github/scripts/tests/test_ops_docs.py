"""离线检查升级、回退和旁路恢复的执行顺序。"""
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]


def read(path):
    return (ROOT / path).read_text(encoding="utf-8")


DEPLOY = read("docs/deploy.md")
CONFIG = read("docs/configuration.md")


class OpsDocs(unittest.TestCase):
    def commands(self, text, marker, *steps):
        script = next(block for block in re.findall(r"```bash\n(.*?)```", text, re.S) if marker in block)
        subprocess.run(["bash", "-n"], input=script, text=True, check=True)
        offset = 0
        for step in steps:
            offset = script.index(step, offset) + len(step)
        return script

    def test_upgrade_same_engine(self):
        for page in ("README.md", "README.en.md"):
            self.commands(read(page), "docker pull", "set -eu", "docker inspect", "latest-duckdb",
                          "docker pull", "docker stop", "cp -a data", "docker rename", "docker run")

    def test_rollback_old_container_first(self):
        for page in ("README.md", "README.en.md"):
            script = self.commands(read(page), "docker rename maitu-before", "set -eu", "cp -a", "docker stop",
                                   "docker rename maitu-before maitu", "mv -T data", "docker start maitu")
            self.assertEqual(script.count("docker start maitu"), 1)

    def test_backup_and_restore(self):
        self.commands(DEPLOY, "sqlite3 -readonly", "set -e", "umask 077", "mktemp -d", "sqlite3 -readonly",
                      ".backup", "quick_check", "plugins", "SHA256SUMS", "mv -T")
        self.commands(DEPLOY, "sha256sum -c", "cp -a", "sha256sum -c", "quick_check", "chown",
                      "docker compose stop", "mv -T data", "docker compose up")

    def test_compose_restore_only_from_complete_backup(self):
        self.assertNotIn("duckdb-old", DEPLOY)
        self.assertIn("转换前的整套冷备", DEPLOY)
        self.assertRegex(read("README.md"), r"(?m)^\| 恢复备份 \| .*docs/deploy.md#3-数据备份")
        self.assertIn("docs/deploy.md#3-数据备份", read("README.en.md").split("## Back up")[0])

    def test_compose_preserves_stopped_state_and_recovers_from_failed_start(self):
        backup = self.commands(DEPLOY, "sqlite3 -readonly")
        restore = self.commands(DEPLOY, "sha256sum -c")
        # 运行原文，用假 Docker 记录命令；只在临时目录里移动夹具，不提权。
        fake = r"""
        sudo() { if [[ "$1" != chown ]]; then "$@"; fi; }
        docker() {
          echo "$*" >> calls
          case "$*" in
            "compose ps -a -q mt") echo container ;;
            "inspect -f {{.State.Status}} container") echo "$state" ;;
            "inspect -f {{.Image}} container") printf 'sha256:%064d\n' 1 ;;
            "compose config"*) echo services ;;
            "compose up "*) return 1 ;;
            "compose stop mt"|"compose start mt"|"image tag "*) ;;
            *) return 2 ;;
          esac
        }
        """
        for state in ("exited", "running"):
            with self.subTest(state=state), tempfile.TemporaryDirectory() as tmp:
                data = Path(tmp) / "data"
                data.mkdir()
                for name in ("mt.db", "market.duckdb", "tick.duckdb"):
                    (data / name).write_text("before")
                def run(script):
                    return subprocess.run(["bash", "-c", fake + f"state={state}\n" + script],
                                          cwd=tmp, capture_output=True, text=True)
                result = run(backup)
                self.assertEqual(result.returncode, 0, result.stderr)
                calls = (Path(tmp) / "calls").read_text().splitlines()
                self.assertEqual(calls.count("compose start mt"), int(state == "running"))
                self.assertEqual(calls.count("compose stop mt"), int(state == "running"))
                batch = next(Path(tmp).glob("backup/cold-*"))
                (data / "mt.db").write_text("current")
                result = run(restore.replace("cold-XXXXXXXX", batch.name))
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("compose up ", (Path(tmp) / "calls").read_text())
                self.assertEqual((data / "mt.db").read_text(), "current")

    def test_proxy_install(self):
        self.assertLess(DEPLOY.index(".Gateway"), DEPLOY.index("### 2.1"))
        self.assertIn("MT_TRUSTED_PROXIES:", DEPLOY)
        self.assertIn("mt_session", DEPLOY)
        self.assertIn("sudo install -o root -g root -m 755 ./mt /opt/mt/mt", DEPLOY)
        self.assertRegex(DEPLOY, r"ExecStart=.*-client-ip-header X-Real-IP")

    def test_config_import(self):
        self.assertIn("不要单独导入", DEPLOY.split("## 5.")[1].split("## 6.")[0])
        self.assertIn("`-db` → `-c` 文件的 `db_path` → `MT_DB`", CONFIG)
        self.commands(CONFIG, "config import -db", "set -e", 'test -s "$db"', 'config show -db "$db"',
                      'config import -db "$db"')
        self.assertIn("同版本、同引擎", CONFIG)

    def test_news_and_ai(self):
        self.assertIn("MT_AI_CITE_VOID_RATIO", CONFIG)
        for doc in (DEPLOY, CONFIG):
            self.assertIn("news.enabled=false", doc)
