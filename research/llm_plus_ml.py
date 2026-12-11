"""Do price features plus the Gemini signal predict the app's outcome? Leave one day out, ridge regression. Usage: llm_plus_ml.py COPY.db"""
import json, sqlite3, statistics as st, sys
from collections import defaultdict
c = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
R = [(json.loads(f), d, l, s, x) for f, d, l, s, x in c.execute(
    "select features_json,session_day,long_pct,short_pct,close_pct-coalesce(nifty_pct,0) from ml_rows where label_status='ok'")]
P = ["pre_1d_pct", "pre_5d_pct", "pre_20d_pct", "pre_from_20d_high_pct", "pre_from_20d_low_pct", "pre_vol_20d_pct"]
def price(f): return [float(f.get(k) or 0) for k in P]
def llm(f):
    s = {"up": 1, "down": -1}.get(f["direction"], 0)
    return [s * f["confidence"], s * f["pre_1d_pct"] if f.get("pre_1d_pct") else 0.0, float(f["materiality"] == "high"), float(f["materiality"] == "medium"), float(f["is_results"])]
def rank(x):
    o = sorted(range(len(x)), key=lambda i: x[i]); r = [0] * len(x); i = 0
    while i < len(o):
        j = i
        while j < len(o) and x[o[j]] == x[o[i]]: j += 1
        for k in range(i, j): r[o[k]] = (i + j) / 2
        i = j
    return r
def ridge(X, y, lam):
    n = len(X[0]); A = [[sum(r[i] * r[j] for r in X) + (lam if i == j else 0) for j in range(n)] + [sum(r[i] * v for r, v in zip(X, y))] for i in range(n)]
    for i in range(n):
        p = max(range(i, n), key=lambda k: abs(A[k][i])); A[i], A[p] = A[p], A[i]
        for k in range(n):
            if k != i:
                m = A[k][i] / A[i][i]; A[k] = [a - m * b for a, b in zip(A[k], A[i])]
    return [A[i][n] / A[i][i] for i in range(n)]
days = sorted({r[1] for r in R})
for name, fx in (("price only", price), ("LLM only", llm), ("price + LLM", lambda f: price(f) + llm(f))):
    ic, top = [], []
    for d in days:
        te = [r for r in R if r[1] == d]; tr = [r for r in R if r[1] != d]
        if len(te) < 50: continue
        X = [fx(r[0]) for r in tr]; mu = [st.mean(c) for c in zip(*X)]; sd = [st.pstdev(c) or 1 for c in zip(*X)]
        z = lambda v: [max(-3, min(3, (a - m) / s)) for a, m, s in zip(v, mu, sd)]
        my = st.mean(r[4] for r in tr)
        w = ridge([z(x) for x in X], [max(-8, min(8, r[4])) - my for r in tr], 100)
        p = [sum(a * b for a, b in zip(w, z(fx(r[0])))) for r in te]
        ic.append(st.correlation(rank(p), rank([r[4] for r in te])))
        o = sorted(range(len(te)), key=lambda i: -p[i])[:10]
        top.append(st.mean(te[i][2] for i in o))
    print(f"{name:12s} rank correlation by day {[round(x, 2) for x in ic]} mean {st.mean(ic):+.3f}; app long trade on the 10 best per day, net {[round(x, 2) for x in top]} mean {st.mean(top):+.2f}%")
print("all signals, app long trade net %+.2f%%" % st.mean(r[2] for r in R))
