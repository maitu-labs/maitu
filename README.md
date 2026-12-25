# 脉图投研 Maitu

**装在你自己电脑或服务器上的 A 股投研工具：看大盘冷热、看盘、选股、回测策略、跑模拟盘，数据都存在本地。**

给自己做研究的个人投资者用。不用注册账号，不用买数据，装好后自动从公开渠道取数。美股、加密货币和 AI 助手按需打开。它不会替你在真实账户里下单。

> **目前是单用户版：一份程序给一个人用。** 只有一个登录口令，拿到它的人能看到并改动你的全部数据和设置，所以不要分享给别人。想给朋友用，请让对方自己装一份。

[English](README.en.md) ｜ [更新记录](CHANGELOG.md) ｜ [部署说明](docs/deploy.md) ｜ [问题反馈](https://github.com/maitu-labs/maitu/issues)

![首页“今日”：指数、市场温度、仓位建议和今天要看的事](docs/images/today.png)

## 快速开始

需要一台装了 Docker 的 Linux 机器（x86 或 ARM 都行），内存 2 GB（下面说的 DuckDB 版要 4 GB），磁盘空出 10 GB：全市场数据取齐后有几 GB，升级前备份、整理空间时还要再放一两份。

```bash
mkdir -p maitu/data && cd maitu && sudo chown 65532:65532 data
docker run -d --name maitu --restart unless-stopped -p 127.0.0.1:8080:8080 -v "$PWD/data:/app/data" ghcr.io/maitu-labs/maitu:latest
sleep 5; sudo cat data/setup-token
```

第三行会打印一串初始化令牌。如果提示没有这个文件，等几秒再运行一次。然后：

1. 浏览器打开 <http://127.0.0.1:8080>，填上令牌，设置登录口令（至少 10 位）。
2. 程序自动开始取数，首页会显示进度，不用点任何按钮。

| 等多久 | 能用什么 |
|---|---|
| 几分钟 | 市场温度、估值、仓位建议、看盘、搜索、云图 |
| 几十分钟到几小时，后台进行 | 全市场选股、市场广度、因子研究。几千只证券要逐只取历史日线，快慢主要看网络；可以暂停，重启后接着来 |

**8080 被别的程序占用了？** 先运行 `docker rm maitu`，再把命令里的 `-p 127.0.0.1:8080:8080` 改成 `-p 127.0.0.1:8090:8080`，之后打开 <http://127.0.0.1:8090>。

**网页打不开？** 先运行 `docker logs --tail 20 maitu`，最后几行会写明原因。想确认程序正常，运行 `docker exec maitu /usr/local/bin/mt healthcheck`。

> **设置登录口令之前，不要把端口开放到公网。** 上面的命令只允许本机访问。程序装在远程服务器上时，先在自己电脑上运行 `ssh -L 8080:127.0.0.1:8080 用户名@服务器`，再打开同一个地址。

<details>
<summary><b>两种镜像怎么选</b>（多数人用上面默认的就行）</summary>

- **普通版**（`:latest`，SQLite 引擎）：默认用这个，内存 2 GB 就够。全市场数据取齐后，选股、市场广度、因子研究和回测都能用。
- **DuckDB 版**（把 `:latest` 换成 `:latest-duckdb`）：经常跑回测、因子研究，想算得更快的用这个，内存要 4 GB。

两种的数据文件不能直接互换，最好一开始就选定。普通版换到 DuckDB 版时，第一次启动会自动转换，全市场数据通常几分钟到十几分钟，看机器快慢；磁盘要再空出一份行情库的大小。这期间网页显示“正在转换行情库，请等待”，转完自动打开；进度用 `docker logs -f maitu` 看。**不要中途停掉或换回普通版。** DuckDB 版不能直接换回普通版。要换就换到 v1.0.0 或更新的 DuckDB 版，更早的构建转换不了整理过的普通版数据库。换之前先备份，备份和换回的办法见[部署说明第 3 节](docs/deploy.md#3-数据备份)。

</details>

<details>
<summary><b>不用 Docker：直接运行单个程序文件</b></summary>

从 [Releases](https://github.com/maitu-labs/maitu/releases) 下载对应系统的压缩包（Linux、Windows、Apple 芯片的 macOS）和 `SHA256SUMS.txt`，核对后解压运行。压缩包里有三个文件：程序 `mt`（Windows 是 `mt.exe`）、`LICENSE` 和 `THIRD_PARTY_NOTICES`。以 Linux 为例，ARM 机器把 `linux_amd64` 换成 `linux_arm64`：

```bash
sha256sum -c SHA256SUMS.txt --ignore-missing
tar -xzf mt_*_linux_amd64.tar.gz
./mt serve
```

浏览器打开 <http://127.0.0.1:8080>。在本机直接访问不需要初始化令牌。数据存在当前目录的 `data/` 里。

8080 被别的程序占用时，程序会马上退出，提示“端口被占用”。换个端口再启动：`./mt serve -listen 127.0.0.1:8090`，之后打开 <http://127.0.0.1:8090>。以后每次启动都要带上这个参数。

</details>

<details>
<summary><b>用 Docker Compose</b></summary>

仓库里的 [docker-compose.yml](docker-compose.yml) 可以直接用，步骤见[部署说明第 1 节](docs/deploy.md#1-docker-compose推荐)。

这样装的容器不叫 `maitu`，本页后面的 `docker … maitu` 命令要换成下面的写法，在 `docker-compose.yml` 所在的目录里运行：

| 要做的事 | 命令 |
|---|---|
| 停止、启动 | `docker compose stop`、`docker compose start` |
| 看日志 | `docker compose logs --tail 20 mt`，持续看加 `-f` |
| 自检 | `docker compose exec mt /usr/local/bin/mt healthcheck` |
| 升级 | 按[部署说明第 3 节](docs/deploy.md#3-数据备份)备份数据和原镜像信息，再按第 6 节升级 |
| 忘了登录口令 | 按下方重置口令步骤操作，把 `docker stop maitu`、`docker start maitu` 换成上面的停止、启动 |
| 恢复备份 | 直接按[部署说明第 3 节](docs/deploy.md#3-数据备份)恢复，不执行下方针对单容器的改名命令 |
| 换端口 | 把 `docker-compose.yml` 里的 `127.0.0.1:8080:8080` 改成 `127.0.0.1:8090:8080`，再 `docker compose up -d` |

</details>

## 能做什么

| 页面 | 用来干什么 |
|---|---|
| **今日** | 一屏看完今天的市场：指数、市场温度、参考仓位、自选股里谁有情况、行业涨跌、重要资讯 |
| **A 股看盘** | 日线、分钟线、实时分时、五档和逐笔；K 线旁边有估值、资金流、筹码分布、研报、公告、龙虎榜；可以设价格告警 |
| **云图** | 全市场一张图，面积是市值，颜色是涨跌，从行业点到个股 |
| **选股** | 按价格、涨跌幅、市值、估值、质量、红利、动量等条件筛全市场，可以只看某个板块，也可以用一句话描述条件；能看这组条件过去的表现 |
| **资讯** | 汇总十来个快讯和公告来源，相同的新闻合并，按重要程度弹出；带业绩预告、解禁、增减持日历 |
| **策略** | 内置 13 条策略，也可以自己建，或者写一句话生成。每条都能回测，并做防止“只在历史上好看”的体检。回测成绩和上线以来的真实成绩分开显示 |
| **持仓** ＊（开关叫“模拟交易”） | A 股模拟盘：按 T+1、整手、佣金、印花税撮合，一个账户可以同时跟踪多条策略，下单前强制过风控，有一键暂停 |
| **研究** | 指数估值、因子研究、研究笔记 ＊ |
| **美股**（装插件后出现） | 美股报价、分时、日 K、估值、财报日和价格告警。只做行情和描述，不给买入信号 |
| **加密** ＊ | 币安、OKX 的现货与永续行情、资金费率、持仓量；Polymarket 预测市场的行情和模拟交易 |
| **AI 助手**（填了模型才用） | 解释今天发生了什么、诊断个股、挑策略的毛病。只能读数据，不能下单，也不能改设置 |

带 ＊ 的默认关闭，在“系统设置 → 功能模块”里打开。“持仓”一直在顶部导航里，没打开时点进去也能直接启用。

<table>
<tr>
<td width="50%"><img src="docs/images/watch.png" alt="A 股看盘页：左边选股票，中间看图，右边看五档和逐笔"><br>A 股看盘</td>
<td width="50%"><img src="docs/images/cloud.png" alt="云图：面积是市值，颜色是涨跌"><br>云图</td>
</tr>
<tr>
<td><img src="docs/images/strategy.png" alt="策略库：每条策略分开写回测和上线以来的成绩"><br>策略库</td>
<td><img src="docs/images/portfolio.png" alt="持仓页：名为“演示账户”的模拟盘"><br>模拟盘（演示账户）</td>
</tr>
</table>

**关于“市场温度”。** 它用沪深 300 的股债利差（股票收益率减去国债收益率）判断贵不贵，再用成交、融资、市场广度和涨跌强弱判断冷热。公式和当天每一步的数字都能在页面上点开看。算法与回测见 [docs/design.md](docs/design.md)。

**关于策略提案的时间。** 用到市场温度的策略，要等当天全市场数据算齐才出提案：默认 17:30 开始同步，我们的测试机上大约要再等 20 分钟，网络和机器不同会有差别。只看估值或均线的策略会早一些。到 22:00 数据仍不齐，当天就不出，页面会写明缺什么。

## 配置

日常设置都在网页右上角 **⚙ → 系统设置** 里改，存在本地数据库，不需要配置文件。最常用的几项：

| 要做的事 | 在哪里改 |
|---|---|
| 接入 AI 模型 | 系统设置 → AI：填接口地址、模型名和密钥。支持任何兼容 OpenAI 接口的服务，默认关闭 |
| 把提醒推送到手机 | 系统设置 → 通知：添加钉钉、飞书、企业微信或 Telegram 机器人 |
| 改每天自动同步的时间 | 系统设置 → 数据与同步：默认交易日 17:30 开始，22:00 截止 |
| 访问境外数据源、Telegram | 系统设置 → 网络：填海外出站代理。A 股数据始终直连，不走代理 |
| 用域名访问 | 设环境变量 `MT_ALLOWED_HOSTS=你的域名`，并在前面放一个带 HTTPS 的反向代理，做法见[部署说明第 2 节](docs/deploy.md#2-caddy-反代自动-https) |
| 关掉用不到的页面 | 系统设置 → 功能模块 |
| 备份个人数据 | 系统设置 → 存储与备份；要备份行情数据，见下面的“升级与备份” |

全部环境变量、启动参数和高级选项见 [docs/configuration.md](docs/configuration.md)。

## 插件

默认一个都不装。在 **⚙ → 插件** 里安装，安装包有签名和校验，可以升级，也可以切回上一个版本。

| 官方插件 | 作用 | 要准备什么 |
|---|---|---|
| `us-market` | 美股行情 | 不需要账号。数据来自免费公开接口，可能有延迟 |
| `ths-finance` | 同花顺金融数据：涨停、炸板、异动原因 | 自己向同花顺申请 Key |

源码在 [maitu-labs/maitu-plugins](https://github.com/maitu-labs/maitu-plugins)。想自己写插件，看[插件协议](docs/plugin-protocol.md)。

> 插件是会在你机器上运行的程序。只安装你信任的来源。

## 升级与备份

**升级**。以下只适用于快速开始的正式版容器。在 `maitu` 目录运行。会保留原容器、镜像 ID 和启动配置，按原引擎更新。改过端口、挂载、环境变量或启动参数的，先把最后的 `docker run` 换成自己的命令，保留末尾的 `"$image"` 和原来的启动参数。按摘要安装的请手动选同一引擎的版本。确认没有上次留下的 `maitu-before` 再操作。

```bash
(
  set -eu
  umask 077
  backup=$(mktemp -d ./maitu-backup.XXXXXXXX)
  docker inspect maitu > "$backup/container.json"
  docker inspect -f '{{.Image}}' maitu > "$backup/image"
  current=$(docker inspect -f '{{.Config.Image}}' maitu)
  [[ "$current" =~ ^ghcr.io/maitu-labs/maitu:(latest|v[0-9]+\.[0-9]+\.[0-9]+)(-duckdb)?$ ]] || exit 1
  tag=latest
  if [[ "$current" == *-duckdb ]]; then tag=latest-duckdb; fi
  image="ghcr.io/maitu-labs/maitu:$tag"
  docker pull "$image"
  docker stop maitu
  sudo cp -a data "$backup/data"
  for f in mt.db market.duckdb tick.duckdb; do sudo test -s "$backup/data/$f"; done
  echo "$backup"
  docker rename maitu maitu-before
  docker run -d --name maitu --restart unless-stopped -p 127.0.0.1:8080:8080 -v "$PWD/data:/app/data" "$image"
)
```

记下输出的备份目录名。失败的备份不要用于恢复。备份失败时原容器还在，查清原因后用 `docker start maitu` 恢复服务。升级验证无误再移除停着的 `maitu-before`。

**同版本恢复**。以下恢复命令只用于快速开始的单容器安装，Compose 用户请按[部署说明第 3 节](docs/deploy.md#3-数据备份)恢复。确认镜像 ID 与备份的 `image` 文件一致，把 `original=maitu-before` 改成 `original=maitu`。先在旁路复制并检查，再停机换目录。

**跨版本退回**。升级后数据结构可能改变。把下面的目录名换成升级前的备份，直接启动保留下来的旧容器。升级后的数据保存在 `restore.*` 下。若新版容器未创建，跳过停止和改名新版的两行。

```bash
(
  set -eu
  backup=./maitu-backup.XXXXXXXX
  original=maitu-before
  saved=$(cat "$backup/image")
  actual=$(docker inspect -f '{{.Image}}' "$original")
  [[ "$saved" =~ ^sha256:[0-9a-f]{64}$ && "$saved" == "$actual" ]] || exit 1
  stage=$(mktemp -d ./restore.XXXXXXXX)
  sudo cp -a "$backup/data" "$stage/data"
  for f in mt.db market.duckdb tick.duckdb; do sudo test -s "$stage/data/$f"; done
  docker stop maitu
  if [[ "$original" == maitu-before ]]; then
    docker rename maitu "maitu-failed-${stage##*.}"
    docker rename maitu-before maitu
  fi
  sudo mv -T data "$stage/previous"
  sudo mv -T "$stage/data" data || { sudo mv -T "$stage/previous" data; exit 1; }
  if ! docker start maitu; then
    docker stop maitu
    sudo mv -T data "$stage/failed"
    sudo mv -T "$stage/previous" data
    exit 1
  fi
)
```

备份里有你的 AI 密钥和机器人地址，存到别处之前先加密。反向代理、HTTPS、每天自动备份见[部署说明](docs/deploy.md)。

## 接入外部 AI 工具（MCP）

Claude Code、Cursor 等支持 MCP 的工具可以直接查询本地数据，一共 19 个工具，全部只读。用单文件程序时：

```json
{
  "mcpServers": {
    "maitu": { "command": "/path/to/mt", "args": ["mcp", "-db", "/path/to/data/mt.db"] }
  }
}
```

程序在服务器上、AI 工具在自己电脑上时，在“系统设置 → AI”里签发一个只读令牌，按 [docs/mcp-remote.md](docs/mcp-remote.md) 配置。注意其中两个工具会返回你的持仓和笔记。

## 架构

整个程序是一个 Go 编译出来的文件，网页也在里面。数据存在三个本地文件里，除此之外不依赖别的服务。

```mermaid
flowchart LR
    Src["公开数据源<br/>行情 · 指数 · 公告 · 资讯"] --> Jobs
    Plugin["插件（独立进程，可选）<br/>美股 · 同花顺"] --> Jobs
    subgraph mt["mt（单个程序）"]
        Jobs["定时同步<br/>实时行情 · 告警"] --> DB[("本地数据库<br/>mt.db · market.duckdb · tick.duckdb")]
        DB --> Calc["计算<br/>温度 · 选股 · 回测 · 模拟盘与风控"]
        Calc --> Web["网页与接口"]
    end
    Web --> Browser["浏览器"]
    Web --> MCP["AI 工具（MCP，只读）"]
    Web -. "填了模型才用" .-> LLM["你自己的 AI 模型服务"]
```

代码怎么组织见 [docs/architecture.md](docs/architecture.md)。

## 常见问题

**首页没有温度或仓位建议。** 首次启动要等几分钟。之后还没有，点首页上的“补齐”，或到 ⚙ → 数据健康看是哪一项没取到。中证指数官网会拦截一部分服务器的 IP，这时沪深 300 市盈率取不到，程序会明确写“缺沪深300 市盈率”，不会用别的数顶替。

**提示被限流，或者某个来源取不到。** 数据来自免费公开接口，请求多了会被对方临时限制。程序会自动放慢、换备用来源、过一会儿再试，一般不用处理。不要反复点同步。

**选股页说数据不足。** 全市场日线还没取完，进度在首页和数据健康页。

**忘了登录口令。** 重新设一个就行，其他数据不受影响。设好新口令后，所有设备上原来的登录都会失效，要用新口令重新登录。

<details>
<summary>Docker 安装：重设登录口令的步骤</summary>

在快速开始建的 `maitu` 目录里依次运行。镜像里没有 `sqlite3`，要装在宿主机上（Debian、Ubuntu：`sudo apt install sqlite3`）。

```bash
docker stop maitu
mkdir -p mt-db-backup && sudo cp -a data/mt.db* mt-db-backup/
sudo sqlite3 data/mt.db "DELETE FROM app_config WHERE key = 'auth';"
docker start maitu
sleep 5; sudo cat data/setup-token
```

最后一行打印新的初始化令牌。打开网页，填上令牌，设置新口令（至少 10 位）。确认能登录后，可以删掉 `mt-db-backup`。

</details>

<details>
<summary>单文件程序：重设登录口令的步骤</summary>

1. 停掉正在运行的 `mt`（在它的窗口里按 Ctrl+C）。
2. 在程序所在的目录里运行下面两行。没有 `sqlite3` 的话先装上，Windows 可以从 [sqlite.org](https://www.sqlite.org/download.html) 下载命令行工具；Windows 上备份直接在文件管理器里复制 `data` 文件夹里的 `mt.db`。

   ```bash
   mkdir -p mt-db-backup && cp data/mt.db* mt-db-backup/
   sqlite3 data/mt.db "DELETE FROM app_config WHERE key = 'auth';"
   ```

3. 重新运行 `./mt serve`，在本机打开 <http://127.0.0.1:8080>，直接设置新口令，不需要令牌。

</details>

**能用来实盘交易吗？** 不能。没有接任何券商，所有下单都是模拟。

**有问题或建议去哪里说？** 点 ⚙ 菜单底部的“反馈问题”，会打开 GitHub 的填写页面，需要 GitHub 账号。只自动带上版本号，其他内容由你自己写。那里的内容是公开的，不要写口令、密钥和真实持仓。

**数据会传到外面吗？** 程序没有统计和上报。它只会访问数据源、你自己配置的 AI 服务和机器人，以及检查和安装插件时访问 GitHub。用 AI 时，相关的行情、资讯和你的持仓、笔记可能会作为上下文发给那个 AI 服务。

**macOS 或 Windows 上能用 Docker 跑吗？** 应该可以用 Docker Desktop，**但我们没有实测过**。照快速开始做，跳过 `chown` 那一步，令牌直接打开 `data/setup-token` 看。遇到问题欢迎反馈。

## 数据来源与使用条款

| 来源 | 用来取什么 |
|---|---|
| 通达信 | A 股与场内基金的清单、日线、分钟线、实时行情、板块、财务数据 |
| 腾讯财经 | A 股实时报价和日线的备用来源 |
| 中证指数 | 指数点位、市盈率、成交额 |
| 东方财富 | 国债收益率、融资融券、基金净值、财报与分红、公告、快讯、研报、龙虎榜 |
| 巨潮资讯、深交所、上交所 | 公告、投资者问答、交易日历 |
| 中国人民银行、国家统计局、中债 | 社融、LPR、PMI、收益率曲线 |
| 财联社、新浪、华尔街见闻、同花顺、CoinDesk、Cointelegraph | 快讯（金十可选，默认关闭） |
| Yahoo Finance | 境外指数；美股插件的行情 |
| 币安、OKX、Polymarket | 加密货币与预测市场行情 |
| 同花顺金融数据（插件） | 涨停、异动原因等，需要自己的 Key |

使用前请了解：

- 这些大多是公开网页或客户端在用的接口，**不是数据方正式承诺提供的服务**，随时可能变化、限流或失效，数据也可能延迟或出错。
- 本项目只在你的机器上抓取和计算，**不转发、不分发任何数据**，也不附带数据。
- 各来源的数据归其权利人所有。请自行遵守它们的使用条款和访问频率限制；用于商业用途前，请先取得数据方的授权。
- 代码里保留了对第三方闭源软件 `stockdb` 的兼容。本项目不提供、不启动它，没有它不影响使用。

## 不构成投资建议

本项目只用于个人研究和技术学习。页面上的温度、仓位、信号、回测结果和 AI 生成的内容**都不是投资建议**，也不保证准确。历史回测不代表未来收益。根据本项目做出的任何投资决定，风险由你自己承担。

## 参与开发

提问题和改代码前请看 [CONTRIBUTING.md](CONTRIBUTING.md)。发现安全漏洞请按 [SECURITY.md](SECURITY.md) 私下报告，不要发公开 issue。

## 许可证

Copyright © 2026 Maitu Labs。本仓库的代码按 [GNU AGPL-3.0](LICENSE) 发布，仅此版本（`AGPL-3.0-only`）。简单说：

- 可以自由使用、修改和分发，自己用不需要公开任何东西。
- **如果你改了代码，并且让别人通过网络使用它，就必须向这些用户公开你修改后的源码。** 界面 ⚙ 菜单底部有“源码”链接，改过的版本请把它指向你自己的仓库（`web/src/sourceLink.ts`）。

写插件不受上面的限制：[官方插件仓库](https://github.com/maitu-labs/maitu-plugins)和其中的 SDK 按 MIT 发布，本仓库的[插件协议](docs/plugin-protocol.md)（正文和 [Schema](docs/plugin-protocol/LICENSE-MIT)）与[插件示例](examples/plugins/LICENSE-MIT)也可以按 MIT 使用。发布产物里包含的第三方组件见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。

感谢 [gotdx](https://github.com/bensema/gotdx)、[a-stock-data](https://github.com/simonlin1212/a-stock-data)、[DuckDB](https://duckdb.org/)、[modernc.org/sqlite](https://gitlab.com/cznic/sqlite)、[Apache ECharts](https://echarts.apache.org/)、[TradingView Lightweight Charts](https://www.tradingview.com/)，以及清单里的其他项目。
