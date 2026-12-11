"""Download NSE daily PR bundles (announcements, corporate actions, board meetings, market cap), politely, resumably."""
import datetime as dt, pathlib, time, urllib.request, urllib.error, sys
out = pathlib.Path(__file__).resolve().parent.parent / "pr"
d, start, fails = dt.date(2026, 12, 10), dt.date(2020, 1, 1), 0
while d >= start:
    f = out / f"PR{d:%Y%m%d}.zip"
    if d.weekday() < 5 and not f.exists():
        try:
            b = urllib.request.urlopen(urllib.request.Request(f"https://nsearchives.nseindia.com/archives/equities/bhavcopy/pr/PR{d:%d%m%y}.zip", headers={"User-Agent": "stonks-research/1.0"}), timeout=60).read()
            if b[:2] != b"PK": raise ValueError("not a zip")
            f.write_bytes(b); fails = 0
        except urllib.error.HTTPError as e:
            if e.code == 404: f.write_bytes(b"")
            else: fails += 1; print(d, e, flush=True); time.sleep(20)
        except Exception as e:
            fails += 1; print(d, e, flush=True); time.sleep(10)
        if fails >= 6: sys.exit("six failures in a row: stopping")
        time.sleep(0.6)
    d -= dt.timedelta(days=1)
print("done")
