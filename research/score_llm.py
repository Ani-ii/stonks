"""Score the blind ratings (out_*.csv) against the labels of the DB copy. Usage: score_llm.py COPY.db LLMDIR"""
import csv, glob, json, math, random, sqlite3, statistics as st, sys
from collections import defaultdict
db, d = sys.argv[1:3]
key = json.load(open(f"{d}/key/key.json"))
lab = {r[0]: r[1:] for r in sqlite3.connect(f"file:{db}?mode=ro", uri=True).execute(
    "select s.id,s.direction,s.confidence,s.notified_ms is not null,m.session_day,m.long_pct,m.short_pct,m.close_pct-coalesce(m.nifty_pct,0) from signals s join ml_rows m on m.signal_id=s.id")}
R = []
for f in sorted(glob.glob(f"{d}/out_*.csv")):
    for r in csv.DictReader(open(f)):
        g = lab[key[r["id"]]]
        R.append(dict(score=int(r["score"]), gem={"up": 1, "down": -1}.get(g[0], 0) * g[1], alert=g[2], day=g[3], long=g[4], short=g[5], ex=g[6]))
assert len(R) == len(key), (len(R), len(key))
def rank(x):
    o = sorted(range(len(x)), key=lambda i: x[i]); r = [0] * len(x); i = 0
    while i < len(o):
        j = i
        while j < len(o) and x[o[j]] == x[o[i]]: j += 1
        for k in range(i, j): r[o[k]] = (i + j) / 2
        i = j
    return r
def corr(a, b):
    if len(set(a)) < 2 or len(set(b)) < 2: return float("nan")
    return st.correlation(rank(a), rank(b))
days = defaultdict(list)
for r in R: days[r["day"]].append(r)
print("filings", len(R), "by day", {k: len(v) for k, v in sorted(days.items())})
for m in ("score", "gem"):
    c = [corr([r[m] for r in v], [r["ex"] for r in v]) for v in days.values() if len(v) >= 10]
    c = [x for x in c if x == x]
    pooled = corr([r[m] for r in R], [r["ex"] for r in R])
    rng = random.Random(1); n = 0
    for _ in range(5000):   # permutation test inside each day
        t = [];
        for v in days.values():
            e = [r["ex"] for r in v]; rng.shuffle(e); t += list(zip([r[m] for r in v], e))
        n += abs(corr(*map(list, zip(*t)))) >= abs(pooled) if _ < 1000 else 0
    print(f"{m:6s} rank correlation with excess return: mean of days {st.mean(c):+.3f} ({', '.join(f'{x:+.2f}' for x in c)}), pooled {pooled:+.3f}, permutation p {n/1000:.2f}")
def show(n, v):
    if len(v) < 2: print(f"{n:44s} n={len(v)}", [round(r['long'], 2) for r in v]); return
    l, e = [r["long"] for r in v], [r["ex"] for r in v]
    print(f"{n:44s} n={len(v):3d} long trade net {st.mean(l):+.2f}% (se {st.stdev(l)/len(l)**.5:.2f}) win {sum(x>0 for x in l)/len(l):.0%}; raw excess {st.mean(e):+.2f}% (se {st.stdev(e)/len(e)**.5:.2f})")
show("Claude score >= 30 (fixed rule)", [r for r in R if r["score"] >= 30])
show("Gemini UP", [r for r in R if r["gem"] > 0])
show("Gemini UP, alerted", [r for r in R if r["gem"] > 0 and r["alert"]])
for q in (10, 20): show(f"Claude score >= {q} (looked at afterwards)", [r for r in R if r["score"] >= q])
show("both positive (afterwards)", [r for r in R if r["score"] >= 10 and r["gem"] > 0])
show("Claude score <= -10 (afterwards)", [r for r in R if r["score"] <= -10])
show("all 240", R)
