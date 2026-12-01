#!/usr/bin/env bash
# Telegram setup helper (section 8 D). Never prints the bot token; the token never appears in a
# command line (curl reads the URL from stdin), so it is not visible in `ps` either.
#
#   bash ~/spike/deploy/telegram.sh check    # token valid? prints the bot's @username only
#   bash ~/spike/deploy/telegram.sh chatid   # after you /start the bot: writes TELEGRAM_CHAT_ID to ~/.stonks.env
#   bash ~/spike/deploy/telegram.sh test     # sends one test message to the chat
#   bash ~/spike/deploy/telegram.sh enable   # switches runner + evaluate/digest units from print to telegram
set -euo pipefail
ENV="$HOME/.stonks.env"
SPIKE="$HOME/spike"

[[ -f "$ENV" ]] || { echo "missing $ENV"; exit 1; }
chmod 600 "$ENV"
# shellcheck disable=SC1090
source "$ENV"
[[ -n "${TELEGRAM_BOT_TOKEN:-}" ]] || { echo "TELEGRAM_BOT_TOKEN is not set in $ENV"; exit 1; }

# api METHOD [JSON]: calls the Bot API; the URL (with the token) goes to curl on stdin.
api() {
	local method=$1 body=${2:-}
	if [[ -n "$body" ]]; then
		printf 'url = "https://api.telegram.org/bot%s/%s"\nheader = "Content-Type: application/json"\ndata = %s\n' \
			"$TELEGRAM_BOT_TOKEN" "$method" "$(python3 -I -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$body")" |
			curl -sS --max-time 20 --config -
	else
		printf 'url = "https://api.telegram.org/bot%s/%s"\n' "$TELEGRAM_BOT_TOKEN" "$method" | curl -sS --max-time 20 --config -
	fi
}

case "${1:-}" in
check)
	api getMe | python3 -I -c '
import json,sys
r=json.load(sys.stdin)
if not r.get("ok"): sys.exit("token rejected: %s" % r.get("description"))
print("token OK, bot @%s" % r["result"].get("username"))'
	;;
chatid)
	id=$(api getUpdates | python3 -I -c '
import json,sys
r=json.load(sys.stdin)
if not r.get("ok"): sys.exit("getUpdates failed: %s" % r.get("description"))
ids={}
for u in r["result"]:
    m=u.get("message") or u.get("my_chat_member") or {}
    c=m.get("chat") or {}
    if c.get("type")=="private": ids[c["id"]]=c.get("first_name","")
if len(ids)!=1: sys.exit("found %d private chats; send /start to the bot from your account and retry" % len(ids))
print(next(iter(ids)))')
	tmp=$(mktemp "$ENV.XXXX")
	grep -vE '^(export )?TELEGRAM_CHAT_ID=' "$ENV" >"$tmp" || true
	echo "export TELEGRAM_CHAT_ID=$id" >>"$tmp"
	chmod 600 "$tmp" && mv "$tmp" "$ENV"
	echo "TELEGRAM_CHAT_ID written to $ENV"
	;;
test)
	[[ -n "${TELEGRAM_CHAT_ID:-}" ]] || { echo "run chatid first"; exit 1; }
	api sendMessage "{\"chat_id\": \"$TELEGRAM_CHAT_ID\", \"text\": \"stonks: Telegram test message\"}" | python3 -I -c '
import json,sys
r=json.load(sys.stdin)
print("sent" if r.get("ok") else "failed: %s" % r.get("description"))'
	;;
enable)
	[[ -n "${TELEGRAM_CHAT_ID:-}" ]] || { echo "run chatid first"; exit 1; }
	sed -i 's/-notify print/-notify telegram/' "$SPIKE"/deploy/stonks-runner.service "$SPIKE"/deploy/stonks-evaluate.service "$SPIKE"/deploy/stonks-digest.service
	bash "$SPIKE/deploy/install.sh"
	systemctl --user restart stonks-runner.service  # enable --now does not restart a running unit
	;;
*)
	sed -n '2,8p' "$0"; exit 1
	;;
esac
