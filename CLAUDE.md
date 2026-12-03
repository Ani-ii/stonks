# stonks: Filing Impact Evaluator

The full project history and decisions are in `DECISIONS.md`, which is the single source of truth. Each session, read section 7 (status) and section 8 (next steps). Read section 5 (decision log) only for the decisions that touch your task.

## Layout
- `collector/` is the Go module (`stonks`). Packages: announce, fetch, poller, store, filter, match, attach, analyzer, notify, runner, prices, pricesync, evaluator, report, health, api.
- The commands are in `collector/cmd/`:
  - `collector` polls NSE and BSE.
  - `runner` does triage, analysis with the LLM, and alerts.
  - `evaluate` scores signals against daily prices.
  - `analyze` is a read-only test tool.
  - `probe` is a diagnostic tool.
  - `status` is the health and gap report.
  - `api` is the read-only signals API.
- `main.go` and `probe.ps1` at the repo root are the old M1 spike. They're kept for history.
- `chk.sh` checks a signal's extracted figures against the real PDF (`DB=... source chk.sh; check <Company>`).

## Commands (run inside `collector/`)
- Tests: `go vet ./... && go test ./...`. They must pass before every commit.
- The collector runs as the systemd user service `stonks-collector` (D-085; unit file copied in `deploy/`).
  - Status: `systemctl --user status stonks-collector`
  - Log: `tail -f ~/spike/collector.log`
  - After changing collector code: `go build -o ~/spike/bin/collector ./cmd/collector && systemctl --user restart stonks-collector`
  - Never start a second collector by hand (e.g. in tmux) while the service runs.
- Install or enable everything: `bash ~/spike/deploy/install.sh`. To only rebuild binaries and restart services: `install.sh build`. Unit files are in `deploy/` (D-086).
- Health: `~/spike/bin/status -db ~/spike/collector.db`. It's read-only, and its exit code is 1 when the collector or one exchange is stale (D-094).
- API: `~/spike/bin/api -db ~/spike/collector.db`, then `curl 127.0.0.1:8080/v1/signals?limit=5`. Read-only, localhost only.
- Evaluator on a copy: `go run ./cmd/evaluate -db ~/spike/<copy>.db -fetch=false -redo -model gemini:gemini-3.5-flash-lite`
- The Go setting `CGO_ENABLED=0` is on. Everything is pure Go and uses the modernc SQLite driver.

## Data files (in `~/spike/`, ignored by git)
- `collector.db` is the LIVE database. Never run experiments, `-redo` runs or hand migrations on it without asking.
- Test copies:
  - `signals-test-d076.db` is the original 23 signals. Read only.
  - `signals-test-d075.db` is the working copy.
  - `signals-test-27oct.db` is the older 10-signal set.
- For new experiments, copy one of these first.
- `collector/collector.db` is a stale DB from the first 25 Oct run. Ignore it.

## Rules
- Secrets live only in `~/.stonks.env` (chmod 600). Never print them or put them in code, docs, commits or chat.
- Every meaningful decision gets a new D-xxx entry in DECISIONS.md, and every change gets a changelog line. Never rewrite old decisions; supersede them.
- Unverified things go in section 9. Never present a guess as a fact.
- Don't tune thresholds on small samples (fewer than 100 scored signals is an anecdote).
- The owner wants short, precise answers.
- Git author is `anish` (set in the repo config). Don't push without asking.
