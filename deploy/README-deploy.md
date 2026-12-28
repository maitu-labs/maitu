# 测试机自动部署（DuckDB 镜像 + docker compose）

本目录是测试机上 `/srv/mt` 的内容。合入 main 后的流程：

```
push main → image.yml（原生构建 arm64/amd64 → 冒烟 → GHCR :main、:sha-<7位>）
          → deploy.yml（workflow_run）→ SSH 部署密钥 → deploy-wrapper.sh → sudo deploy.sh <digest>
                                        部署前快照 → compose up -d → /healthz 轮询 → 失败自动回滚
                                        成功后从新镜像 /app/deploy 同步服务器脚本（见“二、部署”）
```

> 本文只写通用步骤，**不要**把服务器地址、SSH 端口、密钥或 token 写进仓库。

## 文件

| 文件 | 放到 | 说明 |
|---|---|---|
| `compose.yaml` | `/srv/mt/compose.yaml` | 镜像、端口、内存都从 `.env` 读取；只绑 `127.0.0.1` |
| `env.example` | `/srv/mt/.env` | 复制后按机器填写，`root:root 600` |
| `lib.sh` | `/srv/mt/lib.sh` | 三个脚本共用的路径与函数 |
| `deploy.sh` | `/srv/mt/deploy.sh` | `deploy.sh <ghcr.io/…@sha256:…>`，部署 + 自动回滚 |
| `backup.sh` | `/srv/mt/backup.sh` | `backup.sh [daily\|predeploy]`，冷备 + zstd 压缩 |
| `restore.sh` | `/srv/mt/restore.sh` | `restore.sh <归档> [--no-start]` |
| `deploy-wrapper.sh` | `/srv/mt/deploy-wrapper.sh` | SSH 强制命令，只允许部署本项目镜像（新旧两个地址）的 digest |
| `systemd/mt-backup.*` | `/etc/systemd/system/` | 每日 05:30（Asia/Shanghai）备份 |

除 `env.example` 和 `systemd/` 外，上表的文件都打进了 DuckDB 镜像的 `/app/deploy`，**首次放置之后不用再手动更新**：`deploy.sh` 部署成功后会从新镜像里取出并替换服务器副本（见“二、部署”）。

服务器上的目录结构：

```
/srv/mt/                    root:root 755
├── compose.yaml lib.sh   root:root 644（部署用户不可写）
├── deploy.sh backup.sh restore.sh deploy-wrapper.sh   root:root 755
├── .env                    root:root 600
├── data/                   65532:65532 750（挂载到容器 /app/data）
├── backup/                 root:root 700（daily-*.tar.zst、predeploy-*.tar.zst）
└── deploy/                 current、previous、history.log、logs/
```

## 一、服务器初始化（一次性，用有 sudo 的管理账号执行）

1. **准备软件**：需要 docker（含 compose 插件）、curl、`sqlite3`、`zstd`。

   ```bash
   sudo apt-get update && sudo apt-get install -y sqlite3 zstd
   ```

2. **选端口和内存**：

   ```bash
   sudo ss -ltnp          # 选一个没被占用的端口，只绑 127.0.0.1
   free -h                # 按“可用内存”给 MT_MEM_LIMIT，给机器上其他服务留足余量
   ```

3. **放置文件**（在仓库根目录把 `deploy/` 拷到服务器，例如 `scp -r deploy <管理账号>@<服务器>:/tmp/mt-deploy`）：

   ```bash
   sudo install -d -m 755 -o root -g root /srv/mt /srv/mt/deploy
   sudo install -d -m 700 -o root -g root /srv/mt/backup
   sudo install -d -m 750 -o 65532 -g 65532 /srv/mt/data
   cd /tmp/mt-deploy
   sudo install -m 644 -o root -g root compose.yaml lib.sh /srv/mt/
   sudo install -m 755 -o root -g root deploy.sh backup.sh restore.sh deploy-wrapper.sh /srv/mt/
   sudo install -m 600 -o root -g root env.example /srv/mt/.env
   sudoedit /srv/mt/.env   # 填 MT_HOST_PORT、MT_MEM_LIMIT
   ```

4. **每日备份**（服务器时区一般是 UTC，timer 里显式写了 `Asia/Shanghai`）：

   ```bash
   sudo install -m 644 systemd/mt-backup.service systemd/mt-backup.timer /etc/systemd/system/
   sudo systemctl daemon-reload && sudo systemctl enable --now mt-backup.timer
   systemctl list-timers mt-backup.timer
   ```

5. **部署用户与受限密钥**：

   ```bash
   sudo useradd --create-home --shell /bin/bash mtdeploy     # 不设密码，只允许密钥登录
   # 只允许以 root 执行 deploy.sh 这一个脚本（deploy.sh 自己再校验参数）
   echo 'mtdeploy ALL=(root) NOPASSWD: /srv/mt/deploy.sh' | sudo tee /etc/sudoers.d/mtdeploy
   sudo chmod 440 /etc/sudoers.d/mtdeploy && sudo visudo -cf /etc/sudoers.d/mtdeploy
   ```

   在**自己电脑的临时目录**生成专用密钥（不要复用个人密钥）：

   ```bash
   ssh-keygen -t ed25519 -N '' -C mt-deploy@github-actions -f ./mt_deploy_key
   ```

   把公钥加到服务器 `/home/mtdeploy/.ssh/authorized_keys`（目录 700、文件 600、属主 mtdeploy），整行写成：

   ```
   command="/srv/mt/deploy-wrapper.sh",restrict,no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding ssh-ed25519 AAAA… mt-deploy@github-actions
   ```

   `mtdeploy` **不加入 docker 组**：它唯一能做的事就是经 wrapper 以 sudo 调用 `deploy.sh`，wrapper 只放行下列命令（单个空格分隔，`<ref>` 必须是 `ghcr.io/maitu-labs/maitu@sha256:<64 位十六进制>`，过渡期也接受迁移前的旧地址 `ghcr.io/mistquay/market-thermometer@sha256:…`，其他地址一律拒绝）：

   | SSH 命令 | 实际执行 |
   |---|---|
   | `deploy <ref>`（旧写法：只传 `<ref>`，仍然接受） | `sudo deploy.sh <ref>` |

6. **GitHub Secrets**（仓库 Settings → Secrets and variables → Actions，或 `gh secret set <名字> < 文件`，不要用 `--body` 把值留在 shell 历史里）：

   | Secret | 内容 |
   |---|---|
   | `DEPLOY_SSH_KEY` | 上一步生成的私钥全文 |
   | `DEPLOY_HOST` | 服务器地址 |
   | `DEPLOY_PORT` | SSH 端口 |
   | `DEPLOY_USER` | `mtdeploy` |
   | `DEPLOY_KNOWN_HOSTS` | `ssh-keyscan -p <端口> <服务器>` 的输出，先和自己 `~/.ssh/known_hosts` 里的指纹核对 |

   写完 secret 后删除本地私钥文件。

7. **GHCR**：镜像包是公开的，服务器不用登录。若改成私有，在服务器上用只有 `read:packages` 权限的 token 执行 `sudo docker login ghcr.io`（root 的 docker 凭据，token 不进仓库）。

## 二、部署

- **自动**：合入 main → image.yml 成功 → deploy.yml 部署该次构建的 manifest digest。
- **手动（GitHub）**：Actions → *Deploy (test server)* → Run workflow，选择 main，填 `sha256:<digest>`（从 image.yml 的运行摘要复制）。镜像包不随仓库转移，回滚到迁移前的版本时，“镜像地址”选 `ghcr.io/mistquay/market-thermometer`。
- **手动（服务器）**：

  ```bash
  sudo /srv/mt/deploy.sh ghcr.io/maitu-labs/maitu@sha256:<digest>
  cat /srv/mt/deploy/history.log
  ```

健康检查失败时，`deploy.sh` 只在输出（也就是公开的 Actions 日志）里打印容器状态和日志文件路径，完整容器日志保存在服务器 `/srv/mt/deploy/logs/failed-<时间>-<digest 前 12 位>.log`（root 600，保留最近 20 份）。

`deploy.sh` 的退出码：`0` 成功；`1` 失败，已回到原版本（首次部署失败则服务停止）；`2` 回滚时旧版本也起不来，已恢复部署前快照（或仍未恢复），**需要人工检查**；`64` 参数错误。

新版本升级过数据结构后才启动失败时，旧版本会拒绝打开升级过的库，`deploy.sh` 随即恢复部署前快照并启动旧版本，退出码 `2`。服务会自己恢复，要做的是看 `deploy/history.log` 和失败日志，确认后删掉 `/srv/mt/data.replaced-<时间>`（失败现场，和数据目录一样大）。各种情况的完整说明和主动降级的步骤见 [docs/deploy.md 第 6 节](../docs/deploy.md#6-升级与降级)。

健康检查默认等 180 秒。要调整时在 `.env` 里写 `MT_HEALTH_TIMEOUT=<秒数>`，手动执行也可以临时用 `sudo MT_HEALTH_TIMEOUT=300 /srv/mt/deploy.sh …`。升级数据要很久的版本怎么部署，见 [docs/deploy.md 第 6 节](../docs/deploy.md#6-升级与降级)。

`deploy.sh` 和 `restore.sh` 脱离 SSH 会话运行：断线、Actions 超时或取消都不会让它停在半路。前提是 systemd-logind 的 `KillUserProcesses` 没有打开（Ubuntu 默认关闭，测试机已确认，设置在 `/etc/systemd/logind.conf`）。过程日志在 `/srv/mt/deploy/logs/run-*.log` 和 `restore-*.log`（root 600，各保留最近 20 份），结果看 `deploy/history.log`。

### 服务器脚本自同步

`deploy.sh` 在新镜像通过健康检查、记好 current 之后，从**这次部署的 digest** 新建一个不启动的容器，取出 `/app/deploy`，按 `lib.sh` 里的白名单（`SYNC_FILES`）替换 `/srv/mt` 下的副本：

- 只同步白名单里的 6 个文件；`.env`、sudoers、`authorized_keys`、systemd 单元一律不碰（这几样改了要手动处理）。
- `/srv/mt` 必须归 root 且组和其他用户不可写，否则不同步。
- 每个文件必须是普通文件（不是符号链接）、非空、小于 1 MiB；脚本先过 `bash -n`，compose 文件先过 `docker compose config`。任何一项不通过就整批放弃，一个文件都不换。
- 全部通过后在 `/srv/mt` 里逐个 rename 替换，属主固定 `root:root`，权限按白名单（脚本 755，其余 644）。正在运行的 `deploy.sh` 被替换不影响本次执行。
- 同步失败**不影响已经成功的部署**：退出码仍是 0，输出和 `history.log` 里记一条 `warn: script sync failed`。
- 镜像里没有 `/app/deploy`（本功能之前的镜像、CGO=0 的 `:nightly` / `:latest`）时保持现有脚本不变。回滚到这类旧 digest 不会把脚本退回旧版。

> 这意味着：部署到测试机的 digest 里的脚本会以 root 身份在宿主机上运行。wrapper 只放行本项目两个 GHCR 地址（新地址和迁移前的旧地址）的 digest，部署密钥只在 GitHub Secrets 里。手动部署只选已核实来源的 digest。

**旧服务器第一次启用**（WP-4 时放置的脚本还没有同步功能，也不认识 `deploy <ref>` 格式）：按“一、3”把 `deploy/` 下的文件再 `install` 一遍即可（`.env` 不用动），之后由部署自动保持最新。

## 三、访问与首次初始化

端口只绑在服务器回环地址，从自己电脑用 SSH 隧道访问（用自己的管理账号，不是 mtdeploy）：

```bash
ssh -N -L 8080:127.0.0.1:<MT_HOST_PORT> <管理账号>@<服务器> -p <SSH端口>
# 浏览器打开 http://127.0.0.1:8080
```

首次打开要设置登录口令，需要一次性初始化令牌：

```bash
sudo cat /srv/mt/data/setup-token
```

口令设置成功后文件自动删除、令牌失效。设置口令之前，部署和每晚备份重启容器都会沿用同一个令牌，不用每次重新读取；要作废它，停容器后删掉该文件再启动即可换新令牌。

## 四、备份与恢复

- `backup.sh daily`：每天 05:30（北京时间，A 股、美股都不在盘中）由 `mt-backup.timer` 执行，保留最近 3 份。
- `backup.sh predeploy`：`deploy.sh` 每次切换前自动执行，只保留最新 1 份。
- 备份和恢复都要求 `mt.db`、`market.duckdb`、`tick.duckdb` 可读且非空，主库通过 SQLite 完整性检查，两个分析库核对 SQLite 或 DuckDB 文件头和最小长度。缺库或检查失败时，保留旧备份和原目录。转换中断时请先另存整个数据目录，保留转换原件。
- 查询不到容器状态时中止操作。恢复先解压并检查，再停机切换目录。原本运行的服务会在重启后检查健康，恢复副本启动失败则切回原目录。如果冷备后容器启动失败，脚本会报错并保留完整归档，暂不轮换旧备份，请立即检查服务。
- DuckDB 文件在进程打开时不能直接复制，所以备份是**冷备**：容器先停，复制到暂存目录后立刻重启（停机只有复制耗时），再在容器外检查 `mt.db` 完整性、压缩。
- **备份里有 AI 密钥、Webhook、登录口令哈希**，归档权限 600；拷到异地前先加密（`age`、`rclone crypt` 等）。

恢复：

```bash
ls -lt /srv/mt/backup/
sudo /srv/mt/restore.sh /srv/mt/backup/daily-YYYYmmdd-HHMMSS.tar.zst
curl -fsS http://127.0.0.1:<MT_HOST_PORT>/healthz
```

原数据目录会保留为 `/srv/mt/data.replaced-<时间>`，确认无误后手动删除。

## 五、排查

```bash
sudo docker compose --project-directory /srv/mt logs --tail 200 mt
cat /srv/mt/deploy/current /srv/mt/deploy/previous
sudo ls -lt /srv/mt/deploy/logs/                # 部署失败时保存的容器日志
journalctl -t mt-deploy --since today          # wrapper 收到的请求
journalctl -u mt-backup.service --since today  # 每日备份
```

- 只清理本项目的旧镜像（`deploy.sh` 保留 current 和 previous，并且只看这次部署的那个镜像地址；换地址后旧地址剩下的镜像要按 ID 手动删），不要在共享服务器上执行 `docker system prune` / `docker image prune -a`。
- DuckDB 镜像写出的 `market.duckdb` / `tick.duckdb` 与 CGO=0 镜像（`:nightly`、`:latest`）互不兼容，不要把同一个数据目录交给两种镜像。

## 六、经 Cloudflare Tunnel 暴露

适用于 `cloudflared` 跑在宿主机、把公网域名转发到 `127.0.0.1:<MT_HOST_PORT>` 的情况。**先用 SSH 隧道设好登录口令，再开隧道**（未初始化前谁先访问谁就能设口令，虽然要 setup token，也不要冒这个险）。

容器经 docker 端口映射收到的请求，来源地址都是 docker 网关；不做下面的配置时，所有公网访客共用一个登录限速桶，别人连续输错口令时，你的新登录也会一起被挡住。

1. **cloudflared ingress**：`service` 指向 `http://127.0.0.1:<MT_HOST_PORT>`，不要设置 `httpHostHeader`（保持访客原始 Host，程序的同源校验要求 `Origin` 与 `Host` 一致）。
2. **允许的 Host**：在 `/srv/mt/.env` 填 `MT_ALLOWED_HOSTS=<你的域名>`（多个用逗号分隔），否则请求会被 Host 校验拒绝。
3. **可信代理网段**：查出本项目 docker 网络的网段（compose 项目名是 `market-thermometer`，默认网络一般叫 `market-thermometer_default`，以 `docker network ls` 为准）：

   ```bash
   sudo docker network ls --filter name=market-thermometer
   sudo docker network inspect <网络名> --format '{{range .IPAM.Config}}{{.Subnet}} gw={{.Gateway}}{{"\n"}}{{end}}'
   ```

   在 `.env` 填：

   ```
   MT_TRUST_PROXY=true
   MT_TRUSTED_PROXIES=<上面查到的 Subnet>
   MT_CLIENT_IP_HEADER=Cf-Connecting-IP
   ```

   然后 `sudo /srv/mt/deploy.sh <当前 digest>`（或等下一次自动部署）让容器带上新变量。也可以只填网关地址（`gw=` 后面那个 IP）。不要填 `0.0.0.0/0` 或整段公网地址。
4. **效果**：只有来源属于 `MT_TRUSTED_PROXIES` 的请求，程序才按 `Cf-Connecting-IP` → `X-Real-IP` 的顺序取访客 IP（填了 `MT_CLIENT_IP_HEADER` 就只认那一个），并采信 `X-Forwarded-Proto`（决定会话 Cookie 是否带 `Secure`）；`X-Forwarded-For` 的最左值可伪造，一律不采信。来源不在网段内时，这些头全部忽略。两项留空时行为与以前完全一致。
5. **注意**：
   - 宿主机上任何能连 `127.0.0.1:<MT_HOST_PORT>` 的进程都会被当成可信代理，可以伪造访客 IP。测试机只放可信的服务。
   - docker 网络被删除重建（如首次部署失败时的 `compose down`）后网段可能变化。网段对不上时只是退回“所有访客共用一个桶”，不会放宽安全性；重新查一次填回即可。
   - SSH 隧道访问不带 `Cf-Connecting-IP`，仍按网关地址计数，不影响使用。
6. **建议加 Cloudflare Access**：在 Cloudflare Zero Trust 里给这个域名建一个 Access 应用（邮箱验证码或身份提供商登录），只放行自己，登录页就不会暴露给整个公网。若同一域名还给远程 MCP 客户端用（`mt mcp -remote <url>/api/mcp`），要给 `/api/mcp` 配 Service Token 或单独的放行策略，否则 MCP 请求会被 Access 拦截。

**负责人手动验证**：开启后从一个网络连续输错口令 5 次被锁，再换另一个网络（例如手机流量）仍能正常登录；“设置 → 操作记录 → 登录与密码”里能看到这几次失败；登录后在浏览器开发者工具里确认 `mt_session` Cookie 带 `Secure`。
