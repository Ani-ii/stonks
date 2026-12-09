#!/usr/bin/env bash
# Deploy from the laptop to the production VM (D-095). Run on the laptop:
#
#   bash ~/spike/deploy/deploy.sh             # test, build, copy, smoke-test, restart services on the VM
#   bash ~/spike/deploy/deploy.sh -n          # test + build + copy to bin.new and smoke-test only; no switch, no restart
#
# Steps: go vet + go test locally; cross-build static binaries for the VM's CPU (the 1 GB VM has no Go and
# should not compile); rsync binaries to ~/spike/bin.new and deploy/ to ~/spike/deploy; run each binary
# once (-h) on the VM; swap bin.new into bin (old binaries kept in bin.prev for rollback); then
# `install.sh units` on the VM, which refuses unless ~/.stonks-prod exists there.
#
# Rollback on the VM: mv ~/spike/bin ~/spike/bin.bad && mv ~/spike/bin.prev ~/spike/bin && bash ~/spike/deploy/install.sh units
#
# Rolling back to a binary from before D-104: binaries before D-104 do not know live_trades.kind and would
# settle open next-open trades (entry_price 0) as live ones, posting nonsense results. Stop the runner first
# and close them as not judged (they are then not counted):
#   systemctl --user stop stonks-runner
#   sqlite3 ~/spike/collector.db "UPDATE live_trades SET exit_reason='no_data', settled_ms=strftime('%s','now')*1000 WHERE kind='next_open' AND settled_ms IS NULL"
# then do the rollback above.
#
# HOST is an ssh alias (default stonks-vps, defined in ~/.ssh/config; the IP is not kept in the repo).
set -euo pipefail

HOST="${STONKS_HOST:-stonks-vps}"
SPIKE="$HOME/spike"
CMDS=(collector runner evaluate status api bot dataset)
DRY=""
[[ "${1:-}" == "-n" ]] && DRY=1

# The laptop must never be production at the same time (D-095).
if [[ -f "$HOME/.stonks-prod" ]]; then
	echo "refusing: this machine has ~/.stonks-prod; deploy.sh runs on the laptop, not on the VM"
	exit 3
fi
for u in stonks-collector.service stonks-runner.service stonks-bot.service; do
	if systemctl --user is-active --quiet "$u" 2>/dev/null; then
		echo "refusing: $u is running on this laptop. Production is the VM only (D-095)."
		exit 3
	fi
done

echo "== checking $HOST"
ssh -o BatchMode=yes "$HOST" 'test -f ~/.stonks-prod' || { echo "refusing: $HOST has no ~/.stonks-prod marker"; exit 3; }
case "$(ssh -o BatchMode=yes "$HOST" uname -m)" in
	x86_64) ARCH=amd64 ;;
	aarch64) ARCH=arm64 ;;
	*) echo "unknown VM architecture"; exit 1 ;;
esac

echo "== testing"
cd "$SPIKE/collector"
go vet ./...
go test ./... >/dev/null

OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT
echo "== building linux/$ARCH"
for c in "${CMDS[@]}"; do
	CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "-s -w" -o "$OUT/$c" "./cmd/$c"
done
git -C "$SPIKE" rev-parse --short HEAD >"$OUT/VERSION"
git -C "$SPIKE" diff --quiet HEAD || echo "+dirty" >>"$OUT/VERSION"

echo "== copying to $HOST"
rsync -a --delete "$OUT/" "$HOST:spike/bin.new/"
rsync -a --delete --exclude '*.log' "$SPIKE/deploy/" "$HOST:spike/deploy/"

echo "== smoke test on $HOST"
ssh -o BatchMode=yes "$HOST" 'set -e; cd ~/spike/bin.new; for c in '"${CMDS[*]}"'; do
	out=$(./$c -h 2>&1 || true); echo "$out" | grep -q -- "-db" || { echo "smoke test failed: $c"; exit 1; }; echo "   $c ok"; done
	command -v pdftotext >/dev/null || { echo "pdftotext missing"; exit 1; }'

if [[ -n "$DRY" ]]; then
	echo "dry run: binaries are in ~/spike/bin.new on $HOST; nothing switched or restarted"
	exit 0
fi

echo "== switching binaries and restarting on $HOST"
ssh -o BatchMode=yes "$HOST" 'set -e; cd ~/spike
	rm -rf bin.prev; [[ -d bin ]] && mv bin bin.prev; mv bin.new bin
	bash deploy/install.sh units >/dev/null
	sleep 5
	systemctl --user is-active --quiet stonks-collector stonks-runner stonks-bot || { systemctl --user --no-pager status stonks-collector stonks-runner stonks-bot | tail -20; exit 1; }
	echo "   running version $(cat bin/VERSION | tr "\n" " ")"
	~/spike/bin/status -db ~/spike/collector.db | head -8 || true'
