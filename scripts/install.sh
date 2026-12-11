#!/usr/bin/env bash
# Install an isolated user service. An existing installation is backed up first.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
bin="$HOME/.local/bin/whatsapp-mcp-hub"
data="$HOME/.local/share/whatsapp-mcp-hub"
unit=whatsapp-mcp-hub.service
units="$HOME/.config/systemd/user"
health_addr=${HUB_HEALTH_ADDR:-127.0.0.1:8780}
mkdir -p "$data" "$units" "$HOME/.local/bin" "$HOME/.config/whatsapp-mcp-hub"
make test build smoke
backup=$(mktemp -d "$HOME/.local/share/whatsapp-hub-backup-XXXXXXXX")
if [[ -f "$bin" ]]; then
  cp "$bin" "$backup/binary"
  if [[ -f "$units/$unit" ]]; then cp "$units/$unit" "$backup/unit"; fi
fi
restart=0
if systemctl --user is-active --quiet "$unit"; then
  systemctl --user stop "$unit"
  restart=1
fi
trap 'if [[ $restart == 1 ]]; then systemctl --user start "$unit"; fi' EXIT
cp -a "$data" "$backup/store"
echo "Snapshot saved to $backup"
install -m 755 bin/whatsapp-mcp "$bin.new"
mv "$bin.new" "$bin"
install -m 644 "deploy/$unit" "$units/$unit"
systemctl --user daemon-reload
restart=0
systemctl --user enable --now "$unit"
for _ in {1..30}; do
  if "$bin" healthcheck -live -addr "$health_addr" 2>/dev/null && systemctl --user is-active --quiet "$unit"; then
    echo "Private dashboard on http://$health_addr"
    exit 0
  fi
  sleep 1
done
echo "Health check failed at $health_addr. Check the service and HUB_HEALTH_ADDR. See docs/operations.md for restore steps. Snapshot $backup" >&2
exit 1
