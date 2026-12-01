#!/usr/bin/env bash
# Daily housekeeping (D-093), run by stonks-housekeep.timer. No root needed.
#   1. Rotate ~/spike/*.log with logrotate (own state file): rotate at 10 MB, keep 8 gzipped copies.
#      copytruncate is safe because every unit writes with StandardOutput=append: (O_APPEND).
#   2. Delete extracted-PDF-text cache files older than CACHE_DAYS (default 30). The cache only saves
#      re-downloads; a deleted file is fetched again if ever needed.
# The database is never pruned: old filings and outcomes are the training data (DECISIONS.md section 8 F).
#
#   bash ~/spike/deploy/housekeep.sh          # run now
#   bash ~/spike/deploy/housekeep.sh -n       # dry run: show what would happen, change nothing
set -euo pipefail
SPIKE="${SPIKE:-$HOME/spike}"
CACHE="${CACHE:-$HOME/.cache/stonks-attach}"
CACHE_DAYS="${CACHE_DAYS:-30}"
DRY=""
[[ "${1:-}" == "-n" ]] && DRY=1

conf=$(mktemp)
trap 'rm -f "$conf"' EXIT
cat >"$conf" <<EOF
$SPIKE/*.log {
	size 10M
	rotate 8
	compress
	delaycompress
	copytruncate
	missingok
	notifempty
}
EOF

echo "== $(date '+%F %T %Z') housekeep${DRY:+ (dry run)}"
if [[ -n "$DRY" ]]; then
	logrotate -d -s "$SPIKE/.logrotate.state" "$conf" 2>&1 | grep -E 'considering|needs|does not need|rotating' || true
else
	logrotate -s "$SPIKE/.logrotate.state" "$conf"
fi

if [[ -d "$CACHE" ]]; then
	n=$(find "$CACHE" -type f -name '*.txt' -mtime +"$CACHE_DAYS" | wc -l)
	if [[ -n "$DRY" ]]; then
		echo "cache: would delete $n files older than $CACHE_DAYS days"
	else
		find "$CACHE" -type f -name '*.txt' -mtime +"$CACHE_DAYS" -delete
		echo "cache: deleted $n files older than $CACHE_DAYS days; $(du -sh "$CACHE" | cut -f1) left"
	fi
fi
