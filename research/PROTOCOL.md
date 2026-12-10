# Protocol, fixed before any result was looked at (11 Dec 2026)

Question: can we make money after costs with (1) a gradient-boosted tree model on price history, (2) the same plus
filings / the LLM's signals, (3) a smarter LLM, (4) another simple idea?

## Data
- NSE `sec_bhavdata_full` (open, high, low, close, turnover, trades, delivery), index closes, and the daily `PR`
  bundle (company announcements, corporate actions, market cap), Jan 2020 to 10 Dec 2026. Every stock that traded on
  a day is in that day's file, so stocks that were later delisted are included.
- A read-only copy of the live DB (11 Dec 2026) for the Gemini signals and their Upstox labels.

## Timing
- Features use data up to the close of day D. Announcements in the file of day D count as known after D.
  Entry is at the OPEN of D+1, never earlier.

## Universe on day D
- Series EQ, price >= Rs 20, median daily turnover of the last 20 sessions >= Rs 2 crore, at least 60 sessions of history.

## Targets
- T1 intraday: open to close of D+1. T5: open D+1 to open D+6. T20: open D+1 to open D+21.
  Adjusted for splits and bonuses; dividends ignored (slightly against us).

## Split by date
- Train / tune: 2020 to 2023. Validation (choose settings, choose between variants): 2024.
- TEST: 2 Jan 2025 to 10 Dec 2026. Walk-forward inside the test: the model is refitted every quarter on all data
  whose target was already known. Settings are frozen before the test is opened.

## Costs, round trip
- Delivery (T5, T20): 0.25% taxes and charges + slippage 0.10% per side = 0.45%.
- Intraday (T1): 0.10% charges + slippage 0.10% per side = 0.30% (the same as the app uses).
- Every result also states the break-even cost. Short selling is only possible intraday (cash market).

## Comparisons
- Nifty 50, equal weight of the universe, random picks, and simple rules: momentum (12-1 months),
  5-day reversal, low volatility, and filings rules (buy after results with a strong reaction).

## What counts as "profitable"
- Net of costs, in the TEST period: positive average AND better than the equal-weight universe, with a t-statistic
  above 2 on daily (or non-overlapping) portfolio returns, and positive in both 2025 and 2026.
- The number of variants tried is reported. Anything less is reported as "not shown".

## Smarter LLM test (fixed before the ratings were made)
- 240 filings of 1-9 Dec 2026 with a known outcome: every Gemini UP/DOWN or medium/high signal with text (106), plus
  random low-materiality neutral ones. Rated by Claude (Opus 5.5, through this Claude Code session, no paid API)
  from the filing text and the pre-filing price moves only. Outcomes and Gemini's answers are hidden. The filings are
  later than the model's training data.
- The rating is the expected excess return over Nifty from entry to that session's close, as a score from -100 to 100.
- Main measure: rank correlation of the score with the excess return, averaged over days. Second: net result of the
  app's long trade for scores of 30 or more, against Gemini's UP signals on the same 240 filings.
- Six sessions only: this can show a big difference between models, not a small edge.

## Frozen before the test was opened (after validation on 2024; 108 model variants were compared there)
Tree settings "grid1" (300 trees, 31 leaves, at least 1,000 rows per leaf, rate 0.05, half of the features and rows per tree,
seed 1), refitted every quarter. One configuration per idea:
- P1 (main): 5 sessions, price features only, buy the 20 best, median turnover >= Rs 10 crore.
- P2: as P1 with the filing features added. Does knowing the filings help?
- P3: intraday SHORT, price + filing features, the 20 worst, turnover >= Rs 50 crore, sell at the open, cover at the close.
- P4: intraday long, price + filing features, the 20 best, turnover >= Rs 10 crore.
- P5: 20 sessions, price features only, the 20 best, turnover >= Rs 10 crore.
- B1: simple rule, 12-1 month momentum, 20 sessions, top 20, turnover >= Rs 10 crore. Plus the other rules and random picks.
Judged by the rule above ("What counts as profitable"), at the stated costs. Also reported, not used to choose: seeds 2 and 3,
other cost levels, drawdown, results by quarter, the same rules for every kind of filing.
