"""Independent check of a batch folder: python3 -I leakcheck.py ~/ratings/pilot COPY.db KEY.json   Prints counts only."""
import datetime as D, glob, json, os, re, sqlite3, sys
folder, db, key = sys.argv[1], sqlite3.connect(f"file:{sys.argv[2]}?mode=ro", uri=True), json.load(open(sys.argv[3]))
files = sorted(os.listdir(folder)); bad = []; stamps = 0
if [f for f in files if f != "RATING.md" and not re.fullmatch(r"batch_\d{4}\.txt", f)]: bad.append("unexpected file in folder")
for f in files:
    if f == "RATING.md": continue
    t = open(f"{folder}/{f}").read(); head, _, rest = t.partition("\nCONTEXT (known before the filing)\n"); ctx = rest.partition("\nEND OF CONTEXT\n")[0]
    id_ = re.match(r"ID: (\w+)", t)[1]; pub = D.datetime.strptime(re.search(r"^Published \(IST\): (.*)$", t, re.M)[1], "%Y-%m-%d %H:%M:%S")
    real = db.execute("select a.disseminated_ms, s.reason from signals s join announcements a on a.id=s.announcement_id where s.id=?", (key[id_],)).fetchone()
    if D.datetime.fromtimestamp(real[0] / 1000, D.timezone(D.timedelta(hours=5.5))).replace(tzinfo=None, microsecond=0) != pub: bad.append(f"{f}: key does not match")
    if real[1].strip() and real[1].strip() in t: bad.append(f"{f}: contains Gemini's reason")
    if re.search(r"gemini|long_pct|label_status|materiality", ctx, re.I): bad.append(f"{f}: signal or outcome words")
    for s in re.findall(r"\[public ([^\]]+)\]", ctx):
        stamps += 1
        p = D.datetime.strptime(s, "%d %b %Y %H:%M") if ":" in s else D.datetime.strptime(s, "%d %b %Y")
        if p > pub: bad.append(f"{f}: item public {s}, filing {pub}")
    for l in ctx.splitlines():  # every line with a percentage must carry a stamp or sit under one
        if l.startswith("- ") and "%" in l and "[public" not in l and " / " in l and "not available" not in l and "had not closed" not in l: bad.append(f"{f}: past return without a time")
print(f"{len(files) - 1} batch files, {stamps} public times checked, problems: {len(bad)}"); print("\n".join(bad)); sys.exit(bool(bad))
