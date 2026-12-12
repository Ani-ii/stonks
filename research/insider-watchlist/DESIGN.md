# Insider buying watchlist: design (paper only)

Status: APPROVED by the owner on 11 Dec 2026, with source a (manual downloads). Not frozen yet: section 7, step 4 sets the start date. Nothing is built and no signal has been computed.
Items marked **[proposed]** are not in the owner's plan; they fill a gap in it. Everything else is the owner's rule.

## Question
When an individual insider raises their own stake by 5% or more on the open market, does the stock beat the market over the next 120
sessions, on signals that nobody had seen when the rules were fixed?

## What was known before writing this
- The study: github.com/pratikpatel77/insider-research, read on 11 Dec 2026, not run. It reports 340 signals since 2016 (about 32 a year).
  After 120 sessions: mean +8.6% against similar stocks, median +2.0%, 53% ahead of their peers, worst tenth -29%, best tenth +53%.
- It says itself that about 30 variants were tried and that the key split (person or company) was found on the full sample. On random dates, the
  same stocks still earned about 6 of the 15 points of yearly excess. The timing of the purchase explains the other 9.
- The owner's re-pricing with NSE data: 109 signals since 2020, +18% against the average liquid stock, 39% behind it, and a 10-stock portfolio once fell 48%.
- So past data cannot prove this any more. Only new signals count.

## 1. Where the filings come from: needs a decision first
SEBI PIT Reg. 7(2) disclosures. Since May 2026, companies file them with NSE as XBRL files.

| Source | Works? | Within NSE's terms? |
|---|---|---|
| **a. Manual download**: the owner opens NSE's insider trading page in a browser and saves the list, about weekly | **Not enough alone** (checked 11 Dec, see below): only links, no buyer, share counts or buy/sell | Ordinary use of the page, as far as we can tell |
| **b. NSE's RSS feed** `nsearchives.nseindia.com/content/RSS/InsiderTrading.xml` plus one file per filing | Yes. On 11 Dec: 83 filings, all opened, 137 disclosures. In all 67 market purchases, shares before + bought = after | **Doubtful.** See below |
| c. The website's data interface, as the study uses it | Not reliably. Our honest client got one answer, then empty ones. The study's code poses as a browser | No. Also against our own rule (D-094) |
| d. A licensed data product from NSE | Not checked | Yes, at a price |

- According to a web search summary, NSE's terms of use prohibit "systematic or automated data collection activities" on or in relation to the website. The page refused
  our client, so the wording has not been read in full. Whether a feed published for programs falls under it is not clear.
  NSE's robots.txt allows all pages except one test page, but that does not override the terms.
- The older feed `Insider_Trading.xml` stopped on 2 May 2026 and is useless.
- **The same doubt covers what we already do:** the live collector reads NSE's announcement feed (D-096), and the price files are downloaded daily.

**[proposed]** Start with a. Ask NSE in writing whether b is allowed for private, non-commercial use, and switch to b only after a yes. A weekly download costs the test nothing:
the entry follows from the publication time, so a paper trade can be booked afterwards at a price that was already fixed.

**Sample check, 11 Dec 2026.** The owner saved NSE's equity list for 1 Jun to 11 Dec: 3,806 filings with symbol, regulation, publication time, original or revision, and
links. Buyer, category, buy or sell, and share counts are only in the linked files. After the size, turnover and EQ rules (latest values, so approximate) 1,395 filings remain, about 50 a
week. Opening the links with a program would be automated collection, so it was not done. Open: NSE's feed showed 83 filings for 11 Dec, the list only 38. Perhaps the list
leaves out SME companies; not checked.

### If NSE allows the feed
- A separate program `insider` with its own database `insider.db` and its own timer on the VM. It shares nothing with the collector, runner or alerts.
- The feed every 30 minutes with "only if changed", from 08:00 to 00:30, because it appears to hold only the current day. Then one file every 2 seconds, about 80 to 150 a day.
- Honest client name, no retries after a refusal, and one Telegram notice if a day is missing. A missed day is filled by a manual download.
- Deploying it needs a separate approval.

### The first 180 days
The "no sale" rules need half a year of older filings. These must come from a manual download of 1 Jun to today. The file in the study's repository stops on 23 Sep
2026 and has gaps, so it is only a cross-check. No signal counts until this history is complete.

## 2. Signal
Checked once per stock and day, on what was published by then.

| Rule (owner, fixed) | Exact meaning **[proposed]** |
|---|---|
| Individual buyer | Category: promoter, promoter and director, promoter group, immediate relative (of a promoter or director), director, key manager. Not if the name shows a company, LLP, trust, fund or similar; our own word list. A Hindu undivided family counts as individual and is marked |
| Open-market purchase | Type "Buy", mode "Market Purchase", equity shares, Regulation 7(2) |
| Own holding up at least 5% | Shares bought / shares held before, per person, adding up what that person disclosed for the stock on that day. Someone who held nothing before does not count (as in the study); reported separately |
| Market value up to 10,000 crore | NSE's daily market value file, last one before the filing |
| Median daily turnover at least 1 crore | Last 60 sessions before the filing, NSE |
| EQ series | On the last session before the filing |
| No promoter sale in 180 days | No market or block sale by a promoter, promoter group or relative, person or company, published in the 180 calendar days before |
| No director sale in 90 days | The same for directors, their relatives and key managers, 90 calendar days. Both rules apply to every signal |

Bad data **[proposed]**:
- Shares before + bought must equal shares after, within 1%. Otherwise no signal, and the case is listed.
- The stated price per share must lie within 20% of the range traded on those days. A value typed in thousands, lakhs or crores is corrected first. (2 of 67 purchases on 11 Dec
  were below Rs 1 a share.)
- Purchases published more than 120 days after the trade are ignored.
- A revised filing replaces the original if it came before the entry. A later revision changes nothing and is noted.

The study also requires a price of at least Rs 10, few circuit hits and trading on 95% of days, and lists caution notes such as small purchases. These are **not** in the owner's rules.
They are recorded for each signal but do not decide anything.

## 3. Paper trade
- Buy at the open of the next session after publication. A filing published before 09:00 counts for that day's open.
- **[proposed]** If the stock does not trade or opens locked at its upper limit, the next session is tried, three in all. After that the signal is dropped and counted.
- Hold 120 sessions, sell at the close of the 120th. No stop, no early exit. **[proposed]** A new signal in a stock already held does not restart the clock, and a later insider
  sale does not end the trade. Both are noted.
- Equal size, at most 15 stocks **[proposed: the upper end of the owner's 10 to 15]**. When full, a new signal is followed as "not bought" and reported beside the portfolio.
  If several compete for one place, the earliest publication wins.
- Cost 0.60% per round trip. Prices adjusted for splits and bonuses, dividends left out on both sides.
- Comparison over exactly the same sessions: Nifty 500 and Nifty Smallcap 250 (NSE index files, both checked). **[proposed]** Also the average EQ stock with at least 1 crore turnover, because that
  was the yardstick of the re-pricing.

## 4. Reports
Monthly, a short text: new signals, rejected purchases with the rule they failed, open trades, finished trades, portfolio value and largest fall, each against the two indices. Nothing is
judged and no rule changes before the verdict.

## 5. Verdict
After at least 30 finished trades **[proposed: what counts as a pass]**. All of these:
1. average return after costs above both Nifty 500 and Nifty Smallcap 250;
2. t above 2 for the lead over Smallcap 250, clustered by entry month, because trades overlap;
3. ahead in the first and in the second half of the trades;
4. still ahead without the single best trade. In the study a few big winners carry the average.

| Result at 30 | Action |
|---|---|
| Pass | Discuss the next step. Still no real money without a new decision |
| Average lead zero or negative | Stop |
| Positive but not a pass | "Not shown". Continue to 60 trades, then a last verdict. Because that is a second look, t must be above 2.2 |

### How long, and how likely
- The study's 32 signals a year would give 30 finished trades about 17 months after the start, so around mid-2028. At the pace of the owner's list (109 since 2020, about 16 a year), it takes until
  about mid-2029.
- The study's spread (worst tenth -29%, best tenth +53%) means a standard deviation of roughly 32%. With 30 trades the average lead must reach about **+12%** for t = 2.
- If the true lead is the study's +8.6%, the test at 30 trades **fails more often than it passes**. About 55 trades would give an even chance. At +18% it would usually pass.
- Overlapping trades move together, so the real picture is somewhat worse.

## 6. Safety
- Paper only. No broker connection.
- Filings name private people. Names are needed to add up one person's purchases. They stay in the database (file mode 600), not in git, and reports show the category, not the name.
- Nothing from the study's repository is run or copied.

## 7. Order of work after approval
1. Owner: one sample download from NSE's page, to see whether source a is enough. Optionally the question to NSE.
2. Program to read the filings and compute signals, with tests on made-up filings. It runs on the laptop.
3. Load the 180-day history. Cross-check the signal code against the study's list of September 2026 (names of stocks only, no returns).
4. Freeze this file with the start date. Signals published from that day on count.
5. Monthly report.

## Limits known now
- One period, and small companies that all fall together in a bad market. The study's own portfolio once lost two thirds.
- Only NSE. Companies type errors into these filings, and some will pass the checks.
- Whether NSE's list is complete on every day has not been checked.
