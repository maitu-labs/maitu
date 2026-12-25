"""保留失败日志和包耗时，确认指定的五个顶级 Python 示例测试确实通过。"""
import json
import sys

REQUIRED = {"TestPythonStrategyExample", "TestPythonExample", "TestPythonBaostockExampleV1",
            "TestExternalBrokerPlugin", "TestStockBatchRPCAndLegacyFallback"}


def report(events):
    passed = set()
    slow, logs = {}, {}
    for line in events:
        event = json.loads(line)
        pkg, test = event.get("Package", ""), event.get("Test", "")
        action = event["Action"]
        if action == "build-output":
            print(event.get("Output", ""), end="")
        if action == "output":
            logs.setdefault(pkg, []).append(event["Output"])
        if action in ("pass", "fail", "skip") and not test:
            output = logs.pop(pkg, [])
            if action == "fail":
                print("".join(output))
            print(action, pkg, event.get("Elapsed", 0))
        if action == "pass" and pkg == "market-thermometer/internal/plugin/ext":
            passed.add(test)
        if action in ("pass", "fail") and "/" not in test and test:
            slow[pkg + "." + test] = event.get("Elapsed", 0)
    for name, elapsed in sorted(slow.items(), key=lambda p: -p[1])[:30]:
        print(f"{elapsed:7.2f}s {name}")
    if missing := REQUIRED - passed:
        raise SystemExit("未通过的 Python 插件测试 " + ", ".join(sorted(missing)))


if __name__ == "__main__":
    report(sys.stdin)
