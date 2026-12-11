# Can we make a profit? Research findings (11 Dec 2026)

**Answer: not shown. No idea passed the test fixed beforehand. Nothing here justifies trading real money yet.**
One idea (a tree model on price history, held 5 to 20 days) is promising enough to paper trade. One result is useful for the
app now: order-win filings were, on average, followed by falls.

The rules were written before the results (`PROTOCOL.md`): after costs, positive with t > 2, better than the average
stock, and positive in both 2025 and 2026. (t measures how far a result is from luck; about 2 is the usual minimum.)

## Results on the test period (2 Jan 2025 to 10 Dec 2026)
Trained only on earlier data, refitted each quarter, entry at the next day's open, 20 stocks a day.
"Market" = the average stock in the universe over the same days, without costs.

| Idea | Net per trade | t | Net minus market | t | 2025 / 2026 net | Passed? |
|---|---|---|---|---|---|---|
| P1 price model, hold 5 days (main) | +0.39% | 1.3 | +0.29% | 1.9 | +0.22 / +0.58 | No |
| P2 price + filing types, hold 5 days | +0.38% | 1.2 | +0.28% | 1.7 | +0.13 / +0.66 | No |
| P3 intraday short | +0.13% | 2.0 | +0.04% | 1.0 | +0.13 / +0.12 | No |
| P4 intraday long | -0.19% | -3.2 | -0.06% | -1.9 | -0.19 / -0.20 | No, loses |
| P5 price model, hold 20 days | +1.59% | 1.5 | +1.07% | 1.8 | +0.61 / +2.75 | No |
| Simple 12-month momentum, 20 days | +0.69% | 0.6 | +0.16% | 0.3 | -0.41 / +1.99 | No |
| Random picks, 5 days | -0.41% | -1.6 | -0.51% | -10 | -0.58 / -0.22 | No |

Costs per round trip: 0.45% delivery, 0.30% intraday. Nifty 50 over the period: +10.5% in 2025, -1.6% in 2026 to 10 Dec.

## 1. Tree model on price history: promising, not proven
- The ranking is real: rank correlation with 5-day returns 0.075 (t 10.5). Turning it into money after costs is the problem.
- For: positive in both test years; three random seeds gave +0.39, +0.49 and +0.51% net; the same settings on Jul 2021 to
  Dec 2023 gave +0.23% over the market (t 2.2). It beat every simple rule tested at 5 days.
- Against: it fails our own bar (t 1.3). The largest fall was 26% of the capital, for about +37% in total (simple sum,
  before income tax). The first half of 2025 and the current quarter are behind the market.
- It is fragile. Trading at the day's average price instead of the open cuts the edge over the market from +0.29% to +0.20%
  (t 1.3). Counting every unexplained overnight crash as a loss gives +0.25% (t 1.7), both together +0.12% (t 0.8).
  It breaks even at a cost of 0.84%.
- Charging costs only when a holding changes (cheaper in practice) lifts the lead over the market to +0.38% (t 2.5), but the
  net return itself still has only t 1.6.
- Adding filing types did not help (P2 is no better than P1).

## 2. Intraday: the open is a bad time to buy
- In the test period the average stock gained about 0.17% overnight and lost about 0.15% from open to close. The pattern was the same
  and stronger in 2020 to 2024 (about +0.35% and -0.2%). The app's long trades that enter at the open start against this.
- P3 only collects this general fall: it is no better than shorting every liquid stock. Sold at the day's average price
  instead of the exact open, it loses (-0.08%, t -3.2). Not tradable on this evidence.

## 3. LLM signals plus machine learning: too early, and no sign of an edge yet
- Only 727 labelled signals from 6 sessions. Leaving one day out: price only -0.02, LLM only -0.10, both -0.05 rank
  correlation. All are zero or worse. This is an anecdote, not a verdict.
- The present Gemini UP signals: +0.02% net per app long trade (83 signals), so about break-even.

## 4. A smarter LLM: an encouraging hint from 6 days
240 filings of 1 to 9 Dec, rated blind by Claude Opus 5.5 from the same text, outcomes hidden.

| | Rank correlation with the excess return | Chance of this by luck |
|---|---|---|
| Claude | +0.15 | 2% |
| Gemini Flash-Lite | +0.07 | 28% |

- The cut-off fixed beforehand (score 30+) chose only 4 filings: +1.20% net, too few to mean anything.
- With a cut-off of 10, picked afterwards: 25 trades, +0.68% net each. This must be confirmed on new filings.
- The difference between the two models was not itself tested for significance. The sample was chosen to include every
  strong Gemini signal, so it is not a normal mix of filings.
- Published work also finds that larger models predict returns better, and that costs eat much of it [1].

## 5. Filing types: useful for the app
Average return against the market, entry at the next open, before costs:

| Filing | Same day, 2020-23 | 2024 | 2025-26 | 5 days, 2025-26 |
|---|---|---|---|---|
| Order win | -0.29% (t -3.3) | -0.07% (t -0.6) | **-0.34% (t -5.9)** | -0.48% (t -2.7) |
| Order win, stock already up strongly | -0.43% (t -2.8) | -0.18% (t -0.9) | -0.38% (t -3.2) | **-1.02% (t -4.0)** |
| Outcome of board meeting | -0.29% (t -4.4) | -0.25% (t -3.0) | -0.17% (t -3.3) | -0.51% (t -4.2) |
| Press release | -0.07% (t -2.4) | -0.15% (t -2.7) | -0.09% (t -2.5) | -0.41% (t -5.6) |
| Results, strong reaction + high turnover | +0.18% (t 1.1) | -0.21% (t -1.3) | +0.13% (t 1.2) | +0.28% (t 1.2) |

- Good news is usually in the price by the next open. Buying order wins then has been a losing habit.
- About 30 filing groups at three holding periods were checked, so some large t-values are expected by luck. Order wins and
  board outcomes are the most believable, because the sign is the same in all three periods.
- This covers entry at the next open only. It says nothing about entering minutes after a filing in market hours. In our
  6 live days, 22 UP order signals (all entry times mixed) made +0.56% net each: too few to overrule or confirm this.

## What I recommend
1. **No real money** on any of this.
2. Paper trade P1 (5 days) and P5 (20 days) unchanged for at least 6 months. Nothing to buy: the NSE files are free.
3. Confirm the smarter-LLM hint: rate about 1,000 new filings blind, cut-off 10 fixed now. Production use would cost money.
4. App: consider not alerting UP on order wins when entry is the next open, after checking our own signals once there are
   100+ scored ones. No threshold was changed.
5. Keep collecting labels; repeat section 3 at 1,000 or more rows spread over several weeks (G3).

## Limits
- The trees are my own Go version of LightGBM's method, not LightGBM itself: installing Python packages was blocked on the
  laptop. It passes a planted-signal and a pure-noise test, and scrambled returns lose about the costs, so no leak was seen.
- 108 model variants were compared on 2024, then 5 ideas on the test. With that many, one t near 2 is expected by luck.
- The test period was not perfectly clean: an early check on scrambled 2026 data had shown me the average open-to-close fall.
- **The test was run more than once.** After the first run I found that split adjustments were applied in random order,
  fixed it and reran everything. All choices stayed as frozen. P1 net moved between +0.36% and +0.39% across
  the runs and its lead over the market between +0.26% and +0.29%; no verdict changed.
- The stress tests were written after P1's first result was seen. They were used only to weaken results.
- 629 unexplained overnight jumps (demergers, rights issues, real crashes) were set to zero; the worst case is given above.
- Dividends and income tax are ignored. Slippage (0.10% a side) is an assumption, not a measurement.
- Exact opening fills are assumed. Not every broker allows intraday shorts in every stock.

## Background
- A SEBI study found that about 7 in 10 individual intraday cash traders lost money in FY23, 8 in 10 of the most active [2].
- Machine learning on Indian stocks 1994-2019 improved forecasts in an academic study [3]; whether that is after costs I
  could not confirm.
- Automated orders through a broker API now need a registered static IP [4]. Check the rules before any live trading.

[1] Lopez-Lira and Tang, https://arxiv.org/abs/2304.07619
[2] https://www.business-standard.com/markets/news/7-in-10-intraday-traders-in-equity-cash-suffered-losses-in-fy23-sebi-study-124072400975_1.html
[3] Lalwani and Meshram 2022, https://ideas.repec.org/a/taf/applec/v54y2022i16p1814-1828.html (abstract only)
[4] https://www.kotakneo.com/platform/kotak-neo-trade-api/static-ip-details/

## Files
`PROTOCOL.md` rules; `validation_2024.txt`, `test_2025_2026.txt`, `stress.txt`, `stress_worst_case.txt` full output;
`engine/` code (`go run . ../../research-data valid|test|robust`); `score_llm.py`, `llm_plus_ml.py` LLM tests;
`download.py`, `download_pr.py` data. The data itself (`~/spike/research-data/`) is not in git.
