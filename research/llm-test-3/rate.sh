#!/usr/bin/env bash
# Rate one folder of batch files with Claude Opus 5.5 in isolated sessions (the command of PROTOCOL.md).
# Run in a normal terminal, never from a Claude session:   bash ~/spike/research/llm-test-3/rate.sh pilot
# Stop with Ctrl+C and start again at any time: finished files are skipped.
ARM=${1:?pilot, b or c}
cd ~/ratings/"$ARM" && mkdir -p ../out-"$ARM" || exit 1
SCHEMA='{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"},"expected_excess_pct":{"type":"number"},"prob_profit":{"type":"integer","minimum":0,"maximum":100},"main_reason":{"type":"string"},"counter_argument":{"type":"string"},"already_known":{"type":"string","enum":["yes","no","unclear"]},"cannot_judge":{"type":"boolean"},"missing":{"type":"string"}},"required":["id","expected_excess_pct","prob_profit","main_reason","counter_argument","already_known","cannot_judge","missing"]}'
for f in batch_*.txt; do
  o=../out-$ARM/${f%.txt}.json
  [ -s "$o" ] && continue
  env -u ANTHROPIC_API_KEY -u ANTHROPIC_AUTH_TOKEN CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 \
    claude -p --model claude-opus-5-5 --effort high --safe-mode --restricted --strict-mcp-config --setting-sources "" \
    --tools "" --disable-slash-commands --no-chrome --no-session-persistence --system-prompt-file RATING.md \
    --json-schema "$SCHEMA" --output-format json < "$f" > "$o.tmp"
  if grep -q '"is_error":false' "$o.tmp" && grep -q '"structured_output":{' "$o.tmp"; then mv "$o.tmp" "$o"; else echo "stopped at $f"; break; fi
done
echo "done: $(ls ../out-$ARM/*.json 2>/dev/null | wc -l) of $(ls batch_*.txt | wc -l)"
