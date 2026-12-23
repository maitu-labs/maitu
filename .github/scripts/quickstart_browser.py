#!/usr/bin/env python3
"""用真实浏览器走一遍新用户的第一步：打开首页 → 设口令 → 进到首页；再换一个没登录过的浏览器登录。

用法：quickstart_browser.py <地址> <setup-token 文件>
实例必须是刚装好、还没设过口令的空库。由 quickstart-smoke.sh 调用。

不装任何依赖：GitHub 的 ubuntu amd64 runner 自带 Chrome 和 chromedriver，这里直接走 WebDriver 的 HTTP 接口。
日志是公开的：不打印令牌和口令，出错时只打印页面上看得见的文字（不含输入框里的内容）。
"""
import json
import os
import secrets
import shutil
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

HOLD = 5  # 秒：页面打开后表单必须一直在。2026-12-23 的故障是 0.4–2.9 秒后自己变成登录页
ELEMENT = "element-6066-11e4-a52e-4f735466cecf"
ENTER_FORM = "form button.btn-primary"
SETUP = "input[name=confirmPassword]"
PASSWORD = "input[name=password]"
TOKEN = "input[name=setupToken]"
HOME = "header.topbar"
# 与 web/src/shellSnapshot.ts 一致：这个浏览器上次是登录状态，打开时先按已登录渲染。
SNAPSHOT = "localStorage.setItem('mt-shell-snapshot-v1', JSON.stringify({v: 1, at: Date.now(), authenticated: true}))"
# 这次打开页面以来，哪些接口回了 401。
UNAUTHORIZED = """return performance.getEntriesByType('resource')
  .filter((e) => e.responseStatus === 401).map((e) => new URL(e.name).pathname)"""


class CheckFailed(Exception):
    pass


class Browser:
    """一个全新的浏览器（chromedriver 每次会话都用新的临时资料目录）。"""

    def __init__(self, driver):
        self.driver = driver
        self.base = driver
        caps = {"browserName": "chrome", "goog:chromeOptions": {"args": ["--headless=new", "--no-sandbox", "--window-size=1280,900"]}}
        self.base = driver + "/session/" + self.call("POST", "/session", {"capabilities": {"alwaysMatch": caps}})["sessionId"]

    def call(self, method, path, body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data, {"Content-Type": "application/json"}, method=method)
        try:
            with urllib.request.urlopen(req, timeout=60) as res:
                return json.load(res)["value"]
        except urllib.error.HTTPError as err:
            detail = json.loads(err.read() or b"{}").get("value") or {}
            # 只取错误类型：message 里可能带页面内容。
            raise CheckFailed(f"浏览器命令 {path.rsplit('/', 1)[-1] or 'session'} 失败：{detail.get('error', err.code)}") from None

    def open(self, url):
        self.call("POST", "/url", {"url": url})

    def script(self, code):
        return self.call("POST", "/execute/sync", {"script": code, "args": []})

    def find(self, css):
        found = self.call("POST", "/elements", {"using": "css selector", "value": css})
        return found[0][ELEMENT] if found else None

    def wait(self, css, what, seconds=30):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if self.find(css):
                return
            time.sleep(0.1)
        raise CheckFailed(f"{seconds} 秒内没有看到{what}。页面上写着：{self.text()}")

    def hold(self, css, what, seconds=HOLD):
        start = time.monotonic()
        while (passed := time.monotonic() - start) < seconds:
            if not self.find(css):
                raise CheckFailed(f"{what}只出现了 {passed:.1f} 秒就没了。页面上写着：{self.text()}；回 401 的接口：{self.script(UNAUTHORIZED)}")
            time.sleep(0.1)

    def type(self, css, value):
        self.call("POST", f"/element/{self.find(css)}/value", {"text": value})

    def click(self, css):
        self.call("POST", f"/element/{self.find(css)}/click", {})

    def text(self):
        return " ".join(str(self.script("return document.body.innerText")).split())[:200]

    def no_unauthorized(self, where):
        paths = self.script(UNAUTHORIZED)
        if paths:
            raise CheckFailed(f"{where}不该请求要登录的接口，却有：{sorted(set(paths))}")

    def close(self):
        try:
            self.call("DELETE", "")
        except (CheckFailed, OSError):
            pass


def check(driver, url, token):
    password = secrets.token_urlsafe(12)
    first = Browser(driver)
    try:
        first.open(url)
        first.wait(SETUP, "设口令的表单")
        first.hold(SETUP, "设口令的表单")
        first.no_unauthorized("设口令页")
        print(f"空库打开首页，设口令的表单 {HOLD} 秒后还在 ✓", flush=True)

        # 重设口令后，以前登录过的浏览器会先按已登录渲染，再回到设口令页。
        first.script(SNAPSHOT)
        first.open(url)
        first.wait(SETUP, "设口令的表单（以前登录过的浏览器）")
        first.hold(SETUP, "设口令的表单（以前登录过的浏览器）")
        print("以前登录过的浏览器也停在设口令页 ✓", flush=True)

        if first.find(TOKEN):
            first.type(TOKEN, token)
        first.type(PASSWORD, password)
        first.type(SETUP, password)
        first.click(ENTER_FORM)
        first.wait(HOME, "首页（设完口令之后）")
        first.hold(HOME, "首页", 2)
        print("设好口令，进到首页 ✓", flush=True)
    finally:
        first.close()

    second = Browser(driver)
    try:
        second.open(url)
        second.wait(PASSWORD, "登录页")
        second.hold(PASSWORD, "登录页", 2)
        if second.find(SETUP):
            raise CheckFailed("已经设过口令，没登录过的浏览器却看到设口令页")
        second.no_unauthorized("登录页")
        second.type(PASSWORD, password)
        second.click(ENTER_FORM)
        second.wait(HOME, "首页（登录之后）")
        second.hold(HOME, "首页", 2)
        print("没登录过的浏览器看到登录页，并能登录 ✓", flush=True)
    finally:
        second.close()


def main():
    url, token_file = sys.argv[1], sys.argv[2]
    folder = os.environ.get("CHROMEWEBDRIVER")
    binary = os.path.join(folder, "chromedriver") if folder else shutil.which("chromedriver")
    if not binary or not os.path.exists(binary):
        print("::error::这台机器上没有 chromedriver，浏览器检查跑不了")
        return 1
    with open(token_file, encoding="utf-8") as f:
        token = f.read().strip()
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    start = time.monotonic()
    proc = subprocess.Popen([binary, f"--port={port}"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        driver = f"http://127.0.0.1:{port}"
        for _ in range(100):
            try:
                urllib.request.urlopen(driver + "/status", timeout=5).close()
                break
            except OSError:
                time.sleep(0.1)
        check(driver, url, token)
    except CheckFailed as err:
        print(f"::error::{err}")
        return 1
    finally:
        proc.terminate()
        proc.wait(timeout=10)
    print(f"浏览器检查用了 {time.monotonic() - start:.0f} 秒")
    return 0


if __name__ == "__main__":
    sys.exit(main())
