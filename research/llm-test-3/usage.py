"""Tokens, time and list-price value of finished ratings. Prints no answer.   python3 -I usage.py ~/ratings/out-pilot"""
import glob, json, statistics as st, sys
R = []
for f in sorted(glob.glob(sys.argv[1] + "/*.json")):
    r = json.load(open(f)); r = r[-1] if isinstance(r, list) else r; u = r["usage"]
    assert set(r["modelUsage"]) == {"claude-opus-5-5"}, (f, list(r["modelUsage"]))
    R.append((u["input_tokens"] + u["cache_creation_input_tokens"] + u["cache_read_input_tokens"], u["output_tokens"], r["duration_ms"] / 1000, r["total_cost_usd"]))
if not R: sys.exit("no finished ratings")
for n, i in (("input tokens", 0), ("output tokens", 1), ("seconds", 2), ("list-price value, USD", 3)):
    v = [x[i] for x in R]; print(f"{n:22s} mean {st.mean(v):10.3f}  median {st.median(v):10.3f}  max {max(v):10.3f}  total {sum(v):12.2f}")
print(f"{len(R)} ratings. Scaled to 7,100: {sum(x[2] for x in R) / len(R) * 7100 / 3600:.0f} hours one after another, list-price value about ${sum(x[3] for x in R) / len(R) * 7100:,.0f} (not billed on a plan login)")
