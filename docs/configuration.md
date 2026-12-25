# 配置说明

日常设置都在网页 **⚙ → 系统设置** 里改，保存在 `data/mt.db`，大多数立即生效。这份文档讲网页之外的三样：环境变量、启动参数、只能用文件改的高级选项。

多数选项优先使用启动参数，其次是环境变量、网页设置和内置默认值。主库路径的顺序是 `-db` → `-c` 文件的 `db_path` → `MT_DB` → `data/mt.db`。显式指定 `-c` 时，省略 `db_path` 也会补成 `data/mt.db`，因此会忽略 `MT_DB`。使用非默认库时建议明确传 `-db`。

## 1. 环境变量

| 变量 | 作用 | 默认 |
|---|---|---|
| `MT_DB` | 主数据库路径；另外两个库自动放在同一目录 | `data/mt.db`，镜像里是 `/app/data/mt.db` |
| `MT_LISTEN` | 监听地址 | `127.0.0.1:8080`，镜像里是 `0.0.0.0:8080` |
| `MT_ALLOWED_HOSTS` | 允许用来访问的域名，逗号分隔。IP 地址自动允许 | 空 |
| `MT_TRUST_PROXY` | 放在反向代理后面时设为 `true`，登录限速才能按真实访客 IP 计算。直接暴露端口时不要开 | `false` |
| `MT_TRUSTED_PROXIES` | 可信代理的网段，逗号分隔 | `127.0.0.1/32,::1/128` |
| `MT_CLIENT_IP_HEADER` | 反向代理用哪个头传访客 IP：Caddy、Nginx **必须**填 `X-Real-IP`，Cloudflare Tunnel 填 `Cf-Connecting-IP` | `auto`，两个依次尝试 |
| `MT_DUCKDB_MEMORY_LIMIT` | DuckDB 每个库的内存上限，如 `2GB`。只对 DuckDB 版有效（`:latest-duckdb` 这类镜像，或自己用 `CGO_ENABLED=1` 构建的程序） | 按容器或本机内存自动算 |
| `MT_DUCKDB_THREADS` | DuckDB 线程数。同上 | 按 CPU 限制自动算 |
| `MT_RESEARCH_AI_BASE_URL`、`MT_RESEARCH_AI_MODEL`、`MT_RESEARCH_AI_API_KEY` | AI 模型的接口地址、模型名和密钥。只在网页里没填接口地址和模型名时使用，建议直接在网页里填 | 空 |
| `MT_AI_CITE_VOID_RATIO` | AI 解读核对时，按删除句子的比例判断是否作废。仅接受大于 0 且小于 1 的小数，其他值用默认值 | `1/3` |
| `MT_MCP_TOKEN` | 只给 `mt mcp -remote` 用：远程令牌，也可以用 `-token-file` | 空 |
| `MT_TICK_DB` | 指定旧版 SQLite 盘口库来源，迁移成功后保留原件，可撤下配置。以 `.duckdb` 结尾则指定新盘口库目标 | 空 |
| `TZ` | 时区，保持 `Asia/Shanghai` | 镜像里已设好 |

镜像里设了 `MT_LISTEN`，所以用 Docker 时在网页里改“访问地址与端口”不起作用，要改 `docker run -p` 或 compose 的 `ports`。

`deploy/` 目录下的服务器脚本另有自己的变量，见 [deploy/README-deploy.md](../deploy/README-deploy.md)。

## 2. 启动参数

`mt serve` 的参数。用 Docker 时写在镜像名后面，例如 `… ghcr.io/maitu-labs/maitu:latest serve -news=off`。

| 参数 | 作用 | 默认 |
|---|---|---|
| `-db` | 同 `MT_DB` | |
| `-listen` | 同 `MT_LISTEN` | |
| `-allowed-hosts` | 同 `MT_ALLOWED_HOSTS`，两处的值合并 | |
| `-trust-proxy`、`-trusted-proxies`、`-client-ip-header` | 同对应的环境变量 | |
| `-schedule` | 是否每天自动同步、推送，以及首次启动自动取数 | `true` |
| `-news` | 资讯采集：`auto` 跟随 `-schedule`，`on` 只覆盖调度开关，`news.enabled=false` 时仍不采集，`off` 关闭采集 | `auto` |
| `-setup-loopback` | 在本机直接访问时，首次设置登录口令免初始化令牌 | `true` |
| `-log` | 日志写到文件，按 20 MB 切分，保留 5 份 | 空，输出到终端 |
| `-c` | 用 YAML 文件的配置运行，见第 3 节 | 空 |
| `-tick-db` | 同 `MT_TICK_DB` | |

其他子命令运行 `mt` 查看列表，`mt <子命令> -h` 查看参数。常用的：

| 命令 | 作用 |
|---|---|
| `mt doctor` | 检查数据文件、代理和各数据源是否正常，不改任何数据 |
| `mt healthcheck` | 检查正在运行的服务是否正常 |
| `mt sync` | 同步一次数据。服务运行时请在网页里操作，不要同时用命令行 |
| `mt import-bars` | 导入自己准备的日线，见 [import.md](import.md) |
| `mt mcp` | 给外部 AI 工具用的只读接口，见 [mcp-remote.md](mcp-remote.md) |
| `mt config show` | 打印当前配置。不显示 AI 密钥和登录口令的哈希，但代理地址里的账号口令、本机插件的设置会原样打印，发给别人前先检查 |
| `mt version` | 版本号 |

## 3. 高级选项

少数选项网页上没有，例如行情刷新频率、数据源的顺序、单独运行的本机插件。它们可以写在 YAML 文件里，全部字段和说明见 [config.example.yaml](../config.example.yaml)。改的步骤：

1. 停掉服务，备份[整个数据目录](deploy.md#3-数据备份)，包括插件。
2. 复制 `config.example.yaml` 为 `config.yaml`，改成你要的值。请保留完整的文件再改：删掉的段落多半等于“留空、不启用”，不是用默认值。先用 `mt config show` 看一下现在的配置，网页上改过的也要写进文件。
3. 运行 `mt config import -db /path/to/mt.db -file config.yaml`（替换为正在使用的主库路径，导入目标由 `-db` 或 `MT_DB` 决定） 存进数据库，再启动服务。它会覆盖网页上保存的设置；文件里没写口令和密钥时，原来的登录口令和 AI 密钥保留。

也可以每次用 `mt serve -c config.yaml` 启动，即使库里已有设置也会按文件运行。没有指定 `-c`、使用默认路径或 `MT_DB` 指向的库且库中尚无设置时，启动会自动导入工作目录的 `config.yaml` 一次，之后使用库里的设置。

文件里写了 `admin_password_hash` 又用 `-c` 启动时，重设登录口令还要把文件里这一项清空，否则仍用文件里的那个。

`config.yaml` 里可能有登录口令的哈希和密钥，不要提交到 Git，也不要发给别人。

## 4. 不同功能的开关

- **每日同步时间**：默认交易日 17:30 开始，当天数据不齐时每 30 分钟重试，22:00 截止。用到市场温度的策略要等当天全市场数据算齐才出提案，我们的测试机上大约要再等 20 分钟，网络和机器不同会有差别。
- **功能模块**：模拟盘、组合、笔记、加密货币和 Polymarket 默认关闭，在“系统设置 → 功能模块”里打开。关掉后页面隐藏，已有数据保留。加密和 Polymarket 模块关着时，后台也不采集；两种情况例外：Polymarket 在采集，或有启用中的加密告警时，加密行情照常采集。想让它不跟随模块开关，在“系统设置 → 数据与同步”里改，或用配置项 `crypto.collect`、`polymarket.collect`（`auto` 跟随，`on` 一直采，`off` 不采）。
- **代理**：“海外出站代理”只用于境外的推送、资讯、加密行情、AI 和插件下载。A 股数据源始终直连。
