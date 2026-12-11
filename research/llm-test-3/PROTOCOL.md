# Smarter LLM + more data: protocol

Status: APPROVED by the owner on 11 Dec 2026, now frozen together with `RATING.md`. Nothing had been rated for this test.
Items marked **[proposed]** were not in the owner's plan; they fill a gap in it or change a detail, with the reason, and were approved with this file. The rest is the owner's rule.

## Question
Can we send very few alerts, only the best ones, and know how often they are really right?

| Arm | Rater | Sees |
|---|---|---|
| A | Gemini 3.5 Flash-Lite, the signal stored in the DB | filing text |
| B | Claude Opus 5.5 | filing text only |
| C | Claude Opus 5.5 | filing text + context pack |

B against A shows what the smarter model adds. C against B shows what the extra data adds.

## What was known before writing this
- Looked at for this test: counts, categories, signal directions, and which sources exist. No returns.
- Not blind: in an earlier test Opus rated 240 filings of 1-9 Dec, with a rank correlation of +0.15 against +0.07 for Gemini
  (`../FINDINGS.md`, section 4). On 11 Dec the setup session also saw single outcomes: about 22 labels of 8 Dec, and paper trades and
  scorecard lines of 9-11 Dec. The rating sessions see none of this.
- Opus 5.5's stated knowledge ends in June 2026, before every filing used here.

## Filings
Eligible, the same for all arms:
- a Gemini signal made within 30 minutes of publication, not picked up after a restart;
- at least 200 characters of attachment text (the text Gemini got, same 40,000-character limit, checked by its stored hash);
- an Upstox instrument;
- **[proposed]** one filing per company and entry session, the earliest. Others would be the same trade counted twice.

About 100 to 140 filings per full session qualify.

| Set | Filings | Use |
|---|---|---|
| Development | all eligible, published up to 9 Dec 2026 (about 450) | calibration, choice of context groups |
| Final | random sample, published after this protocol is approved | the only verdict |

- **[proposed]** The owner's plan starts the final set after 9 Dec. Starting after approval drops 10 and 11 Dec, because some of their
  outcomes were already seen.
- **[proposed] Size: 65 filings per entry session, drawn at random with seed 1, for 36 sessions: about 2,340.** The top 5% is then about 117
  trades. At least 2,000 rated filings are needed for 100 selected trades. From 14 Dec this takes until about the first days of
  February 2027, depending on holidays.
- Before any outcome is opened, the selected trades are counted for B and for C. With fewer than 100 trades or 30 trading days, sessions are
  added in the same way until both are reached. The bar is not lowered.

## Outcome
- The label the app already stores (`ml_rows`, D-105): entry at the first 5-minute candle after the signal in market hours before 15:15,
  otherwise the next session's open; target +2.5%, stop -1.5%, else the close; costs 0.3%.
- "In profit" means the long trade's net result is above zero. Excess return = stock minus Nifty 50 from entry to the close.
- All arms use the same entry. Opus would answer later than Gemini. Its measured time is reported, and Test 1 shows what a delay costs.
- Filings without a final label are left out and counted.

## Rating
The instructions are in `RATING.md`. They are the same for B and C and are frozen with this file. Each filing gets: expected excess return, probability
of profit, main reason, strongest counter-argument, already known or not, and "cannot judge" with what is missing.

- **[proposed] One filing per batch file and per session.** In a longer batch, a later filing can show how an earlier stock or the
  market moved, which gives answers away. Arm C's history of similar filings would do so directly.
- Batch numbers are random, so they say nothing about date, signal or outcome.
- Fixed: model `claude-opus-5-5`, effort `high`, no fallback model. An answer is never rated again. Only a technical failure (limit, network, invalid
  JSON) is repeated. A filing that fails three times counts as "cannot judge".
- B and C run in separate sessions. No paid API.

### Files
- `~/ratings/b/` and `~/ratings/c/` hold only `RATING.md` and `batch_0001.txt`, `batch_0002.txt`, ... Answers go to `~/ratings/out-b/` and `out-c/`.
- The outcomes and the list that links IDs to signals stay in `~/spike/research-data/llm-test-3/`. They are never printed before the lock.
- Leak check before rating: no outcome, signal, Gemini answer or DB id in any batch file, and no context item public after the filing.

### Command
Run in a normal terminal, for arm B (for arm C change the first line to `ARM=c`). It can be stopped and started again: finished files are skipped.

```bash
ARM=b
cd ~/ratings/$ARM && mkdir -p ../out-$ARM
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
```

Checked on 11 Dec with Claude Code 2.1.345 and an invented filing: a `CLAUDE.md` planted in the folder was not seen, the only tool was the one that returns the
JSON, and no memory or project details were visible. Claude Code still shows the session the account's email, the folder path and today's date. None of them
tells it an outcome. The login is the owner's Claude plan; no API key is set.

## Context pack (arm C)
Every item carries the time it became public. Anything after the filing time is left out. What is missing is written as "not available" and
never filled from today's data. NSE's daily files give a date but no time, so they count as public from the next morning.

| Group | Contents | Source | Covers the development set? |
|---|---|---|---|
| 1. Size | market value, median daily turnover | NSE daily files; price files | Market value for stocks on NSE (727 of 920 signals with text). Turnover for all |
| 2. Results, last 8 quarters | revenue, profit, dates | Only filings our app read since 30 Nov (30 results filings). No free source with publication times verified | **No** |
| 3. Price before the filing | 1, 5, 20 sessions; distance from 20-session high and low; normal daily swing; today until the filing | price files; Upstox 1-minute candles | Yes |
| 4. Already known? | same news earlier on the other exchange; similar filings in the last 30 days; move and volume in the hour before | our DB; NSE daily files; Upstox | Yes; exact times only since 30 Nov |
| 5. Can spoil it | coming board meetings and ex-dates; recent stake-sale filings; trading at a circuit limit | NSE daily files; our DB; price files | Partly. Pledges, surveillance lists and block deals: no source verified |
| 6. Other news, 7 days | the company's other filings | our DB; NSE daily files | Yes for filings. **No for press headlines** |
| 7. Market today | Nifty 50 today until the filing, and over 5 sessions; India VIX at the last close | Upstox; NSE index files | Yes |
| 8. Last 10 similar filings | date, type, and the stock's excess return in the session after each | NSE daily files since 2020; price files | Yes for stocks on NSE. 458 of 479 companies have 10 or more filings of any kind in the last year |

- 15 of the last 250 NSE daily files cannot be read; none of them is a trading day in the index files, so no session is missing.
- In group 8 a past return is shown only if that session had closed before the filing.
- The pack has the same layout for every filing, so a gap looks the same everywhere.

**[proposed] Press headlines stay out of this test.** The plan keeps only groups that help on the development set, and no headlines were collected then,
so they cannot be tested. A collector would serve a later test. It is possible: on 11 Dec the public RSS feeds of Economic Times, Mint,
BusinessLine, Business Standard and CNBC-TV18 gave a publication time on every item, 35 to 200 items each. Their terms of use have not been checked. Proposal if wanted:
a separate program with its own database and timer, every 10 minutes, outside the alert path. It would store the feed's time and our first sight, and use a
headline only if both are before the filing.

## Order of work
1. Export the development set. Pilot: 20 development filings in arm C, only to measure tokens, time and use of the plan's limits.
2. Rate the development set with B and C. Commit the ratings locally (lock), then open its outcomes.
3. Calibrate, choose the context groups, work out the break-even. Commit everything: frozen.
4. Export and rate the final set with B and with the frozen C. Commit the ratings locally (lock).
5. Count the selected trades, then open the final outcomes once.

### Calibration
- Per arm: a logistic regression of "in profit" on the logit of the stated probability (limited to 1-99%), on the development set. Two numbers per arm, then frozen.
- If the slope is zero or negative, that arm's probabilities say nothing. This is reported, and the order of the stated probabilities is kept for the final test.
- Reported: Brier score against always stating the base rate, and stated against real win rate in 10-point bands.

### Choice of context groups
- On 200 random development filings, arm C is rated again with one group left out each time. Groups 1, 3, 4, 5, 6, 7 and 8; group 2 is out because it has almost no data.
- A group stays if the Brier score gets worse without it, on average. The t-value is shown.
- This is a weak test: 200 filings over about 6 sessions cannot separate small effects, and some groups will be kept or dropped by luck. The final test judges the
  resulting pack as a whole.

### Break-even
Break-even win rate = average loss / (average win + average loss), both after costs, over all development trades, including exits at the close. With only target and stop it
is 1.8 / (2.2 + 1.8) = 45%.

## Verdict
**Best signals: the top 5% of rated filings by calibrated probability, for each arm.** Filings marked "cannot judge" are never selected but count in the 5%. Ties: higher expected
excess return, then a fixed random order.

Arm A has no probability. **[proposed]** Its order is UP before neutral before DOWN, then materiality, then confidence, then the same random order. It selects
the same share. The app's real alert rule (UP, medium or high, confidence 0.5 or more) is shown beside it.

An arm (B or C) passes if its selected trades have all of these:
- at least 100 trades over at least 30 trading days;
- a positive average net return, t above 2 clustered by entry day;
- a positive average in the first and in the second half of the days;
- a better average than arm A's selection.

How hard this is: with wins of 2.2% and losses of 1.8%, 117 trades have a standard error of about 0.18%. The average must be about +0.37% per trade, a win rate near 54%.
A smaller real edge would probably be missed.

### Also reported, whatever it shows
- Top 1%, top 10%, and every probability band, including 90% and above, with the number of trades in each.
- The top 5% using the cut-off from the development set, which is how it would work live.
- B minus A and C minus B: net return of the selection and Brier score over all filings, with t-values by day.
- "Cannot judge" and "already known" answers against outcomes. Number of tests made.

B and C are two attempts, so one of them passing by luck is more likely than for a single test. If only one passes, this is said next to the result.

### Does the model remember companies?
100 random final filings are rated once more in arm B's way with names, symbols, codes, people and links removed, plus one question: which company is this? Reported: how many it
names correctly. A company can also be recognised from the text itself, so a right answer is a warning, not proof.

## Work and cost
| Ratings | About |
|---|---|
| Development, B and C | 900 |
| Context groups, 7 x 200 | 1,400 |
| Final, B and C | 4,680 |
| Names removed | 100 |
| **Total** | **7,100** |

- **The owner's plan is Claude Pro. Whether 7,100 Opus ratings fit its limits is unknown.** The pilot measures it. If they do not fit in reasonable time, the choice goes back
  to the owner before any development outcome is opened. The rating effort is not changed halfway.
- At the end: the monthly API cost and added delay of running the winner live, from the measured tokens and times and the published prices. Test 1's delay figures are used here.

## Limits known now
- About 36 sessions are one stretch of market.
- Only filings that pass the app's filter and have text are tested. Results season is mostly outside the period until mid-January, so results filings will be few at first.
- A pass leads to paper trading only. No rule changes after outcomes are opened.
