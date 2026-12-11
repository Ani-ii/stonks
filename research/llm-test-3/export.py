"""Build the batch files for LLM test 3 (PROTOCOL.md). One filing per file. Never reads an outcome column.

  python3 -I export.py COPY.db DATADIR OUTROOT pilot        # 20 random development filings, arm C only

COPY.db  read-only copy of the live DB.   DATADIR  ~/spike/research-data (raw/, pr/, llm-test-3/text/).
OUTROOT  gets pilot/ with RATING.md and batch_NNNN.txt. The key (ID to signal) goes to DATADIR/llm-test-3/.
Every context item has a public time; anything not public before the filing stops the export.
"""
import bisect, csv, datetime as D, glob, hashlib, io, json, os, random, re, shutil, sqlite3, statistics, sys, time
import urllib.parse, urllib.request, zipfile
from collections import defaultdict

IST = D.timezone(D.timedelta(hours=5.5))
NA = "not available"
DEV_END = D.datetime(2026, 12, 10, tzinfo=IST)  # development: published up to 9 Dec 2026
MAXCHARS = 40000


def ist(ms): return D.datetime.fromtimestamp(ms / 1000, IST)
def hm(t): return t.strftime("%d %b %Y %H:%M")
def pct(x): return NA if x is None else f"{round(x, 1) + 0.0:+.1f}%"


def compact(s):
    """analyzer.Compact: the text exactly as Gemini got it."""
    out, blank = [], 0
    for l in s.replace("\r", "").replace("\f", "\n").split("\n"):
        l = re.sub(r"[ \t]{3,}", "  ", l.rstrip(" \t"))
        if not l.strip():
            blank += 1
            if blank > 1: continue
        else: blank = 0
        out.append(l)
    return "\n".join(out).strip()


# Kinds of filing, first match wins. Used for "similar".
KINDS = [("order win", r"bagging|receiving of orders?|award of order|receipt of order"),
         ("results", r"financial results?|^result\b|integrated filing"), ("board meeting outcome", r"outcome of board"),
         ("acquisition", r"acquisition|amalgamation|merger|scheme of arrangement"), ("credit rating", r"credit rating"),
         ("fund raising", r"fund raising|issue of securities|preferential|rights issue|allotment"), ("buyback or bonus", r"buy ?back|bonus|stock split"),
         ("dividend", r"dividend"), ("management change", r"change in (management|director)|appointment|resignation|cessation"),
         ("agreement", r"agreement|memorandum of understanding"), ("press release", r"press release|media release"),
         ("investor meeting", r"investor meet|con\. call|investor presentation"), ("stake sale or purchase", r"sast|insider trading|substantial acquisition"),
         ("orders by authorities", r"action\(?s?\)? (taken|initiated)|orders passed"), ("general update", r"update|general")]
def kind(t):
    t = t.lower()
    return next((k for k, p in KINDS if re.search(p, t)), None)


class Data:
    def __init__(s, db, d):
        s.db = sqlite3.connect(f"file:{db}?mode=ro", uri=True); s.d = d
        s.nse = dict(s.db.execute("select isin,code from instruments where exchange='NSE'"))
        s.bse = {i: c for c, i in s.db.execute("select code,isin from instruments where exchange='BSE'")}
        s.candles = {}; s.ndl = 0

    def signals(s):
        """Eligible filings. Only the instrument and the no_upstox status are taken from ml_rows, never a result."""
        q = """select s.id, s.text_hash, s.created_ms, s.extraction_json, a.source, a.company, coalesce(a.symbol,''), coalesce(a.scrip_code,''),
          coalesce(a.category,''), coalesce(a.subcategory,''), coalesce(a.headline,''), coalesce(a.attachment_url,''), coalesce(a.attachment_name,''),
          a.disseminated_ms, a.id, m.features_json, m.instrument_key
          from signals s join announcements a on a.id=s.announcement_id join ml_rows m on m.signal_id=s.id
          where s.text_chars>=200 and a.backlog=0 and s.created_ms-a.disseminated_ms between 0 and 1800000 and m.label_status<>'no_upstox'
            and coalesce(m.instrument_key,'')<>'' order by a.disseminated_ms, s.id"""
        k = "sid hash created extr source company symbol scrip cat sub head url name pub aid feat key".split()
        seen, out = set(), []
        for r in s.db.execute(q):
            r = dict(zip(k, r)); r["pub"], r["created"] = ist(r["pub"]), ist(r["created"]); r["feat"] = json.loads(r["feat"])
            r["isin"] = r["key"].split("|")[1]; r["ex"] = r["key"][:3]
            r["sym"] = r["symbol"] or s.nse.get(r["isin"], ""); r["bcode"] = r["scrip"] or s.bse.get(r["isin"], "")
            c = r["created"]; m = c.hour * 60 + c.minute
            r["live"] = c.weekday() < 5 and 555 <= m < 915
            d = c.date()
            if not (c.weekday() < 5 and m < 915):
                d += D.timedelta(1)
            while d.weekday() > 4: d += D.timedelta(1)
            if (r["isin"], d) in seen: continue
            seen.add((r["isin"], d)); out.append(r)
        return out

    def text(s, r):
        url = r["url"] or "https://www.bseindia.com/xml-data/corpfiling/AttachLive/" + r["name"]
        p = f"{s.d}/llm-test-3/text/{hashlib.sha256(url.encode()).hexdigest()}.txt"
        if not os.path.exists(p): return None
        t = open(p, encoding="utf8", errors="replace").read()
        return t if hashlib.sha256(t.strip().encode()).hexdigest()[:16] == r["hash"] else None  # attach.TextHash

    def load_daily(s, syms):
        """NSE daily files, only for the wanted symbols. A file of day D counts as public from the morning of D+1."""
        s.px = defaultdict(dict); s.an = defaultdict(list); s.bm = defaultdict(list); s.bc = defaultdict(list); s.mcap = defaultdict(dict)
        s.nifty = {}; s.vix = {}; s.days = []
        for f in sorted(glob.glob(f"{s.d}/raw/eq_*.csv")):
            ds = f[-12:-4]; d = D.datetime.strptime(ds, "%Y%m%d").date()
            own = d.strftime("%d-%b-%Y"); b = open(f, errors="replace").read()
            if b.count(own) < 500: continue
            s.days.append(d)
            for l in b.split("\n")[1:]:
                c = l.split(", ")
                if len(c) > 11 and c[0] in syms and c[1] in ("EQ", "BE", "SM", "ST") and c[2] == own:
                    s.px[c[0]][d] = (float(c[3]), float(c[4]), float(c[8]))
            for l in open(f"{s.d}/raw/idx_{ds}.csv", errors="replace").read().split("\n"):
                c = l.split(",")
                if c[0].lower() == "nifty 50": s.nifty[d] = (float(c[2]), float(c[5]))
                if c[0].lower() == "india vix": s.vix[d] = float(c[5])
        pat = re.compile(r" ([A-Z0-9&\-]+)\s+: (.*)")
        for f in sorted(glob.glob(f"{s.d}/pr/PR*.zip")):
            if not zipfile.is_zipfile(f): continue
            d = D.datetime.strptime(f[-12:-4], "%Y%m%d").date(); z = zipfile.ZipFile(f)
            for n in z.namelist():
                k = n.lower()[:2]
                if k not in ("an", "bm", "bc", "mc"): continue
                if k in ("bm", "bc") and d < D.date(2026, 10, 1) or k == "mc" and d < D.date(2026, 11, 15): continue
                t = z.read(n).decode("latin1")
                if k in ("an", "bm"):
                    for l in t.splitlines():
                        m = pat.search(l)
                        if m and m[1] in syms: (s.an if k == "an" else s.bm)[m[1]].append((d, m[2].strip()))
                else:
                    for x in csv.DictReader(io.StringIO(t), skipinitialspace=True):
                        x = {(a or "").strip(): (b or "").strip() for a, b in x.items() if isinstance(b, str)}
                        y = x.get("SYMBOL") or x.get("Symbol")
                        if y not in syms or (x.get("SERIES") or x.get("Series")) not in ("EQ", "BE", "SM", "ST"): continue
                        if k == "bc": s.bc[y].append((d, x["EX_DT"], x["PURPOSE"]))
                        else: s.mcap[y][d] = float(x["Market Cap(Rs.)"])

    def minute(s, key, day):
        """1-minute candles of one past day; an empty list when there are none."""
        k = (key, day)
        if k not in s.candles:
            u = f"https://api.upstox.com/v3/historical-candle/{urllib.parse.quote(key)}/minutes/1/{day}/{day}"
            time.sleep(.4); s.ndl += 1
            q = urllib.request.Request(u, headers={"Accept": "application/json", "User-Agent": "stonks-research"})
            c = json.load(urllib.request.urlopen(q, timeout=20))["data"]["candles"]
            s.candles[k] = [(D.datetime.fromisoformat(x[0]), *x[1:6]) for x in reversed(c)]
        return s.candles[k]


def context(x, r):
    pub, day = r["pub"], r["pub"].date(); sym, f = r["sym"], r["feat"]; L = []
    def public(d):  # when an NSE daily file of day d counts as public
        t = D.datetime(d.year, d.month, d.day, tzinfo=IST) + D.timedelta(1)
        assert t <= pub, f"LEAK: file of {d} in filing of {pub}"
        return f"[public {d + D.timedelta(1):%d %b %Y}]"
    def at(t):
        assert t < pub, f"LEAK: {t} in filing of {pub}"
        return f"[public {hm(t)}]"
    before = lambda m: sorted(d for d in m if d < day)

    L.append("1. SIZE")
    m = before(x.mcap.get(sym, {}))
    L.append(f"Market value: Rs {x.mcap[sym][m[-1]] / 1e7:,.0f} crore {public(m[-1])}" if m else f"Market value: {NA}")
    code = sym if r["ex"] == "NSE" else r["bcode"]
    tv = x.db.execute("select date,close*volume/1e7 from prices where src=? and code=? and date<? order by date desc limit 20", (r["ex"], code, str(day))).fetchall()
    med = statistics.median(v for _, v in tv) if len(tv) >= 10 else None
    L.append(f"Median daily turnover, last {len(tv)} sessions on {r['ex']}: Rs {med:,.2f} crore {public(D.date.fromisoformat(tv[0][0]))}" if med is not None else f"Median daily turnover: {NA}")

    L.append("\n2. RESULTS, LAST 8 QUARTERS")
    L.append(NA)  # no source with publication times (PROTOCOL.md)

    L.append("\n3. PRICE BEFORE THE FILING")
    if f.get("pre_as_of"):
        a = D.date.fromisoformat(f["pre_as_of"]); t = D.datetime(a.year, a.month, a.day, 15, 30, tzinfo=IST)
        L.append(f"To the close of {a:%d %b %Y} {at(t)}: 1 session {pct(f.get('pre_1d_pct'))}, 5 sessions {pct(f.get('pre_5d_pct'))}, 20 sessions {pct(f.get('pre_20d_pct'))}")
        L.append(f"From the 20-session high {pct(f.get('pre_from_20d_high_pct'))}, from the 20-session low {pct(f.get('pre_from_20d_low_pct'))}")
        v = f.get("pre_vol_20d_pct"); L.append(f"Normal daily swing: {NA if v is None else f'{v:.1f}%'}")
    else: L.append(NA)

    # Last session with finished minutes before the filing: today if the market has opened, else the previous one.
    cand = [d for d in x.days if d < day]
    ses = None
    for d in ([day] if day.weekday() < 5 and pub.hour * 60 + pub.minute > 556 else []) + cand[::-1][:2]:
        c = [y for y in x.minute(r["key"], d) if y[0] + D.timedelta(minutes=1) <= pub]
        if c: ses = (d, c); break
    prev = None
    if ses:
        o = x.db.execute("select close from prices where src=? and code=? and date<? order by date desc limit 1", (r["ex"], code, str(ses[0]))).fetchone()
        prev = o[0] if o else None
    hour = None
    if ses:
        d, c = ses; last = c[-1]; t = last[0] + D.timedelta(minutes=1)
        chg = (last[4] / prev - 1) * 100 if prev else None
        if chg is not None and abs(chg) > 21: chg = prev = None  # bonus or split: the file price is on another scale
        L.append(f"{'Today' if d == day else f'On {d:%d %b %Y}'} until {t:%H:%M} [public {hm(t)}]: {pct(chg)} from the previous close")
        h = [y for y in c if y[0] >= last[0] - D.timedelta(minutes=59)]
        hour = (h, t)
    else: L.append(f"Today until the filing: {NA}")

    L.append("\n4. ALREADY KNOWN?")
    if hour:
        h, t = hour; val = sum(y[4] * y[5] for y in h) / 1e7
        L.append(f"Last hour of trading before the filing [public {hm(t)}]: {pct((h[-1][4] / h[0][1] - 1) * 100)}, traded Rs {val:,.2f} crore" + (f" ({val / med:.1f} x a median full day)" if med else ""))
    else: L.append(f"Last hour of trading before the filing: {NA}")
    own = []
    for aid, src, cat, sub, head, ms, fs in x.db.execute("""select id,source,coalesce(category,''),coalesce(subcategory,''),coalesce(headline,''),disseminated_ms,first_seen_ms from announcements
        where id<>? and disseminated_ms<? and disseminated_ms>=? and ((source='NSE' and symbol<>'' and symbol=?) or (source='BSE' and scrip_code<>'' and scrip_code=?)) order by disseminated_ms desc""",
            (r["aid"], int(pub.timestamp() * 1000), int((pub - D.timedelta(30)).timestamp() * 1000), sym or "-", r["bcode"] or "-")):
        own.append((ist(ms), src, " / ".join(q for q in (cat, sub) if q), head))
    k = kind(f"{r['cat']} {r['sub']}")
    if k == "general update" or k is None: k = kind(r["head"]) or k
    other = [o for o in own if o[1] != r["source"] and pub - o[0] <= D.timedelta(hours=2)]
    L.append("Same company on the other exchange in the 2 hours before: " + ("; ".join(f"{o[1]} {o[2]} \"{o[3][:120]}\" {at(o[0])}" for o in other[:3]) or "none seen"))
    files = [a for a in x.an.get(sym, []) if a[0] < day]
    month = [a for a in files if (day - a[0]).days <= 30]
    sim = [f"{a[1][:160]} {public(a[0])}" for a in month if k and kind(a[1]) == k]
    sim += [f"{o[1]} {o[2]}: {o[3][:120]} {at(o[0])}" for o in own if k and kind(o[2]) == k and (o[0].date() == day or not sym)]
    L.append(f"Filings of the same kind ({k or 'other'}) in the last 30 days: " + (str(len(sim)) if sym else f"{len(sim)} seen on BSE since 30 Nov 2026"))
    L += ["- " + q for q in sim[-5:]]

    L.append("\n5. CAN SPOIL IT")
    bms = {}
    for d, t in x.bm.get(sym, []):
        if d < day:
            ws = [D.datetime.strptime(q.title(), "%d-%b-%Y").date() for q in re.findall(r"\b\d{2}-[A-Za-z]{3}-\d{4}", t)]
            for w in [w for w in ws if day <= w <= day + D.timedelta(60)][-1:]:  # the last one: a meeting may be moved
                bms[w] = f"Board meeting {w:%d %b %Y}: {t[14:150]} {public(d)}"
    exs = {(e, p): f"Ex-date {e}: {p} {public(d)}" for d, e, p in x.bc.get(sym, []) if d < day and e >= str(day)}
    if sym: L += (list(bms.values()) + list(exs.values()))[:6] or ["Coming board meetings and ex-dates: none listed"]
    else: L.append(f"Coming board meetings and ex-dates: {NA}")
    st = [o for o in own if kind(o[2]) == "stake sale or purchase"]
    L.append("Stake sale or purchase filings, last 30 days (seen since 30 Nov 2026): " + (str(len(st)) if st else "none seen"))
    L += [f"- {o[1]} {o[2]}: {o[3][:140]} {at(o[0])}" for o in st[:3]]
    if ses and prev:
        c = ses[1]; mv = (c[-1][4] / prev - 1) * 100
        lim = any(abs(abs(mv) - b) <= .15 for b in (2, 5, 10, 20)) and c[-1][2] == c[-1][3] and (c[-1][4] >= max(y[2] for y in c) or c[-1][4] <= min(y[3] for y in c))
        L.append(f"At a daily price limit before the filing: {'probably yes' if lim else 'no'} [public {hm(c[-1][0] + D.timedelta(minutes=1))}]")
    else: L.append(f"At a daily price limit before the filing: {NA}")
    L.append(f"Pledges, surveillance lists, block deals: {NA}")

    L.append("\n6. OTHER FILINGS OF THE COMPANY, LAST 7 DAYS")
    wk = [f"{a[1][:160]} {public(a[0])}" for a in files if (day - a[0]).days <= 7]
    wk += [f"{o[1]} {o[2]}: {o[3][:120]} {at(o[0])}" for o in own if (o[0].date() == day or not sym) and pub - o[0] <= D.timedelta(7)]
    L += ["- " + q for q in wk[-10:]] or ["none seen"]
    if len(wk) > 10: L.append(f"({len(wk) - 10} older ones not shown)")
    L.append(f"Press headlines: {NA}")

    L.append("\n7. MARKET TODAY")
    nd = [d for d in x.days if d < day]
    if day.weekday() < 5 and pub.hour * 60 + pub.minute > 556:
        c = [y for y in x.minute("NSE_INDEX|Nifty 50", day) if y[0] + D.timedelta(minutes=1) <= pub]
        if c: L.append(f"Nifty 50 today until {c[-1][0] + D.timedelta(minutes=1):%H:%M} [public {hm(c[-1][0] + D.timedelta(minutes=1))}]: {pct((c[-1][4] / x.nifty[nd[-1]][1] - 1) * 100)}")
    L.append(f"Nifty 50, 5 sessions to the close of {nd[-1]:%d %b %Y} {public(nd[-1])}: {pct((x.nifty[nd[-1]][1] / x.nifty[nd[-6]][1] - 1) * 100)}")
    L.append(f"India VIX at that close: {x.vix.get(nd[-1], NA)}")

    L.append(f"\n8. LAST 10 SIMILAR FILINGS OF THE COMPANY (kind: {k or 'other'})")
    L.append("Return minus Nifty 50 in the session after the filing day: from the previous close / from the open to the close")
    rows = {}
    for d, t in files:
        if k and kind(t) == k: rows.setdefault(d, t)
    n = 0
    for d in sorted(rows, reverse=True)[:10]:
        i = bisect.bisect_right(x.days, d); nx = x.days[i] if i < len(x.days) else None
        res = "that session had not closed"
        if nx and nx < day:  # its price file was public before this filing
            p, q = x.px[sym].get(nx), x.nifty.get(nx); pq = x.nifty.get(x.days[i - 1])
            if p and q and pq and abs(p[2] / p[0] - 1) <= .205:
                res = f"{pct((p[2] / p[0] - q[1] / pq[1]) * 100)} / {pct((p[2] / p[1] - q[1] / q[0]) * 100)} {public(nx)}"
            else: res = NA
        L.append(f"- {d:%d %b %Y}: {rows[d][:110]}: {res}"); n += 1
    if not n: L.append(NA if not sym else "none found since 2020")
    return "\n".join(L)


def batch(id_, r, text, ctx):
    t = compact(text)
    if len(t) > MAXCHARS: t = t[:MAXCHARS] + "\n[text truncated]"
    e = "a few minutes after the filing, in the same session" if r["live"] else "the next session's open (the filing came outside trading hours or after 15:15)"
    h = [f"ID: {id_}", f"ENTRY: {e}", f"Exchange: {r['source']}", f"Company: {r['company']}"]
    if r["symbol"]: h.append(f"NSE symbol: {r['symbol']}")
    if r["scrip"]: h.append(f"BSE scrip code: {r['scrip']}")
    h.append(f"Published (IST): {r['pub']:%Y-%m-%d %H:%M:%S}"); h.append(f"Category: {r['cat']}")
    if r["sub"]: h.append(f"Subcategory: {r['sub']}")
    if r["head"]: h.append(f"Headline: {r['head']}")
    c = f"\nCONTEXT (known before the filing)\n{ctx}\n\nEND OF CONTEXT\n" if ctx else ""
    return "\n".join(h) + "\n" + c + f"\nAttached document text:\n{t}\n"


def main():
    db, data, root, what = sys.argv[1:5]
    assert what == "pilot", "only the pilot is built so far"
    x = Data(db, data); all_ = [r for r in x.signals() if r["pub"] < DEV_END]
    ok = [r for r in all_ if x.text(r)]
    print(f"development filings eligible {len(all_)}, with the exact stored text {len(ok)}")
    pick = random.Random(1).sample(ok, 20)
    x.load_daily({r["sym"] for r in pick if r["sym"]})
    out = f"{root}/pilot"; os.makedirs(out); key = {}
    shutil.copy(os.path.join(os.path.dirname(os.path.abspath(__file__)), "RATING.md"), out)
    for i, r in enumerate(pick, 1):  # the sample order is random already
        id_ = f"P{i:04d}"; key[id_] = r["sid"]
        open(f"{out}/batch_{i:04d}.txt", "w").write(batch(id_, r, x.text(r), context(x, r)))
    json.dump(key, open(f"{data}/llm-test-3/key_pilot.json", "w"))
    print(f"wrote {len(pick)} files to {out}; {x.ndl} candle requests; {sum(not r['sym'] for r in pick)} stocks only on BSE")


main()
