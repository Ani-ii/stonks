# stonks: Filing Impact Evaluator

The full project history and decisions are in `DECISIONS.md`, which is the single source of truth. Each session, read section 7 (status) and section 8 (next steps). Read section 5 (decision log) only for the decisions that touch your task.

## Layout
- `collector/` is the Go module (`stonks`). Packages: announce, fetch, poller, store, filter, match, attach, analyzer, notify, runner, prices, pricesync, evaluator, report, health, api.
- The commands are in `collector/cmd/`:
  - `collector` polls NSE (public RSS feed since D-096) and BSE.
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
- **Production runs ONLY on the Oracle VM** (D-095): ssh alias `stonks-vps` (user `ubuntu`, key `~/.ssh/oracle_stonks`, alias in `~/.ssh/config`). The laptop is dev only: its stonks units are masked (unit files moved to `~/.config/systemd/user.disabled-d095/`). Never start a collector, runner or timer on the laptop, not even by hand in tmux: that means double Telegram alerts and double Gemini quota.
  - Deploy (from the laptop, after committing): `bash ~/spike/deploy/deploy.sh`. It tests, cross-builds, copies, smoke-tests and restarts on the VM; `-n` stages only. Rollback steps are in the script header.
  - Status: `ssh stonks-vps systemctl --user status stonks-collector stonks-runner`
  - Logs: `ssh stonks-vps tail -f ~/spike/collector.log` (also runner.log, evaluate.log, status.log)
  - `deploy/install.sh` runs only on the VM (refuses without `~/.stonks-prod`). Unit files are in `deploy/` (D-086).
- Health: `ssh stonks-vps '~/spike/bin/status -db ~/spike/collector.db'`. It's read-only, and its exit code is 1 when the collector or one exchange is stale (D-094).
- API: `~/spike/bin/api -db ~/spike/collector.db`, then `curl 127.0.0.1:8080/v1/signals?limit=5`. Read-only, localhost only.
- Evaluator on a copy: `go run ./cmd/evaluate -db ~/spike/<copy>.db -fetch=false -redo -model gemini:gemini-3.5-flash-lite`
- The Go setting `CGO_ENABLED=0` is on. Everything is pure Go and uses the modernc SQLite driver.

## Data files (in `~/spike/`, ignored by git)
- The LIVE database is `~/spike/collector.db` **on the VM**. Never run experiments, `-redo` runs or hand migrations on it without asking. For a fresh copy: `ssh stonks-vps "sqlite3 ~/spike/collector.db '.backup /tmp/live.db'" && scp stonks-vps:/tmp/live.db ~/spike/<name>.db`.
- `~/spike/collector.db` on the laptop is frozen at the cutover (3 Dec 2026 22:55 IST). Don't treat it as live.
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
