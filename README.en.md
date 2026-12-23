# Maitu (脉图投研)

**A self-hosted research tool for China A-share investors. It shows how hot or cold the market is, and covers quotes and charts, stock screening, strategy backtests and paper trading. Your data stays on your own machine.**

US stocks (via a plugin), crypto and an AI assistant are optional. Maitu is single-user: one installation is for one person. Do not share your password; if a friend wants to use it, let them install their own copy. Maitu does not connect to any broker and never places real orders. The user interface and most of the documentation are in Chinese; this page is only a short introduction.

[Full README in Chinese](README.md)

## Quick start

You need a Linux machine with Docker, at least 2 GB of memory and 5 GB of free disk space.

```bash
mkdir -p maitu/data && cd maitu && sudo chown 65532:65532 data
docker run -d --name maitu --restart unless-stopped -p 127.0.0.1:8080:8080 -v "$PWD/data:/app/data" ghcr.io/maitu-labs/maitu:latest
sleep 5; sudo cat data/setup-token
```

<!-- Remove this paragraph when v1.0.0 is released -->
> **`:latest` is not available until v1.0.0 is released.** To try Maitu earlier, use `:nightly` in the command above.

Open <http://127.0.0.1:8080>, paste the token printed by the last command, and set a password. Maitu then starts downloading data by itself. The home page is usable after a few minutes; history for the whole market takes several hours in the background.

**Which image?** Use the default `:latest` (SQLite engine) unless you keep a lot of whole-market data and often run backtests and multi-factor research; in that case use the DuckDB build, `:latest-duckdb`. The two builds cannot share data files. Moving from the default image to DuckDB converts your data on first start, which can take hours; moving back is not supported. Back up the `data` directory first.

Do not expose the port to the internet before you have set a password.

Single-file builds for Linux, Windows and macOS (Apple silicon) are on the [Releases](https://github.com/maitu-labs/maitu/releases) page.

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
