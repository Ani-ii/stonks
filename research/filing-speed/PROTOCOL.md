# Filing speed test: protocol

Status: APPROVED by the owner on 11 Dec 2026, now frozen. No price after a filing had been looked at for this test.
Items marked **[proposed]** were not in the owner's plan; they fill a gap in it and were approved with this file.

## Question
After a market-hours filing, is there still a profit after costs when we enter 1, 2, 5 or 15 minutes after publication,
and does it depend on company size?

## What was known before writing this
- Looked at: filing counts, timestamps, categories, signal directions, and the times (not prices) of candles for 9 instruments.
- Already seen in earlier work, so not blind: the app's 23 settled market-hours paper trades averaged -0.44% net, and
  22 UP order signals averaged +0.56% net (`../FINDINGS.md`, section 5).

## Data
- Filings: a read-only copy of the live DB. Draft counts are from the copy of 11 Dec 18:56 IST.
- Prices: Upstox 1-minute candles, stock and Nifty 50, NSE first and BSE if the stock has no NSE candles. They download on
  the laptop without a token, so the VM is not used. At most about 2 requests a second.
- Turnover and the 20-session move: daily candles that ended before the filing day.
- All data stays in `~/spike/research-data/`, outside git.

## Sample
Every filing published on a trading day from 09:15 to before 15:30 IST, with an exchange time and an ISIN that has Upstox candles.

| So far (8 market days: 26 Oct, 3, 4 and 7-11 Dec) | Filings |
|---|---|
| Market-hours filings | 5,973 |
| With an ISIN (1,393 stocks) | 3,780 |
| After merging repeats (below) | about 2,240 |
| With a Gemini UP / DOWN / neutral signal | 65 / 2 / 371 |

- Most filings without an ISIN are mutual fund NAVs and debt notices.
- 26 Oct and 3 Dec have no Gemini signals for market hours, so the signal groups have 6 days so far. 3 Dec has NSE filings only.
- **[proposed] Repeats.** Filings of the same ISIN within 10 minutes of the first one, on either exchange, count as one, timed
  from the earliest. Reason: BSE is often earlier (614 of 880 NSE filings with a BSE filing by the same company within
  10 minutes; median 142 s). Timing from the later copy would call a late entry an early one. An event is UP if any of its
  filings is UP and none is DOWN. The result without merging is also reported.
- Under 300 filings or 15 days, the result is preliminary.
- **[proposed] One look.** The last filing day is 24 Dec 2026, when the signal groups should reach 15 days (if there is no extra
  holiday). Outcomes are opened once, after the next session's candles are published, about 29 Dec. No interim look.

## Our delay
Seen minus published, NSE and BSE apart, median and 90th percentile. Rows picked up in a restart's first cycle are left out.
Also reported: alert sent minus published. Draft figures, all market-hours filings:

| | n | Median | 90th percentile |
|---|---|---|---|
| BSE | 1,755 | 34 s | 56 s |
| NSE | 3,798 | 104 s | 268 s |

So a 1-minute entry is mostly out of reach on NSE today. It is tested to see what a faster feed would be worth.

## Entry
- The open of the first 1-minute candle starting at least 1, 2, 5 or 15 minutes after publication. Also the first candle starting
  at or after the time our alert was really sent (alerted filings only).
- Always a purchase. For Gemini DOWN, a same-day short is shown as well.
- A Gemini signal may not exist yet 1 minute after publication. Those rows show the best case, not what the app can do.
- Left out and counted, per entry time:
  - no trade in that minute (candle missing, or volume 0);
  - locked at the upper circuit. **[proposed]** Meaning: high = low in that minute, and the price is within 0.15 points of +2, +5, +10 or
    +20% from the previous close (the lower circuit, for shorts);
  - **[proposed]** entry at 15:15 or later, for the same-day exit only (the app's own limit).
- **[proposed]** Because different filings drop out at each delay, the four delays are also compared on the filings that fill at all four.

## Exit
- Same-day close and next session's close. **[proposed]** Close = the close of the day's last candle with volume. This includes
  the closing auction of F&O stocks. Auction times changed on 7 Dec 2026: the candles show it at about 15:29 before and
  15:39 after.
- **[proposed]** If the stock is locked at the lower circuit at the exit, the main result uses the close, and a second version uses the
  next session's open.

## Return and costs
- Return = stock minus Nifty 50, from the start of the same entry minute to the same exit minute. The plain stock return is shown
  beside it, because the app does not hedge the index.
- Round trip: 0.30% same-day, 0.45% overnight. A 0.60% column is shown for every group; it is the one to read for stocks under
  5 crore. The break-even cost is also given.
- Also shown: the move from the last traded price before publication to each entry, minus Nifty 50. And the median value
  traded in the entry minute, to show whether an order would fit.

## Splits
1. Median daily turnover of the last 20 sessions: under 5 crore, 5 to 20, 20 to 100, over 100.
2. Gemini UP, DOWN, neutral. Filings without a signal are shown as a fourth row.
3. Order wins, results, other. **[proposed]** By the exchange's category: order = "Bagging/Receiving of orders", "Award of Order /
   Receipt of Order"; results = "Result", "Financial Results", "Integrated Filing", without the exchange's own "Clarification" notices.
4. Up more than 10% over the last 20 sessions, or not.

## Statistics
- t-values clustered by day: the standard error is built from each day's summed deviations, with the G/(G-1) correction for G days.
- Halves: the first and second half of the trading days in the group.
- Every group, entry and exit is printed, failures included, with the number of tests.

## Pass
Profit after costs (return minus Nifty 50, minus costs), t above 2, positive in both halves, at least 100 filings.

**[proposed] Which result decides.** There are over 100 combinations, so several would reach t = 2 by luck. The decision uses one
group: **Gemini UP, bought, same-day close, at 1, 2, 5 and 15 minutes**. That is what the app acts on. Any other combination that
passes is called a lead, and must pass again on later filings.

## Decision
| Result in the deciding group | Action |
|---|---|
| Passes at 5 minutes or later | The route is alive at our present delay. Go on to Test 2. |
| Passes at 1 or 2 minutes, not at 5 | Propose how to cut our delay. |
| Average at 1 minute is zero or negative after costs | Recommend dropping this route. |
| **[proposed]** Positive at 1 minute, but no pass | Not shown. Say how many more days are needed. The bar stays. |

A pass leads to paper trading only. No rule changes after the outcomes are opened.

## Limits known now
- About 15 days is one short stretch of market. Even a pass is early evidence.
- Filings before 26 Oct 2026 cannot be added: NSE's old daily files list announcements without a time.
- Getting the candle's opening price is assumed. Slippage is inside the cost figures, not measured.
