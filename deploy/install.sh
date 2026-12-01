#!/usr/bin/env bash
# Build the binaries and install/enable the stonks systemd user units (D-085, D-086, D-089).
#
#   bash ~/spike/deploy/install.sh            # build + install + enable everything
#   bash ~/spike/deploy/install.sh build      # only rebuild binaries and restart running services
#
# What gets enabled:
#   stonks-collector.service  polls NSE/BSE (already running since 30 Nov)
#   stonks-runner.service     triage + Gemini analysis + alerts
#                             (alerts to Telegram since D-091; uses the Gemini free tier, at most 450 calls per 24 h)
#   stonks-evaluate.timer     09:00 and 23:45 IST: download prices, score signals, verdicts (Telegram since D-091)
#   stonks-digest.timer       23:55 IST: daily digest (Telegram since D-091)
#   stonks-status.timer       every 10 min: Telegram alert when the collector is quiet or had a gap (D-092)
#   stonks-housekeep.timer    03:30 IST: rotate ~/spike/*.log (10 MB, keep 8), delete PDF-text cache older than 30 days (D-093)
set -euo pipefail

SPIKE="$HOME/spike"
UNITS="$HOME/.config/systemd/user"

echo "== building binaries"
cd "$SPIKE/collector"
go vet ./...
go test ./... >/dev/null
for cmd in collector runner evaluate status api; do
	go build -o "$SPIKE/bin/$cmd" "./cmd/$cmd"
done
echo "   built: $(ls "$SPIKE/bin" | tr '\n' ' ')"

if [[ "${1:-}" == "build" ]]; then
	for svc in stonks-collector stonks-runner; do
		if systemctl --user is-active --quiet "$svc"; then
			systemctl --user restart "$svc"
			echo "   restarted $svc"
		fi
	done
	exit 0
fi

[[ -f "$HOME/.stonks.env" ]] || { echo "missing ~/.stonks.env (needs GEMINI_API_KEY)"; exit 1; }
chmod 600 "$HOME/.stonks.env"

echo "== installing units"
mkdir -p "$UNITS"
cp "$SPIKE"/deploy/stonks-*.service "$SPIKE"/deploy/stonks-*.timer "$UNITS/"
systemctl --user daemon-reload
systemctl --user enable --now stonks-collector.service stonks-runner.service stonks-evaluate.timer stonks-digest.timer stonks-status.timer stonks-housekeep.timer
systemctl --user restart stonks-collector.service

echo "== status"
systemctl --user --no-pager list-units 'stonks-*'
systemctl --user --no-pager list-timers 'stonks-*'
echo
echo "Logs: tail -f ~/spike/runner.log   ~/spike/collector.log   ~/spike/evaluate.log   ~/spike/status.log"
echo "Health: ~/spike/bin/status -db ~/spike/collector.db"
