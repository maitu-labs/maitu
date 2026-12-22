# repo-cleanup：清理已合并的分支和用完的工作区

每次大版本收尾时跑一次。默认**只列不删**。

需要：`git`、`gh`（用环境变量 `GH_TOKEN` 或当前登录的账号，删远端分支要有写权限）、`orca`（查工作区里有没有活动会话，并用它收工作区）。

```bash
# 1. 只列不删：把“删还是留、为什么”写进清单，并按原因汇总
go run ./tools/repo-cleanup -repo <主克隆目录> -out <仓库外>/plan.json \
  -keep-worktrees 目录名1,目录名2 -keep-branches 'screenshots/*,release/*'

# 2. 人看过清单后再真删。排除参数要和第 1 步一样
go run ./tools/repo-cleanup -repo <主克隆目录> -out <仓库外>/result.json \
  -keep-worktrees 目录名1,目录名2 -keep-branches 'screenshots/*,release/*' \
  -apply <仓库外>/plan.json -confirm-delete
```

`-keep-branches` 给了就替换默认值 `screenshots/*`，需要时自己带上。

## 规则

不满足的一律保留，并在清单里写原因。

- **远端分支**：同名 PR 已合并，并且分支顶端等于 PR 的头提交。PR 在途、关闭未合、找不到 PR、顶端不一致、是某个在途 PR 的目标分支的，都不删。
- **本地分支**：不属于在途 PR，并且顶端已包含在远端默认分支里，或包含在某个已合并 PR 的头提交里。签出在保留的工作区里的不删。
- **工作区**：没有未提交内容；没有意料之外的被忽略文件（`web/node_modules`、前端构建产物除外）；签出的分支满足上一条；Orca 里没有活着的终端和没结束的会话；最近 4 小时（`-idle`）没有活动。

判定时会在系统临时目录建一个裸仓库，现取全部分支和 PR 头提交，不改主克隆的引用。

真删时会重新算一遍，只处理“清单里批准过、名字和提交号都没变、现在仍满足规则”的条目。收工作区走 `orca worktree rm`，不加 `--force`；删远端分支带提交号校验，远端变过就会被拒绝。

## 找回

- 远端分支：`git fetch origin pull/<PR 号>/head:<分支名>`，再推回去；或在 PR 页面点 Restore branch。
- 本地分支：清单里有提交号，`git branch <分支名> <提交号>`（对象被回收前有效）。删之前先用 `git bundle create <文件> --all` 存一份更稳妥。
