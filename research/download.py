"""Download free NSE daily files (full bhavcopy with delivery data, index closes), politely and resumably."""
import datetime as dt, pathlib, time, urllib.request, urllib.error, sys
out = pathlib.Path(__file__).resolve().parent.parent / "raw"
B = "https://nsearchives.nseindia.com/"
d, start, fails = dt.date(2026, 12, 10), dt.date(2020, 1, 1), 0
while d >= start:
    if d.weekday() < 5:
        for kind, url in (("eq", f"products/content/sec_bhavdata_full_{d:%d%m%Y}.csv"), ("idx", f"content/indices/ind_close_all_{d:%d%m%Y}.csv")):
            f = out / f"{kind}_{d:%Y%m%d}.csv"
            if f.exists(): continue
            try:
                b = urllib.request.urlopen(urllib.request.Request(B + url, headers={"User-Agent": "stonks-research/1.0"}), timeout=30).read()
                if b[:200].lstrip().lower().startswith(b"<"): raise ValueError("html")
                f.write_bytes(b); fails = 0
            except urllib.error.HTTPError as e:
                if e.code == 404: f.write_bytes(b"")
                else:
                    fails += 1; print(d, kind, e, flush=True); time.sleep(20)
            except Exception as e:
                fails += 1; print(d, kind, e, flush=True); time.sleep(10)
            if fails >= 6: sys.exit("six failures in a row: stopping (blocked?)")
            time.sleep(0.45)
    d -= dt.timedelta(days=1)
print("done")
