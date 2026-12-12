<img src="internal/hub/web/icon.svg" width="64" height="64" alt="">

# WhatsApp MCP

Run one WhatsApp linked device for multiple agents. The Go binary includes a message cache, an authenticated MCP endpoint, signed event notifications and a private browser dashboard. Each agent has its own credentials, chat access and sending permissions.

This is an unofficial linked-device client using [whatsmeow](https://github.com/tulir/whatsmeow). Account restrictions, incomplete history and changes to WhatsApp's protocol are possible. Keep an independent copy of anything important. Use it only with an account you control and consider what you share with each agent provider.

## Start with Docker Compose

Install Docker Engine with Compose v2 or newer. Run the following on a machine that can stay online.

```sh
git clone https://github.com/MaxTheTurtle0/whatsapp-mcp.git
cd whatsapp-mcp
docker compose up -d --build --wait
docker compose exec whatsapp cat store/admin.key
```

1. Open [the private dashboard](http://127.0.0.1:8780) on the host. For a remote server, run `ssh -N -L 8780:127.0.0.1:8780 user@server` on your laptop first. Treat the displayed administrator key like a password.
2. Sign in, choose **Link phone** and scan the QR code in WhatsApp under **Settings → Linked devices → Link a device**. The pairing page also offers a phone code.
3. Choose **Add agent**. Start with Reader. Restrict access to specific chats if appropriate. Copy the key once into your client's credential storage.
4. Configure a Streamable HTTP MCP client with `http://127.0.0.1:8781/mcp` and an `Authorization: Bearer <agent-key>` header. Run `scripts/verify.sh` after linking. Before linking, use `scripts/verify.sh --unpaired`.

Both ports bind to the host's loopback interface. For a hosted client, route only **8781** through an HTTPS proxy or tunnel. Keep **8780** private. Local clients do not need a domain, Cloudflare or Tailscale.

| Guide | What it covers |
| --- | --- |
| [ChatGPT and Dot](docs/dot.md) | OAuth, event subscriptions, read-only testing and avoiding duplicate replies |
| [Other agents](docs/agents.md) | Bearer keys, Grok, cursors, media, receipts and retries |
| [Operations](docs/operations.md) | Linux service, configuration, migration, backups, rollback and health checks |
| [Development](CONTRIBUTING.md) | Local validation, architecture and upstream updates |

## What an agent can do

| Access | Permissions |
| --- | --- |
| Reader | Status, messages, live inbox, contact and chat lookup, context, attachment downloads and send status |
| Messenger | Reader tools plus text, files, replies, reactions and marking chats read when writes are enabled |
| Admin | Messenger tools plus editing, deletion and individual read receipts for unrestricted agents |

Only the dashboard operator can manage credentials and pairing. A blank chat list grants account-wide access. A restricted agent must name one allowed chat for each search, wait or subscription. Account-wide chat lists, contact search, unscoped context and admin mutations are disabled for restricted agents. Events and writes are separate switches. Disabling events clears that agent's subscriptions. Re-enable and subscribe again to resume. Revocation does not recall a message already in flight.

## Data and defaults

The Docker volume contains the WhatsApp session, message database, downloaded files, subscription secrets, agent credential hashes and administrator key. Use encrypted storage and protect backups. A provider with read access can receive private messages. The activity log records operator and authenticated agent activity, outcome and duration without message bodies or tool arguments. Diagnostics count app-state sync and decryption errors.

Full-history requests, public ingress and automatic attachment archiving are off by default. Recent history still syncs. Cached messages and downloaded media persist until you configure expiry. Deletion in WhatsApp can leave a local copy. Managed reads hide messages deleted for this account and withhold revoked bodies. Quotes resolve against current visible records where available. See [retention and limitations](docs/operations.md).

## Credits

Derived from [Sealjay/mcp-whatsapp](https://github.com/Sealjay/mcp-whatsapp) and the [MaxTheTurtle0 fork](https://github.com/MaxTheTurtle0/mcp-whatsapp). Original copyright notices are preserved in the [MIT licence](LICENSE). No Git submodule, browser profile or shared WhatsApp account is required.
