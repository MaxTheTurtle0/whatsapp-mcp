# Development

Use Go 1.26.12 or newer with CGO enabled and GCC. SQLite uses go-sqlite3. Work on a branch and use synthetic fixtures. Keep session material, identifiers from real conversations, private hostnames, tokens, logs and deployment-specific configuration outside version control.

```sh
make lint
go test -count=1 -race ./...
make smoke
make e2e
bash scripts/mdtest-parity.sh
docker compose config --quiet
```

The managed runtime lives in internal/hub. Its public transport accepts only reviewed tool names and re-encodes tool calls before passing them to the MCP SDK. Keep authority checks in both discovery and dispatch. The daemon owns pairing. The store owns cursor ordering, visibility and the atomic live-message transaction. The dashboard is embedded from internal/hub/web with no separate build or external assets.

To check the dashboard, install Playwright and its Chromium runtime in a separate development directory. Start a fresh unpaired `docker compose -p wamcpqa up -d --build --wait` project on free ports 8780 and 8781. Run `PLAYWRIGHT_MODULE=/absolute/path/to/playwright node scripts/dashboard-test.cjs`. It creates and revokes a synthetic agent. Stop the QA project after testing. Never target a real account.

## Updating the upstream base

The starting server source is [MaxTheTurtle0/mcp-whatsapp at a06b1c1](https://github.com/MaxTheTurtle0/mcp-whatsapp/tree/a06b1c1) incorporating [Sealjay/mcp-whatsapp at 0623f3b](https://github.com/Sealjay/mcp-whatsapp/tree/0623f3b). Only selected source files and fixtures were imported. The gateway is built in. There is no submodule or separate gateway checkout.

Add the original project as an upstream remote and review the delta before applying changes.

```sh
git remote add upstream https://github.com/Sealjay/mcp-whatsapp.git
git fetch upstream main
git log --oneline 0623f3b..upstream/main
git diff 0623f3b upstream/main -- cmd internal go.mod go.sum
```

Apply reviewed changes on a branch, adjusting module imports and reconciling local authentication, event, store and transport behaviour. Record the new base after integration. Avoid importing personal settings or upstream publication workflows. Test upgrades and restores with disposable volumes. Run a secret scan on all refs before making the repository public.

## OAuth browser check

Use an unpaired temporary store and the synthetic origins below. Run the server in a separate terminal, then use its temporary key path for the test. Stop the test server afterwards. The test routes both HTTPS hosts locally and checks browser headers on the authorization form and the redirect.

```sh
HUB_ORIGIN=https://wa.example.org HUB_REDIRECTS=https://provider.example.org/return \
  bin/whatsapp-mcp -store /path/to/temporary/store serve -addr 127.0.0.1:18780 -agents 127.0.0.1:18781
PLAYWRIGHT_MODULE=/absolute/path/to/playwright node scripts/oauth-browser-test.cjs /path/to/temporary/store/admin.key
```
