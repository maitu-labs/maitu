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


# 假的 docker / sudo：只记录命令、在临时目录里动文件；第 FAIL 条命令失败，复制失败时留下半份。
FAKE = r"""
n=0
sudo() {
  n=$((n + 1)); echo "$*" >> calls
  if [[ $n == "$FAIL" ]]; then [[ "$1" != cp ]] || mkdir -p "${@: -1}"; return 1; fi
  case "$1" in chown) ;; install) if [[ "$2" == -d ]]; then mkdir "${@: -1}"; else cp "${@: -2}"; fi ;; *) "$@" ;; esac
}
docker() { n=$((n + 1)); echo "docker $*" >> calls; [[ $n != "$FAIL" ]]; }
"""
FILES = ("mt.db", "market.duckdb", "tick.duckdb")


class OpsDocs(unittest.TestCase):
    def commands(self, text, marker, *steps):
        script = next(block for block in re.findall(r"```bash\n(.*?)```", text, re.S) if marker in block)
        subprocess.run(["bash", "-n"], input=script, text=True, check=True)
        offset = 0
        for step in steps:
            offset = script.index(step, offset) + len(step)
        return script

    def replay(self, script, fail, check, prepare=None):
        """在临时目录里照文档执行，让第 fail 条命令失败（0 表示都成功），返回执行过的命令。"""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for folder, text in (("data", "current"), ("data-backup-20260101-0930", "backup")):
                (root / folder).mkdir()
                for name in FILES:
                    (root / folder / name).write_text(text)
            if prepare:
                prepare(root)
            # 从标准输入交给 bash，和粘贴到终端一样逐条执行。
            subprocess.run(["bash"], input=f"FAIL={fail}\n{FAKE}\n{script}", cwd=tmp, capture_output=True, text=True)
            calls = (root / "calls").read_text().splitlines()
            check(root, calls)
            return calls

    def each_step_fails(self, script, check, prepare=None):
        steps = len(self.replay(script, 0, lambda root, calls: None, prepare))
        self.assertGreater(steps, 2)
        for fail in range(1, steps + 1):
            with self.subTest(fail=fail):
                self.replay(script, fail, check, prepare)

    def original_kept(self, root, _calls=None):
        kept = [d for d in ("data", "data-old")
                if all((root / d / f).is_file() and (root / d / f).read_text() == "current" for f in FILES)]
        self.assertTrue(kept, "原数据不在 data 或 data-old 里")

    def test_upgrade_stops_at_first_failure(self):
        for page in ("README.md", "README.en.md"):
            script = self.commands(read(page), "data-backup-$(date", "docker pull", "docker stop", "cp -a data",
                                   "docker rm", "docker run")

            def check(root, calls):
                self.assertTrue(all((root / "data" / f).read_text() == "current" for f in FILES))
                if any(c.startswith("docker rm") for c in calls):  # 删旧容器之前，备份必须已经完整
                    backup = next(d for d in root.glob("data-backup-*") if d.name != "data-backup-20260101-0930")
                    self.assertTrue(all((backup / f).read_text() == "current" for f in FILES))
                if any(c.startswith("docker run") for c in calls):
                    self.assertTrue(any(c.startswith("docker rm") for c in calls))

            with self.subTest(page=page):
                self.replay(script, 0, check)
                self.each_step_fails(script, check)

    def test_directory_restore_keeps_original(self):
        for text, start in ((read("README.en.md"), "docker start maitu"), (DEPLOY, "docker compose start")):
            script = self.commands(text, "cp -a data-backup-20260101-0930", "mv -T data data-old", "cp -a", start)

            def restored(root, calls):
                self.assertEqual((root / "data" / "mt.db").read_text(), "backup")
                self.assertEqual((root / "data-old" / "mt.db").read_text(), "current")

            def check(root, calls):
                self.original_kept(root)
                if start in calls:  # 只有备份放好了才启动
                    self.assertEqual((root / "data" / "mt.db").read_text(), "backup")

            with self.subTest(start=start):
                self.replay(script, 0, restored)
                self.each_step_fails(script, check)

    def test_leftover_data_old_is_not_overwritten(self):
        script = self.commands(DEPLOY, "cp -a data-backup-20260101-0930")

        def prepare(root):
            (root / "data-old").mkdir()
            (root / "data-old" / "mt.db").write_text("older")

        def check(root, calls):
            self.assertEqual((root / "data" / "mt.db").read_text(), "current")
            self.assertEqual((root / "data-old" / "mt.db").read_text(), "older")
            self.assertNotIn("docker compose start", calls)

        self.replay(script, 0, check, prepare)

    def test_cold_backup_restarts_service(self):
        script = self.commands(DEPLOY, "data-backup-$(date", "docker compose stop", "cp -a data", "docker compose start")

        def check(root, calls):
            self.assertTrue(all((root / "data" / f).read_text() == "current" for f in FILES))
            self.assertEqual(calls[-1], "docker compose start")
            if len(calls) == 2:  # 没停下来就不复制
                self.assertFalse(any("cp -a" in c for c in calls))

        self.each_step_fails(script, check)

    def test_restore_from_single_files(self):
        def prepare(root):
            (root / "backup").mkdir()
            for name in ("mt", "market", "tick"):
                (root / "backup" / f"{name}-2026-01-01.db").write_text("backup")

        script = self.commands(DEPLOY, "backup/mt-2026-01-01.db", "mv -T data data-old", "data/tick.duckdb", "chown",
                               "docker compose start")

        def restored(root, calls):  # 没装过插件也要能走完
            self.assertEqual(calls[-1], "docker compose start")
            self.assertTrue(all((root / "data" / f).read_text() == "backup" for f in FILES))

        self.replay(script, 0, restored, prepare)
        self.each_step_fails(script, self.original_kept, prepare)
        self.commands(DEPLOY, "sqlite3 -readonly", "mkdir -p backup", ".backup")

    def test_restore_personal_data_only(self):
        def prepare(root):
            (root / "data" / "mt.db.before-v1").write_text("before")

        script = self.commands(DEPLOY, "mt.db.before-v1", "docker compose stop", "mv -T data data-old", "install")

        def restored(root, calls):
            self.assertEqual(calls[-2:], ["docker compose run --rm --no-deps mt rebuild-market -yes", "docker compose up -d"])
            self.assertEqual([f.name for f in (root / "data").iterdir()], ["mt.db"])
            self.assertEqual((root / "data" / "mt.db").read_text(), "before")

        calls = self.replay(script, 0, restored, prepare)
        failed = self.replay(script, len(calls) - 1, self.original_kept, prepare)
        self.assertNotIn("docker compose up -d", failed)
        self.each_step_fails(script, self.original_kept, prepare)

    def test_engine_and_downgrade_notes(self):
        self.assertIn("latest-duckdb", read("README.md").split("## 升级与备份")[1].split("\n## ")[0])
        self.assertIn("latest-duckdb", read("README.en.md").split("## Back up")[1].split("\n## ")[0])
        self.assertIn("**退回旧版本**", DEPLOY)
        self.assertNotIn("duckdb-old", DEPLOY)
        self.assertIn("转换前的整目录备份", DEPLOY)
        self.assertRegex(read("README.md"), r"(?m)^\| 恢复备份 \| .*docs/deploy.md#3-数据备份")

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
