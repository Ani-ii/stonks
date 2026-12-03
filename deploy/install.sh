#!/usr/bin/env bash
# Install/enable the stonks systemd user units (D-085, D-086, D-089, D-095).
#
# Production runs ONLY on the Oracle VM (D-095). This script refuses to enable or restart services on any
# machine without the marker file ~/.stonks-prod, so the laptop can never become a second live copy
# (double Telegram alerts, double Gemini quota). The laptop deploys with deploy/deploy.sh instead.
#
#   bash ~/spike/deploy/install.sh            # build (needs Go) + install + enable everything
#   bash ~/spike/deploy/install.sh build      # only rebuild binaries (needs Go) and restart running services
#   bash ~/spike/deploy/install.sh units      # no build: install unit files from deploy/, enable everything,
#                                             # restart running services (used by deploy.sh on the VM)
#
# What gets enabled:
#   stonks-collector.service  polls NSE/BSE
#   stonks-runner.service     triage + Gemini analysis + alerts
#                             (alerts to Telegram since D-091; uses the Gemini free tier, at most 450 calls per 24 h)
#   stonks-bot.service        answers /open, /stats, /help in the configured Telegram chats (D-099)
#   stonks-evaluate.timer     09:00 and 23:45 IST: download prices, score signals, verdicts (Telegram since D-091)
#   stonks-digest.timer       23:55 IST: daily digest (Telegram since D-091)
#   stonks-status.timer       every 10 min: Telegram alert when the collector or one exchange is quiet (D-092, D-094)
#   stonks-housekeep.timer    03:30 IST: rotate ~/spike/*.log (10 MB, keep 8), delete PDF-text cache older than 30 days (D-093)
set -euo pipefail

SPIKE="$HOME/spike"
UNITS="$HOME/.config/systemd/user"
MODE="${1:-all}"
SERVICES=(stonks-collector.service stonks-runner.service stonks-bot.service)
TIMERS=(stonks-evaluate.timer stonks-digest.timer stonks-status.timer stonks-housekeep.timer)

if [[ ! -f "$HOME/.stonks-prod" ]]; then
	echo "refusing: ~/.stonks-prod is missing, so this is not the production machine (D-095)."
	echo "Production is the Oracle VM; deploy to it from the laptop with: bash ~/spike/deploy/deploy.sh"
	exit 3
fi

if [[ "$MODE" == "all" || "$MODE" == "build" ]]; then
	echo "== building binaries"
	cd "$SPIKE/collector"
	go vet ./...
	go test ./... >/dev/null
	for cmd in collector runner evaluate status api bot; do
		go build -o "$SPIKE/bin/$cmd" "./cmd/$cmd"
	done
	echo "   built: $(ls "$SPIKE/bin" | tr '\n' ' ')"
fi

restart_running() {
	for svc in "${SERVICES[@]}"; do
		if systemctl --user is-active --quiet "$svc"; then
			systemctl --user restart "$svc"
			echo "   restarted $svc"
		fi
	done
}

if [[ "$MODE" == "build" ]]; then
	restart_running
	exit 0
fi
[[ "$MODE" == "all" || "$MODE" == "units" ]] || { echo "unknown mode $MODE (use: build, units, or nothing)"; exit 2; }

[[ -f "$HOME/.stonks.env" ]] || { echo "missing ~/.stonks.env (needs GEMINI_API_KEY)"; exit 1; }
chmod 600 "$HOME/.stonks.env"

echo "== installing units"
mkdir -p "$UNITS"
cp "$SPIKE"/deploy/stonks-*.service "$SPIKE"/deploy/stonks-*.timer "$UNITS/"
systemctl --user daemon-reload
restart_running
systemctl --user enable --now "${SERVICES[@]}" "${TIMERS[@]}"

echo "== status"
systemctl --user --no-pager list-units 'stonks-*'
systemctl --user --no-pager list-timers 'stonks-*'
echo
echo "Logs: tail -f ~/spike/runner.log   ~/spike/bot.log   ~/spike/collector.log   ~/spike/evaluate.log   ~/spike/status.log"
echo "Health: ~/spike/bin/status -db ~/spike/collector.db"
