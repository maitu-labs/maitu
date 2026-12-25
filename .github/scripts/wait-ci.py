"""只等待当前 main 提交的 CI。重跑沿用相同 SHA，支持在 main 手工补跑。"""
import json
import os
import subprocess
import time


def conclusion(runs, repo, sha):
    for run in runs:
        if (run["head_sha"] == sha and run["head_branch"] == "main"
                and run["event"] in ("push", "workflow_dispatch")
                and (run["head_repository"] or {}).get("full_name") == repo):
            return run["conclusion"] if run["status"] == "completed" else "pending"
    return "missing"


if __name__ == "__main__":
    repo, sha = os.environ["GITHUB_REPOSITORY"], os.environ["GITHUB_SHA"]
    endpoint = f"repos/{repo}/actions/workflows/ci.yml/runs?head_sha={sha}&branch=main"
    while True:  # job 自身有截止时间
        data = json.loads(subprocess.check_output(["gh", "api", endpoint]))
        state = conclusion(data["workflow_runs"], repo, sha)
        if state == "success":
            break
        if state != "pending":
            raise SystemExit(f"CI {sha} 为 {state}。请重新运行该提交的 CI，成功后重跑失败任务。")
        print(f"等待 CI {sha}", flush=True)
        time.sleep(15)
