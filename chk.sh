DB=${DB:-$HOME/spike/signals-test-d076.db}
check() {
  row=$(sqlite3 "$DB" "SELECT a.attachment_url||'|'||a.attachment_name||'|'||s.id FROM signals s JOIN announcements a ON a.id=s.announcement_id WHERE a.company LIKE '$1%' AND s.flags='figure_not_in_text' LIMIT 1;")
  url=${row%%|*}; rest=${row#*|}; name=${rest%%|*}; sid=${rest##*|}
  [ -z "$url" ] && url="https://www.bseindia.com/xml-data/corpfiling/AttachLive/$name"
  echo "signal #$sid  $url"
  curl -s --http1.1 -A 'Mozilla/5.0' -H 'Referer: https://www.bseindia.com/' -o /tmp/f.pdf "$url"
  pdftotext -layout /tmp/f.pdf - | tr -d ',' > /tmp/f.txt
  sqlite3 "$DB" "SELECT fullkey, value FROM json_tree((SELECT extraction_json FROM signals WHERE id=$sid)) WHERE type IN ('real','integer');" | while IFS='|' read k v; do
    a=${v#-}; a=${a%.0}
    if grep -qF -- "$a" /tmp/f.txt; then echo "found    $k = $v"; else echo "MISSING  $k = $v"; fi
  done
}
