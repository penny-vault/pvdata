# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [0.13.1] - 2027-01-01

### Fixed

- `pvdata subscriptions import` restores subscriptions that have no settings, such as Survey of Consumer Finances. Before, they failed to import.

## [0.13.0] - 2027-01-01

### Added

- The new Survey of Consumer Finances provider (`scf`) stores net worth percentiles of United States households for every Federal Reserve survey since 1989, for all households, by age, and by occupation. Values are in both survey-year and inflation-adjusted dollars. Each row also has its group's average net worth and the number of families surveyed. New surveys load automatically once the Federal Reserve publishes them.
- Create the `wealth_percentiles` view with `pvdata publish` after the first run.

## [0.12.4] - 2026-12-22

### Fixed

- PV Analytics Calculator keeps the past scores of funds that have since been delisted. Before, recalculating earlier months removed them.

## [0.12.3] - 2026-12-20

### Changed

- PV Analytics Calculator starts in January 2008 and no longer calculates earlier months.

## [0.12.2] - 2026-12-20

### Changed

- The `pvanalytics` provider is now PV Analytics Calculator (`pv-analytics-calculator`). Its one dataset, Analytics, covers every calculation, and you choose which ones to run with checkboxes. Style and Size is the first. All of a subscription's calculations are stored in one table. If you have a Style and Size subscription, delete it and subscribe again, because it can no longer run.
- The website shows provider names instead of their internal keys when you create a subscription, and asks for settings that belong to a single dataset.

### Fixed

- The website footer shows the release version, such as `v0.12.1`, instead of a commit hash.
- Runs started with `pvdata run` show as running on the website, with their record count, and as cancelled if you stop them early. Before, they appeared only once they had finished.

## [0.12.1] - 2026-12-19

### Changed

- SEC Fund Holdings now stores fund holdings as index snapshots, the same way index constituents are stored, so funds and indexes can be read together from `indices_snapshot`. Each fund ticker has one snapshot per report date that lists every security it held, with its ticker, FIGI, and weight. The `fund_portfolios` and `fund_holdings` tables are gone.
- If you already have a SEC Fund Holdings subscription, delete it before upgrading, then subscribe again. Add the new subscription to your published `indices_snapshot` view with `pvdata publish` after its first run.
- Derivatives and securities without a FIGI are no longer stored. Short positions have a negative weight.
- Style and Size reads fund holdings from `indices_snapshot`. It uses the latest snapshot on or before each month end, and no longer waits for the date the fund filed it.

### Fixed

- Fund holdings in large companies such as Apple, Micron, Johnson & Johnson, Intel, and Exxon are now matched to your assets. When no asset has a holding's CUSIP, it is looked up on OpenFIGI, the asset is found by its FIGI, and the CUSIP is saved on the asset for next time.
- Fund holdings that are reported with an ISIN but no CUSIP, such as many positions in Chubb, Garmin, and UBS, are now matched to your assets by ISIN. Those that are not in your assets, mostly stocks that trade only abroad, are left out.
- Assets now store their ISIN when a fund reports it, so it can be used to find them.
- Refreshing an asset no longer erases its stored CUSIPs and ISINs when the new data has none.
- Massive Stock Tickers no longer marks stocks inactive while they are still trading, as happened to Royal Caribbean and Medtronic, and makes such stocks active again on the next run. An asset is active when at least two of these agree: Massive lists it, Nasdaq's daily symbol files list it, and Tiingo shows it traded in the last five trading days.
- An asset that is no longer listed becomes inactive right away when Massive gives its end date, and otherwise after 14 days in a row. It now always gets an end date. If one of the three sources cannot be read, assets that depend on it keep their status. The Tiingo check needs a Tiingo subscription.
- Stocks on the Texas Stock Exchange and NYSE Arca now show their exchange the next time they are refreshed.

## [0.12.0] - 2026-12-19

### Added

- A new SEC Fund Holdings subscription (`sec-fund-holdings`) collects the positions of the mutual funds, ETFs, and closed-end funds in your library from SEC Form N-PORT, with history back to September 2019. Funds report once per fiscal quarter, about 60 days after it ends. New filings are picked up as they appear on EDGAR.
- Each position has its CUSIP, ISIN, balance, dollar value, and percent of net assets, and is linked to the matching asset in your library when there is one. Stocks, funds, cash-like holdings, and derivatives are included. Bonds, loans, and asset-backed securities are left out to save space, but `num_holdings` still counts them. Derivatives are never linked to an asset, so an option on a stock does not count as owning it.
- Share classes of the same fund, such as VTI and VTSAX, share one portfolio. When a fund amends a report, the new one replaces it.
- A fund's positions do not always add up to 100% of its net assets. Bonds and loans are not stored, many funds report cash separately, which is stored in `cash_not_in_holdings`, and leveraged funds, funds that lend securities, and funds that sell short can be far above or below 100%.
- After each run, the log shows how many positions matched an asset and lists a sample of the funds that have no holdings. Money market funds do not file this form.
- Create the `fund_portfolios` and `fund_holdings` views with `pvdata publish` after the first run. After adding funds to your library, run with `--lookback` to fill in their history.
- A new Style and Size subscription (`pvanalytics`) scores every US common stock at each month end. The size score is below 100 for small companies, 100 to 200 for mid-size, and above 200 for large. The style score is below 100 for value stocks, 100 to 200 for core, and above 200 for growth. The value and growth scores behind it are stored too.
- Mutual funds, ETFs, and closed-end funds get the same scores from the stocks they hold, including stocks held through other funds. `coverage` says how much of the fund could be scored. For funds, a style score below 125 is value and above 175 is growth.
- Scores use only what was public on each date, including company reports and fund holdings. ADRs and stocks that trade only abroad are not scored. A foreign company whose common stock is listed directly on a US exchange is scored like a US one.
- Style and Size reads your published `assets`, `eod`, `estimates`, `fund_holdings`, `fund_portfolios`, `fundamentals`, and `metrics` views, so publish those first. Create the `analytics` view with `pvdata publish` after the first run. Each run also recalculates the two latest month ends, to use filings and estimates that arrived late. If you load older history into those views later, run with `--lookback` to recalculate the scores.

## [0.11.3] - 2026-12-14

### Fixed

- Massive Stock Tickers now spreads its daily asset refreshes across all tickers. Each run refreshes at most 100 stored assets, and because Massive marks nearly every ticker as updated at the same moment each day, the run could keep refreshing the same ones, so corrections such as a relisted ticker becoming active again could wait indefinitely. When the pending updates are all within a few days of each other, the run now picks them in random order.

## [0.11.2] - 2026-12-14

### Fixed

- Commodity, currency, and crypto trusts such as GLD, IAU, SLV, and USO, and single-stock ETFs, no longer get marked inactive. Massive lists these as exchange traded vehicles and single-security ETFs, which the Massive Stock Tickers subscription did not read, so they dropped out of the active list after 14 days. They are now read and stored as ETFs.

## [0.11.1] - 2026-12-13

### Fixed

- Fund Fees no longer stores another company's expenses as an ETF's expense ratio. When an ETF's ticker used to belong to a different company, its SEC identifier could still point at that company, and its annual report expenses were saved as the ETF's expense ratio (seen for MCVT and SCA). Fund Fees now reads a filer's SEC documents only when the filer's name matches the fund's name, and the coverage summary counts the funds skipped this way.

## [0.11.0] - 2026-12-13

### Added

- A new Fund Fees subscription collects fund fees from SEC EDGAR: net and gross expense ratio, maximum front and deferred loads, and redemption fee, along with the date each fee took effect, when it was filed, and the SEC filing it came from. History is kept, so you can see how a fund's fees changed over time.
- Mutual funds and ETFs get fees from their prospectus fee tables. Gold, silver, and oil trusts such as GLD, IAU, SLV, and USO get an expense ratio computed from their annual and quarterly reports. SPY, DIA, and MDY get their history from each prospectus they filed, back to 2005 for SPY. Closed-end funds that tag their fee tables are covered from 2026 on, including interest expense on borrowings as its own column. ETNs are not covered.
- After each run, the log shows how many funds were covered by each source and lists a sample of the tickers that were missed.
- Create the `fund_fees` view with `pvdata publish` after the first run. Expense ratios computed for trusts are dated at the start of the fiscal year but filed months later, so point-in-time queries should filter on the `filed` column.

## [0.10.0] - 2026-12-06

### Changed

- `adj_close` in EOD tables is now stored as a floating-point number instead of a decimal with four places. Assets with many reverse splits (such as TOPS) no longer fail with a numeric overflow, and very small adjusted prices are no longer rounded to zero.
- Upgrading converts the `adj_close` column in every EOD table when `pvdata serve` starts. Large tables take a while to convert, the `eod` view cannot be read until it finishes, and the conversion needs free disk space about the size of the largest EOD table. The first EOD run afterward updates nearly every row once.
- EOD runs now update only the adjusted prices that changed, instead of rewriting every row on every run.

### Fixed

- If adjusting prices fails for one asset, the remaining assets are still adjusted. The run still fails and logs each asset that could not be adjusted.
- Tiingo and Sharadar logs no longer include your API key in request URLs.

## [0.9.1] - 2026-12-06

### Fixed

- Adjusted close prices in `eod` now account for dividends and splits recorded in every table the view combines. Previously `adj_close` dropped sharply on 2026-04-24 even when the price was flat, and older history for some tickers (such as SPY, TIP, and VEA) ignored dividends paid after December 2025, so returns measured across those dates came out too low. Prices are corrected on the first EOD run after upgrading. EOD runs now take longer, because adjusted prices are recomputed over each asset's full history.

## [0.9.0] - 2026-12-06

### Added

- Tables `sec_fee_rates` and `finra_taf_rates` hold the SEC Section 31 fee and the FINRA Trading Activity Fee on stock sales, seeded with the 2026 rates. pvbt reads them to charge these fees in backtests.

## [0.8.2] - 2026-12-05

### Fixed

- Subscription record counts are updated again after runs on subscriptions with more than about 2.1 billion records, such as Massive 1-Minute Bars. Previously every run logged "failed to update subscription stats" and the subscription's total records and last run were never recorded.

## [0.8.1] - 2026-12-05

### Fixed

- `pvdata serve` now picks up subscriptions enabled, disabled, or rescheduled outside the web UI (for example with `pvdata enable`) within a minute. Previously a subscription enabled that way never ran on its schedule until the server restarted.
- Massive Stock Tickers runs now also refresh assets that have no listed date, so new listings get their listed date once Massive publishes it. Assets missing branding or a listed date are picked at random each run, so ones that never get these fields no longer take every refresh slot.
- Massive 1-Minute Bars runs now honor `--end-date` and start on `--start-date`. Previously they ignored `--end-date` and always ran through today, and started one day before `--start-date`.

## [0.8.0] - 2026-12-05

### Changed

- Intraday minute bars now store prices and volume as exact decimals with six decimal places instead of floating-point numbers. New intraday tables take about 45% less disk space. Values with more than six decimal places are rounded to six, and a bar with a value that is not a finite number fails the run instead of being saved.
- Intraday tables now merge each year an hour after its last write, so bars imported more than once (by a backfill or a rerun) no longer stay duplicated.
- Intraday tables created by an earlier version still have floating-point columns, and saves into them will fail. Convert each existing intraday table to the new column types before upgrading.
- pvbt 0.14.1 or later is required to read intraday bars from the new tables.

## [0.7.3] - 2026-12-04

### Changed

- Building pvdata from source now requires Go 1.27.

### Fixed

- Runs are now marked as failed when any of their observations could not be saved, so the run history and Healthchecks.io report the failure. Previously the save errors were only logged and the run still reported success; intraday minute bars, for example, were rejected by a full ClickHouse disk while every run appeared successful.
- Zacks ratings are now stored only when a security's rating changes. Previously almost every security got a new rating row every day, while some changed ratings were skipped.
- Zacks screener runs no longer continue after a failed login, which made them time out waiting for the saved screen. A failed login now fails the run immediately, and every failed run logs the page it was on and saves a screenshot to `zacks.screenshot_directory` (default: a `pvdata-zacks` folder in the system temp directory).
- pvdata no longer crashes when the Playwright browser driver is not installed; the Zacks or Nasdaq run fails with an error instead.

## [0.7.2] - 2026-12-02

### Changed

- PermID backfill now runs only during asset runs, performed by each asset provider (Massive `Stock Tickers`, EODHD `Stock Tickers`, Sharadar `Tickers`, Tiingo `Stock Tickers`, iShares holdings) for the asset table it owns. Previously a blanket backfill ran after every successful subscription run, so EOD, fundamentals, ratings, and other non-asset runs spent Refinitiv PermID API quota for no reason. Those runs no longer touch the PermID API.

### Fixed

- Index universes no longer include an asset before its listing date, or on or after its delisting date.

## [0.7.1] - 2026-06-07

### Fixed

- Asset rows with NULL descriptive fields no longer break delisted detection or branding refresh during Massive Stock Tickers runs.

## [0.7.0] - 2026-05-28

### Added

- New `catalog` provider with a `Historical Asset Catalog` dataset. It reconstructs per-ticker asset lifecycles from the EOD parquet archive and enriches each lifecycle with reference metadata from Massive, SEC, and OpenFIGI. The live Massive `Stock Tickers` feed continues to own today's snapshot and the daily delisted-detection pass; subscribe to `catalog/Historical Asset Catalog` alongside it to maintain a definitive cross-source asset catalog. Requires `parquet_backup_dir` to be set so the EOD archive is available.
- Sharadar TICKERS backstop for the Historical Asset Catalog. Point `sharadarTickersDir` on the catalog subscription at a directory containing Sharadar TICKERS `*.csv.zst` files and, when a lifecycle's first EOD bar sits on the archive's coverage start and Massive's `list_date` is unusable, Sharadar's `first_price_date` is consulted as a second-tier reference. Leave the field blank to disable.

### Changed

- Massive market holidays are now stored under the canonical `market='us'` label. Previously the download wrote one row per `NYSE` and `NASDAQ` exchange, which conflicted with the `market='us'` filter the trading-day calendar already used. **Note:** existing `market_holidays` rows with `market='NYSE'` or `'NASDAQ'` will be orphaned until the next holiday subscription run refreshes them. The `missing_eod` audit check switches to the new label automatically.
- Massive EOD adjusted-close recomputation parallelizes across composite FIGIs through a worker pool. The math, query shape, and UNNEST update are unchanged; large multi-decade post-fetch passes now finish in a fraction of the previous wall time. Tune via `db.adjust_workers` (default 8).

### Fixed

- Healthchecks.io no longer fires premature failure alerts on runs that go on to succeed. The grace baseline now reflects true wall-clock duration — including the save drain, post-fetch hooks (notably Massive EOD's adjusted-close recomputation), and the PermID backfill — and is tuned off the maximum of the last ten successful runs rather than the average, so a single slow tail run lifts the grace for the next schedule instead of being smoothed away.
- Historical Asset Catalog drops bond and exchange-traded note rows by name shape, catching both the compact `coupon%maturity` stamp (e.g. `7.15%38`, `10.25%2029`) and the verbose `<coupon>% ... Notes Due <YYYY>` form Massive uses for exchange-traded debt. Bond ETFs whose names contain `Bond` or `Notes` as descriptive tokens are kept.
- Historical Asset Catalog name-pattern filter no longer drops closed-end funds (Flaherty & Crumrine, John Hancock Preferred Income, Cohen & Steers REIT and Preferred Income) or Latin American ADRs (Banco Bradesco, Ambev, Itaú) whose names describe preferred holdings or the underlying foreign security.
- OpenFIGI rate limiting is coordinated across every worker in a run through a shared limiter and a fleet-wide 429 backoff, so the parallel asset-detail fan-out stops tripping the published cap and producing the cascading throttling that drove repeated retries.

## [0.6.0] - 2026-05-15

### Added

- EODHD ([eodhd.com](https://eodhd.com)) is available as a data provider. Subscribe to `Stock Tickers` for the asset catalog (with optional delisted coverage), `EOD` for end-of-day OHLCV with splits and dividends, or `Intraday 1m` for 1-minute bars on a configured ticker list. Configure your API token under the eodhd provider in `pvdata subscribe`. The new `intraday-bar` data type is partitioned yearly.
- Massive `1-Minute Bars` dataset ingests 1-minute OHLCV from the S3 flat-files endpoint into the `intraday-bar` ClickHouse table, including pre-market and after-hours rows. Subscribe via `pvdata subscribe` and supply your `flatFilesAccessKey` / `flatFilesSecretKey`.
- Massive `1-Minute Bars (Live)` dataset streams real-time AM bars over the Massive websocket. Schedule it with a weekday cron (e.g. `25 3 * * 1-5` America/New_York); each run holds the connection from morning pre-market through 20:35 ET and disconnects cleanly. Stored in the same `intraday-bar` ClickHouse table as the flat-files variant, and ClickHouse `ReplacingMergeTree` de-duplicates streamed bars against the daily reconciliation pass automatically. Configure `apiKey` and optionally `feed` (`real-time` or `delayed`).
- Massive `Daily Market Summary` REST endpoint fills the gap on days when the flat-file has not yet been published, so same-day EOD requests stop returning empty results.
- Optional flat-file and corporate-actions parquet backups. Set `parquet_backup_dir` in the config and Massive EOD / 1-Minute runs will archive each source file (one parquet per trading day) and the REST splits/dividends responses (one parquet per year) under that directory.
- New audit checks run by `pvdata check`:
  - `missing_eod` flags trading days inside a ticker's expected coverage window where no EOD row exists.
  - `eod_provider_consistency` compares OHLCV across every pair of EOD subscriptions and reports per-field disagreements beyond a price (1 cent or 0.01%) or volume (0.5%) tolerance.
- `clickhouse.disabled` config flag opts out of the ClickHouse backend. Subscriptions with mixed Postgres + ClickHouse data types still run; intraday rows are dropped with a single warning at run start instead of failing on flush.
- `pvdata run --start-date YYYY-MM-DD` scopes a run from an absolute date instead of a relative `--lookback` duration. The two flags are mutually exclusive.
- `pvdata run --end-date YYYY-MM-DD` caps the walk at an explicit upper bound, so targeted historical backfills (e.g. a delisted ticker's lifetime) no longer have to re-walk through today.
- `pvdata import` accepts the parquet backups produced when `parquet_backup_dir` is set on Massive `EOD` or `1-Minute Bars` subscriptions. Pass either individual files or a backup root (e.g. `pvdata import --subscription <name> /backups/<slug>`) and every `<YYYY>/<YYYY-MM-DD>.parquet` under it is replayed into the database. EOD imports automatically join each row against the colocated `splits/<YYYY>.parquet` and `dividends/<YYYY>.parquet` so prices land with the same split factor and dividend cash amount the live fetch wrote.
- `pvdata run --asset-workers N` controls the worker count for the Massive asset discovery (historical reference-tickers walk) and the per-ticker details fan-out. Defaults to 32; long backfills that previously serialised through one goroutine now run with the same rate-limit cap but materially shorter wall time. The viper key `massive.asset_walk_workers` also accepts the value.
- `pvdata figi <ticker> <YYYY-MM-DD>` resolves the composite FIGI that was active for a ticker on a specific date, including for since-delisted securities.
- `pvdata` accepts `--cpuprofile` and `--memprofile` flags on every command for ad-hoc CPU and heap profiling.
- Web UI SQL console queries the ClickHouse backend in addition to Postgres, so intraday-bar tables are now reachable from the browser.
- Scheduled subscription runs that finish in a failed state are now retried automatically. The defaults attempt each scheduled run up to six times (one initial try plus five retries) with a five-minute sleep between attempts, so a transient scraper or upstream-API hiccup no longer requires an operator to re-trigger the run by hand. Override the policy in `.pvdata.toml` with `retry.max_attempts` (set to `1` to disable retries) and `retry.delay` (any Go duration string, e.g. `30s`, `2m`, `1h`). Manual `Run Now` triggers are unaffected.

### Changed

- `pvdata run` defaults to headless logging on stderr; pass `--tui` for the interactive run dashboard. Scheduled runs and `pvdata serve` no longer depend on a TTY check.
- `pvdata run` no longer auto-creates published views or prompts when a data type has multiple sources. Manage published views with `pvdata publish`; the run path only re-applies the SQL of views that already exist.
- The Massive EOD pipeline parallelizes splits and dividends pagination, retries HTTP/2 GOAWAY and mid-stream flat-file failures with exponential backoff, and runs the daily flat-file loop concurrently for ranges over ~1 year of trading days (`massive.flatfile_workers` to tune, default 8).
- Massive EOD and 1-Minute runs read the asset universe from the published `assets` view across every provider, with as-of-date listed/delisted gating, so historical bars for since-delisted tickers resolve correctly.
- The Massive subscribe wizard prompts only for the credentials each dataset uses (REST keys for Stock Tickers / Market Holidays / EOD; flat-files keys for EOD / 1-Minute Bars; `apiKey` + `feed` for 1-Minute Bars (Live)).
- The `intraday-bar` ClickHouse schema applies column-specialized codecs (Gorilla + ZSTD on OHLCV, DoubleDelta + ZSTD on `event_date`, ZSTD on the FIGI column) for materially better compression. Existing tables are not migrated; new tables created after upgrade pick up the codecs automatically.
- `intraday-bar` tables now partition by year (previously by month), keeping the ClickHouse part count low at multi-decade horizons. Existing tables are not migrated; new tables pick up the change automatically.
- Intraday ClickHouse inserts run through a writer pool with batched sends. Tune via `clickhouse.intraday_writers` (default 4) and `clickhouse.intraday_queue_depth` (default 8); minute-bar backfills are now throughput-bound instead of round-trip-bound.
- Massive EOD adjusted-close recomputation batches updates per FIGI via UNNEST and emits a 15-second progress heartbeat (processed / total / elapsed / ETA), eliminating the per-row round-trip that dominated wall time on multi-decade backfills.
- PermID enrichment shares a single API budget and rate limiter per run, short-circuits on HTTP 429, preserves already-resolved PermIDs through asset-detail merges, and the per-run inline and backfill budgets are raised to 2000.
- Web UI throttles per-record SSE events and summarizes intraday-bar counts, so the records tab stays responsive during minute-bar streams.
- `pvdata serve` self-heals missing ClickHouse tables on startup so a fresh install (or a backend that was added to an existing subscription) no longer requires a manual `pvdata migrate`.

### Fixed

- The subscriptions list hides "next run" times for inactive subscriptions instead of showing a stale future timestamp.

## [0.5.3] - 2026-05-03

### Added

- iShares index-constituent runs save asset records and daily prices for delisted historical holdings the existing assets table and OpenFIGI cannot identify. The new rows use a synthetic `PVG`-prefixed FIGI so they sort cleanly alongside Bloomberg-issued composites. **Note:** existing iShares subscriptions need to be re-subscribed (or have their `data_types`/`data_tables` extended with `asset-description` and `eod`) for the new rows to land.

### Fixed

- iShares index runs no longer abort an entire index when one historical date contains delisted tickers OpenFIGI cannot resolve. Previously 37 of 38 indexes failed on the first such date and saved nothing for any date; now every date's snapshot and changelog is emitted.

## [0.5.2] - 2026-05-02

### Fixed

- pvindex re-runs rebuild the full history of annual snapshots; previously only the most recent one survived. Re-run with a long lookback to recover.
- Run logs are flushed to the database every five seconds, so a server crash mid-run no longer loses the captured log.

### Changed

- Captured run logs are no longer truncated at 4 MiB.

## [0.5.1] - 2026-05-02

### Changed

- Index snapshots land on fixed calendar dates so re-runs no longer accumulate near-duplicate snapshots.
- `db.max_conns` is configurable (default 25), and connection acquires time out at 30 seconds instead of hanging.

### Removed

- The Nasdaq subscription's `snapshotFrequency` config option; replaced by the fixed annual anchor.

### Fixed

- pvindex skips trading days with incomplete metrics instead of emitting spurious add/remove events.
- Concurrent scheduled runs no longer wedge the server when the connection pool fills.
- Sharadar fundamentals imports no longer drop most historical observations.
- Zacks and Nasdaq scraper log lines now appear in the per-run log viewer.

## [0.5.0] - 2026-04-28

### Added

- Live in-flight runs in the web UI: status chips on the subscriptions list and a run panel with live progress.
- Asset icons and logos shown inline in the data browser.
- Tiingo Stock Tickers can be filtered by asset type at subscription time.
- Editable subscription names.
- Drag-handle reordering for publication sources.
- New-subscription form can auto-create a healthchecks.io monitor.
- Web UI footer shows the running version, build date, and commit hash.

### Changed

- Editing a subscription's schedule applies live: the cron job re-registers and the schedule is pushed to healthchecks.io.

### Fixed

- Newly imported subscriptions no longer fail their first run on a "column already exists" error.
- The persisted run log matches the live SSE stream byte-for-byte.

## [0.4.3] - 2026-04-27

### Added

- The web UI auto-attaches to scheduled runs in flight.
- Per-run log capture with search, level filter, and column sort, retained for 30 days.
- Live log streaming on the run panel while a run is active.
- Healthchecks.io pings at the start, success, and failure of each subscription run.

## [0.4.2] - 2026-04-27

### Added

- `pvdata subscriptions export` and `pvdata subscriptions import` round-trip subscription configurations to and from a TOML file.

### Changed

- FRED imports are incremental (60-day default window) instead of refetching the full history every run.

### Fixed

- Massive Stock Tickers and Market Holidays subscriptions report accurate observation counts and the correct status.

## [0.4.1] - 2026-04-27

### Fixed

- Newly created subscriptions no longer fail their first run with a "column already exists" error. Existing broken subscriptions can be repaired with `UPDATE subscriptions SET schema_version = 1 WHERE id = '<id>'`.
- Playwright defaults to headless mode, so scraping providers work in containers without an X server.

## [0.4.0] - 2026-04-27

### Added

- The web UI's auth config is served at runtime from `GET /config.json`, so the published Docker image works for any OIDC tenant without rebuilding.

### Changed

- Authentication is provider-agnostic. **Migration:** rename `auth.domain` / `auth.client_id` to `auth.issuer`, `auth.jwks_url`, and `auth.audience`.

### Fixed

- `pvdata serve` no longer hangs on shutdown when SSE clients are connected or a subscription is in-flight.

## [0.3.0] - 2026-04-26

### Added

- Tiingo subscriptions accept an `assetTypes` config field to limit the EOD import to specific asset types.

### Fixed

- `pvdata migrate init` runs successfully on a fresh database without a `market_holidays` table.

## [0.2.0] - 2026-04-26

### Added

- Time-partitioned subscription tables for ratings, estimates, consensus, and quotes.

### Changed

- Tiingo waits through rate-limit windows on HTTP 429 instead of failing the import.

## [0.1.0] - 2026-04-26

### Added

- `pvdata serve` — web UI and subscription scheduler in one command.
- `pvdata check` — audits data for missing values, outliers, stale data, and cross-field inconsistencies.
- `pvdata migrate` — applies database migrations without manual SQL.
- Web UI for browsing subscriptions, viewing imported data, and reviewing data quality findings.
- Import from CSV and Parquet files in addition to live provider fetches.
- FIGI resolution for all tickers, including delisted securities.
- `--ticker` and `--figi` flags on `pvdata run` to import data for a single security.
- Subscription lookup by name in addition to UUID.
- Headless mode when no terminal is detected.
- Providers: Tiingo, Sharadar, SEC, iShares, TradingView, Yahoo Finance, FRED, Nasdaq, Zacks.

### Fixed

- Import errors appear on the terminal instead of being silently swallowed.
- `pvdata run` respects the `--lookback` flag for SEC imports.
- SEC fundamentals accuracy improvements across many filer types.

[Unreleased]: https://github.com/penny-vault/pvdata/compare/v0.13.1...HEAD
[0.13.1]: https://github.com/penny-vault/pvdata/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/penny-vault/pvdata/compare/v0.12.4...v0.13.0
[0.12.4]: https://github.com/penny-vault/pvdata/compare/v0.12.3...v0.12.4
[0.12.3]: https://github.com/penny-vault/pvdata/compare/v0.12.2...v0.12.3
[0.12.2]: https://github.com/penny-vault/pvdata/compare/v0.12.1...v0.12.2
[0.12.1]: https://github.com/penny-vault/pvdata/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/penny-vault/pvdata/compare/v0.11.3...v0.12.0
[0.11.3]: https://github.com/penny-vault/pvdata/compare/v0.11.2...v0.11.3
[0.11.2]: https://github.com/penny-vault/pvdata/compare/v0.11.1...v0.11.2
[0.11.1]: https://github.com/penny-vault/pvdata/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/penny-vault/pvdata/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/penny-vault/pvdata/compare/v0.9.1...v0.10.0
[0.9.1]: https://github.com/penny-vault/pvdata/compare/v0.9.0...v0.9.1
[0.9.0]: https://github.com/penny-vault/pvdata/compare/v0.8.2...v0.9.0
[0.8.2]: https://github.com/penny-vault/pvdata/compare/v0.8.1...v0.8.2
[0.8.1]: https://github.com/penny-vault/pvdata/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/penny-vault/pvdata/compare/v0.7.3...v0.8.0
[0.7.3]: https://github.com/penny-vault/pvdata/compare/v0.7.2...v0.7.3
[0.7.2]: https://github.com/penny-vault/pvdata/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/penny-vault/pvdata/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/penny-vault/pvdata/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/penny-vault/pvdata/compare/v0.5.3...v0.6.0
[0.5.3]: https://github.com/penny-vault/pvdata/compare/v0.5.2...v0.5.3
[0.5.2]: https://github.com/penny-vault/pvdata/compare/v0.5.1...v0.5.2
[0.5.1]: https://github.com/penny-vault/pvdata/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/penny-vault/pvdata/compare/v0.4.3...v0.5.0
[0.4.3]: https://github.com/penny-vault/pvdata/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/penny-vault/pvdata/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/penny-vault/pvdata/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/penny-vault/pvdata/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/penny-vault/pvdata/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/penny-vault/pvdata/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/penny-vault/pvdata/releases/tag/v0.1.0
