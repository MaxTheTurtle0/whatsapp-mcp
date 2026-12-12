# Operating the service

## Network and data

The recommended Compose configuration publishes the private operator listener on 127.0.0.1 port 8780 and the agent listener on 127.0.0.1 port 8781. Inside the container both listen on all interfaces. Do not join the container to an untrusted network. Never publish the operator port. Access the dashboard on the host or with local SSH port forwarding using the same port number.

Use an HTTPS reverse proxy for remote agents. For example, on a machine with Tailscale Funnel configured and port 10000 free, the following publishes only the agent listener.

```sh
tailscale funnel --bg --https=10000 http://127.0.0.1:8781
```

For ChatGPT choose standard HTTPS on 443. A Cloudflare Tunnel can route its public hostname to `http://127.0.0.1:8781` when cloudflared runs on the same host. Configure OAuth as described in [the Dot guide](dot.md). The tunnel operator terminates TLS and is a trusted intermediary. Do not commit credentials. Using an external proxy remains optional.

Compose reads these variables from an untracked .env file.

| Variable | Default | Effect |
| --- | --- | --- |
| HUB_ORIGIN | empty | Set to one HTTPS origin without a trailing slash to enable OAuth |
| HUB_REDIRECTS | ChatGPT stable redirect | Comma-separated exact OAuth redirects |
| HUB_CALLBACK_HOSTS | connectors.api.openai.com | Comma-separated exact HTTPS webhook hostnames |
| WHATSAPP_MCP_READ_ONLY | false | Global block on WhatsApp changes even if the agent has write permission |
| WHATSAPP_MCP_FULL_HISTORY | false | Request additional history at first pairing only |
| MESSAGE_DAYS | 0 | Expire local messages by message time |
| MEDIA_DAYS | 0 | Expire cached downloads by file modification time |

Zero days means keep data. Positive values prune on startup and hourly. Back up first. Pruning deletes local data, including matching transcript and poll rows. It cannot change your phone's history. A later sync can import older messages again. Chat metadata, deletion markers, account keys, agent settings and unresolved sends remain. Downloaded files are managed independently of message retention. SQLite free pages, WAL files and old backups may retain data. Use encrypted disks and set your own backup expiry policy.

## Native Linux

Install Go 1.26.12 or newer (or a toolchain that can download it), GCC, make and Bash. Use ffmpeg when working with voice notes. The native installation uses a separate user service and private data directory.

```sh
scripts/install.sh
loginctl enable-linger "$USER"
cat ~/.local/share/whatsapp-mcp-hub/admin.key
```

The service reads `~/.config/whatsapp-mcp-hub/env` if present. Set HUB_ORIGIN and related options there. For native retention add `-message-days N` and `-media-days N` to ExecStart with a systemd user override. After changes run `systemctl --user daemon-reload` and `systemctl --user restart whatsapp-mcp-hub`. Before reinstalling, the script saves the stopped store, previous binary and previous unit under a new private backup directory. To roll back, stop the service, move the current data directory aside, copy the saved store back, install the previous binary and unit, reload systemd and start the service. Keep the failed installation until the restored service passes verification.

If a systemd override changes the private dashboard port, pass the matching loopback address when upgrading, for example `HUB_HEALTH_ADDR=127.0.0.1:18780 scripts/install.sh`. This variable only selects the installer's health check target. The systemd unit controls the actual listener.

For foreground development run `make build` then `bin/whatsapp-mcp -store ./store serve -addr 127.0.0.1:8780 -agents 127.0.0.1:8781`. Omitting `-agents` selects the original standalone daemon with different security and tool defaults. It does not enforce dashboard permissions. Do not expose that mode through the managed agent proxy.

## Checks and recovery

- Run `scripts/verify.sh --unpaired` to check liveness, anonymous access rejection and private pairing isolation. Run `scripts/verify.sh` to require WhatsApp readiness. Set AGENT_KEY_FILE to a protected file containing an agent key to also check discovery. The script accepts ADMIN_URL and MCP_URL overrides.
- The Docker health check tests liveness so an unpaired installation can start. Readiness on /readyz requires a paired, connected session. Inspect `docker compose logs --tail 100 whatsapp` or `journalctl --user -u whatsapp-mcp-hub`. Keep logs private.
- A disconnect can be transient. Check readiness again before relinking. App-state failures and undecryptable messages increment dashboard counters. Repeated integrity errors warrant a client update and comparison with the phone. Do not delete the databases or disable integrity checks. A successful reconnect cannot prove complete message history.
- If an agent key is lost, revoke and recreate that agent. To rotate the operator key, stop the service, move admin.key into protected storage outside the store, and start again. Browser sessions end at restart.
- For a stopped Compose service use `docker compose start`. To stop without losing data use `docker compose down`. Never add the volume removal flag unless permanently retiring this installation.

## Docker snapshots and upgrades

From the same checkout and Compose project, use these commands separately as needed.

```sh
scripts/compose.sh backup
scripts/compose.sh upgrade
scripts/compose.sh restore backups/snapshot-XXXXXXXX
```

Upgrade builds the checked-out revision first. It stops the existing container, backs up the whole volume, tags the old image locally and checks the archive before starting the new build. Failed container health checks trigger restoration. Verify WhatsApp readiness separately. Snapshots contain credentials, content and session keys. Copy them to protected storage. The checksums detect accidental corruption and do not authenticate the backup. Restore only trusted snapshots on a host retaining the tagged image.

Restore creates a new volume and a local compose.override.yaml pointing to it. It keeps both the previous volume and the failed state. Keep this override file with the checkout. The next scripted upgrade retains the volume and removes the old image pin. Rollback can lose newly received data or restore revoked credentials. Recheck permissions before restoring public ingress.

## Move from an earlier installation

1. Test a separate installation with a fresh store. Never run two processes against the same linked device or pair over an existing store.
2. Schedule a cutover. Stop ingress and the old daemon. Take an offline snapshot of the complete store, including any SQLite sidecars. Keep the previous binary, service configuration and agent keys protected.
3. Copy the closed store into the new private data directory before starting the new service. For native Linux use the directory documented above. For Compose initialise a fresh named volume with ownership matching container UID 10001. Do not include an old administrator key or external access tokens inadvertently.
4. If the daemon requires legacy archive adoption, independently confirm the owner first. With the service stopped use `bin/whatsapp-mcp -store DIRECTORY login -adopt-legacy-store` exactly once for that archive. Use a fresh store for a different account.
5. Check readiness, create new agents and test read-only access. Reconnect hosted clients and re-establish subscriptions. The prior URL-based credentials do not work on the managed endpoint. Switch routing only once the new integration works. Keep old observers paused.
6. On failure stop the replacement, restore the previous snapshot and routing, and check readiness. Never run both copies at once.

## Private HTTPS dashboard and connector migration

For an HTTPS proxy restricted to trusted devices, set `HUB_OPERATOR_ORIGIN` in the native service environment to its exact HTTPS origin, including the port if nonstandard. Keep it separate from `HUB_ORIGIN`. The proxy can preserve the original Host or rewrite it to the loopback destination. Forward the Origin and Authorization headers. Sign in once per browser tab. Opening the pairing page from the dashboard issues a separate five-minute pairing cookie. Return to the dashboard if it expires.

Native deployments migrating a URL-authenticated connector can temporarily set `HUB_LEGACY_URLS=true` when an operator has separately imported its hashed credential with the special legacy_url type. The exception only works on the configured agent hostname. It is off by default. Ordinary bearer and OAuth credentials cannot be used in a URL. Never share legacy links or record proxy request paths. Verify OAuth on a separate agent, revoke the temporary agent and remove the exception after transition.
