# Maitu (脉图投研)

**A self-hosted research tool for China A-share investors. It shows how hot or cold the market is, and covers quotes and charts, stock screening, strategy backtests and paper trading. Your data stays on your own machine.**

US stocks (via a plugin), crypto and an AI assistant are optional. Maitu is single-user: one installation is for one person. Do not share your password; if a friend wants to use it, let them install their own copy. Maitu does not connect to any broker and never places real orders. The user interface and most of the documentation are in Chinese; this page is only a short introduction.

[Full README in Chinese](README.md)

## Quick start

You need a Linux machine (x86 or ARM) with Docker, 2 GB of memory (4 GB for the DuckDB build described below), and 10 GB of free disk space. The full market history takes a few GB, and you need room for another copy or two when you back up before an upgrade or compact the database.

```bash
mkdir -p maitu/data && cd maitu && sudo chown 65532:65532 data
docker run -d --name maitu --restart unless-stopped -p 127.0.0.1:8080:8080 -v "$PWD/data:/app/data" ghcr.io/maitu-labs/maitu:latest
sleep 5; sudo cat data/setup-token
```

If the last command says the file does not exist, wait a few seconds and run it again.

Open <http://127.0.0.1:8080>, paste the token printed by the last command, and set a password. Maitu then starts downloading data by itself. The home page is usable after a few minutes; history for the whole market takes from under an hour to several hours in the background, depending mostly on your network.

**Port 8080 already in use?** Run `docker rm maitu`, change `-p 127.0.0.1:8080:8080` to `-p 127.0.0.1:8090:8080`, and open port 8090 instead.

**Page does not open?** Run `docker logs --tail 20 maitu` first; the last lines give the reason (in Chinese).

**Which image?** Use the default `:latest` (SQLite engine). It needs 2 GB of memory and can run screening, market breadth, factor research and backtests on the whole market. If you run backtests and factor research often and want them faster, use the DuckDB build, `:latest-duckdb`, with 4 GB of memory. The two builds cannot share data files. Moving from the default image to DuckDB converts your data on first start, which usually takes a few minutes to a quarter of an hour for whole-market data, depending on your machine, and needs free disk space for another copy of the market database. Until it finishes, the page shows a “please wait” notice in Chinese, then opens by itself. Follow the progress with `docker logs -f maitu`, and do not stop it or switch back halfway. You cannot simply switch back to the default image afterwards. Switch to the DuckDB build of v1.0.0 or later: earlier DuckDB builds cannot convert a default-image database that has been compacted. Back up the `data` directory first.

Do not expose the port to the internet before you have set a password.

Single-file builds for Linux (`linux_amd64`, or `linux_arm64` for ARM machines), Windows and macOS (Apple silicon) are on the [Releases](https://github.com/maitu-labs/maitu/releases) page. Each archive contains the program `mt`, `LICENSE` and `THIRD_PARTY_NOTICES`. If port 8080 is in use, the program exits at once and says so (in Chinese); run `./mt serve -listen 127.0.0.1:8090` instead.

For [Docker Compose](docker-compose.yml), use `docker compose stop`, `docker compose start` and `docker compose logs --tail 20 mt` for routine operations. Follow [section 3 of the deployment guide](docs/deploy.md#3-数据备份) for backups and restores. Skip the single-container upgrade and restore commands below.

## Back up, upgrade and restore

**Upgrade.** Run this from the quick-start directory with a stable image. It preserves the old container, image ID and settings. Keep the original engine. For a custom installation, adapt the last command to preserve your port, mounts, environment and arguments. If you pinned a digest, select the matching engine manually. Resolve any existing `maitu-before` container first.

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

Keep the printed backup path private. Discard incomplete backups. If copying fails, restart the original container with `docker start maitu`. Remove the stopped `maitu-before` only after verifying the upgrade.

**Same-version restore.** Check that your container's image ID matches the saved `image` file. Use the steps below, setting `original=maitu`.

**Downgrade.** Set the backup path below to the pre-upgrade copy. The original container opens the restored files directly. If the new container was never created, skip stopping and renaming it. The newer data stays in `restore.*`.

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

## Forgot your password?

Run these commands in the `maitu` directory. The image does not contain `sqlite3`, so install it on the host first (`sudo apt install sqlite3` on Debian or Ubuntu).

```bash
docker stop maitu
mkdir -p mt-db-backup && sudo cp -a data/mt.db* mt-db-backup/
sudo sqlite3 data/mt.db "DELETE FROM app_config WHERE key = 'auth';"
docker start maitu
sleep 5; sudo cat data/setup-token
```

Open the page, enter the new token and set a new password of at least 10 characters. Your other data is kept. Once the new password is set, all existing logins stop working.

For the single-file build, stop `mt`, back up `data/mt.db*`, run the same `sqlite3` command without `sudo`, and start `./mt serve` again. No token is needed when you open the page on the same machine.

## Links

- [Deployment](docs/deploy.md) · [Configuration](docs/configuration.md) · [Changelog](CHANGELOG.md)
- [Official plugins](https://github.com/maitu-labs/maitu-plugins) · [Plugin protocol](docs/plugin-protocol.md)
- [Contributing](CONTRIBUTING.md) · [Security policy](SECURITY.md)

## Disclaimer and license

Data comes from free public endpoints that may change, be delayed or stop working. You are responsible for following each provider's terms. Nothing in Maitu is investment advice.

Copyright © 2026 Maitu Labs. Licensed under [AGPL-3.0](LICENSE), this version only (`AGPL-3.0-only`): if you modify Maitu and let others use it over a network, you must offer them your modified source code. The plugin repository and SDK are MIT-licensed, and the plugin protocol (`docs/plugin-protocol.md`, `docs/plugin-protocol/`) and `examples/plugins/` here may also be used under MIT. Third-party components are listed in [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).
