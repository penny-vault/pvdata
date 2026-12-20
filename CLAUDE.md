# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Build Commands

```bash
make build        # Build pvdata binary (injects version via ldflags)
make install      # go install
make lint         # go fmt, go vet, golangci-lint run
make test         # ginkgo run -race ./...
```

Run a single test suite: `ginkgo run -race ./provider/tiingo/`

Run a specific test: `ginkgo run -race --focus "description text" ./package/`

Integration tests use build tag: `ginkgo run -race --tags=integration ./...`

## Architecture

**CLI**: Cobra commands in `cmd/`. Config via Viper (`.pvdata.toml`, env vars). Key config: `db.url`, `openfigi.apikey`, `healthchecks.apikey`.

**Provider system**: Providers implement the `Provider` interface in `provider/provider.go` and register in `provider/discover.go`. Each provider lives in its own sub-package (e.g., `provider/tiingo/`, `provider/sharadar/`). Providers return data through channels of `data.Observation` records. Some providers also implement `FileImporter` for bulk file-based imports.

**Data layer**: `data/` defines domain types (EOD, Fundamental, Rating, etc.) and a `DataType` registry that maps types to their DB schemas and migrations. `library/` manages subscriptions and DB connections (pgx/v5 + pgxpool). Migrations live in `db/migrations/` and are embedded via golang-migrate.

**TUI**: Built with charm/bubbletea v2. Interactive forms use charm/huh v2.

**Web UI**: Vue 3 + PrimeVue in `web/ui/`. Go backend uses Fiber v3 in `web/`. Frontend is built with Vite and embedded into the Go binary via `go:embed`. Run `make build-ui` to build the frontend, or `make build-all` to build the frontend and the binary. Start the web server and subscription scheduler with `pvdata serve`.

**Data quality**: `checks/` defines a check registry with inline checks (run during imports in `SaveObservations`) and audit checks (run via `pvdata check`). Checks self-register in `checks/register.go` init(). Findings are written to the `data_quality_issues` table. The web UI has a Data Quality page at `/data-quality`. Key config: `healthchecks.data_quality_id` (optional healthcheck ping for `pvdata check`).

**Web scraping**: `playwright_helpers/` wraps playwright-go with stealth evasion injection. To update stealth JS: `npx extract-stealth-evasions@latest` then copy `stealth.min.js` into `playwright_helpers/`.

## Assets

**Scope**: These are left out on purpose. Do not report them as missing or wrongly inactive, and do not add them:

- Over-the-counter stocks. A stock that leaves its exchange for over-the-counter trading is inactive.
- Closed-end funds and exchange-traded notes in the Massive pull (`massiveStockTypes` in `provider/massive/massive.go`).
- Units, warrants, rights, and preferred shares. Massive labels some notes and preferred shares as common stock (`CS`).

**Identity**: A security is identified by its composite FIGI, not its ticker. Tickers get reused by other companies, and a security keeps its FIGI when its ticker changes. Never attach a reused ticker's data to the old FIGI.

**Status**: `active` means the asset is trading now. An inactive asset needs a delisting date. `listed` must never be null. Assets can relist. Take these dates from price bars or reference data, never from `last_updated` or the time of the run.

**Evidence**: Our stored prices stop when an asset is marked inactive, so they cannot show that the status is wrong. Check the source by ticker. Tiingo can keep pricing a stock after it leaves its exchange, so its prices alone do not prove a listing.

**Tickers**: pvdata writes share classes with `/` (`BRK/B`). Providers differ (`BRK.B`, `BRK-B`), so convert before matching.

## Conventions

- Logging: zerolog (`log.Info()`, `log.Error()`, etc.) -- not `fmt.Print` or stdlib `log`
- Testing: Ginkgo v2 + Gomega. Suite files are `*_suite_test.go`. Tests use `Describe`/`It` blocks.
- License: Apache-2.0 SPDX headers on all source files
- Linting: `.golangci.yml` enables `wsl_v5` and `zerologlint` in addition to defaults
