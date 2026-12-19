// Copyright 2024
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package library

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/georgysavva/scany/v2/pgxscan"
	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/penny-vault/pvdata/checks"
	"github.com/penny-vault/pvdata/data"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
)

// ErrClickHouseDisabled is returned by ClickHouse() when the operator
// has explicitly opted out of the ClickHouse backend via the
// clickhouse.disabled config flag. Callers should treat this as a
// hard "do not use" signal rather than a transient failure.
var ErrClickHouseDisabled = errors.New("clickhouse backend is disabled (clickhouse.disabled = true)")

// AcquireTimeout bounds how long Pool.Acquire waits for a free connection
// before failing. The pool deadlocked once when long-running provider
// fetches held all connections; surfacing the wait as an error lets us
// see and fix the saturating call site instead of hanging forever.
const AcquireTimeout = 30 * time.Second

// AcquireWithTimeout wraps Pool.Acquire with AcquireTimeout so callers do
// not need to remember to bound the wait themselves.
func (myLibrary *Library) AcquireWithTimeout(ctx context.Context) (*pgxpool.Conn, error) {
	acquireCtx, cancel := context.WithTimeout(ctx, AcquireTimeout)
	defer cancel()

	return myLibrary.Pool.Acquire(acquireCtx)
}

type Library struct {
	DBUrl string
	Name  string
	Owner string

	Pool *pgxpool.Pool

	// ClickHouse is opened lazily on first call to ClickHouse(). It is the
	// backend for high-cadence types (e.g. 1-minute intraday bars) that
	// would dominate Postgres I/O if stored alongside daily-cadence data.
	chOnce sync.Once
	chConn driver.Conn
	chErr  error
}

// newPool builds a pgxpool with explicit sizing and lifetime knobs. The
// pgx default of MaxConns = max(4, NumCPU) is too small for pvdata: a
// running subscription can hold two connections (one for the provider
// goroutine, one for SaveObservations), so a few concurrent runs
// saturate a 4-conn pool and every subsequent Acquire blocks.
func newPool(ctx context.Context, dbURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return nil, fmt.Errorf("parse pgxpool config: %w", err)
	}

	maxConns := int32(viper.GetInt("db.max_conns"))
	if maxConns <= 0 {
		maxConns = 25
	}

	cfg.MaxConns = maxConns
	cfg.MinConns = 2
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 15 * time.Minute

	return pgxpool.NewWithConfig(ctx, cfg)
}

// Connect to the database configured for the library
func (myLibrary *Library) Connect(ctx context.Context) error {
	if myLibrary.Pool != nil {
		return nil
	}

	pool, err := newPool(context.Background(), myLibrary.DBUrl)
	if err != nil {
		return err
	}

	myLibrary.Pool = pool

	return nil
}

// Close the database pool
func (myLibrary *Library) Close() {
	myLibrary.Pool.Close()

	if myLibrary.chConn != nil {
		if err := myLibrary.chConn.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing clickhouse connection")
		}
	}
}

// IsClickHouseDisabled reports whether the operator has explicitly
// opted out of the ClickHouse backend via the clickhouse.disabled
// config key. When true, every DataType backed by ClickHouse must be
// treated as unusable: subscribes are rejected, runs that would write
// to ClickHouse fail at start, and DROPs against ClickHouse are
// skipped (the tables can't exist if CH was disabled at create time).
func (myLibrary *Library) IsClickHouseDisabled() bool {
	return viper.GetBool("clickhouse.disabled")
}

// ClickHouse returns a lazily-opened ClickHouse connection driven by the
// `clickhouse.url` viper key. The same connection is reused across calls;
// the underlying clickhouse-go driver multiplexes statements internally.
// Returns ErrClickHouseDisabled when clickhouse.disabled is true, or a
// configuration/connection error if the key is unset or the initial
// Ping fails - callers fail loudly rather than silently dropping writes.
func (myLibrary *Library) ClickHouse(ctx context.Context) (driver.Conn, error) {
	if myLibrary.IsClickHouseDisabled() {
		return nil, ErrClickHouseDisabled
	}

	myLibrary.chOnce.Do(func() {
		dsn := viper.GetString("clickhouse.url")
		if dsn == "" {
			myLibrary.chErr = fmt.Errorf("clickhouse.url is not configured")
			return
		}

		opts, err := clickhouse.ParseDSN(dsn)
		if err != nil {
			myLibrary.chErr = fmt.Errorf("parse clickhouse DSN: %w", err)
			return
		}

		conn, err := clickhouse.Open(opts)
		if err != nil {
			myLibrary.chErr = fmt.Errorf("open clickhouse: %w", err)
			return
		}

		if err := conn.Ping(ctx); err != nil {
			myLibrary.chErr = fmt.Errorf("ping clickhouse: %w", err)
			return
		}

		myLibrary.chConn = conn
	})

	return myLibrary.chConn, myLibrary.chErr
}

// NewFromDB creates a new library object with values from the database
func NewFromDB(ctx context.Context, dbURL string) (*Library, error) {
	pool, err := newPool(context.Background(), dbURL)
	if err != nil {
		return nil, err
	}

	myLibrary := Library{
		DBUrl: dbURL,
		Pool:  pool,
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	if err := conn.QueryRow(ctx, "SELECT name, owner FROM library").Scan(&myLibrary.Name, &myLibrary.Owner); err != nil {
		return nil, err
	}

	return &myLibrary, nil
}

// SaveDB creates a new record in the library table for this library
func (myLibrary *Library) SaveDB(ctx context.Context) error {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx, `INSERT INTO library ("name", "owner") VALUES ($1, $2)`, myLibrary.Name, myLibrary.Owner)

	return err
}

// NumSubscriptions returns the total count of subscriptions configured in the database
func (myLibrary *Library) NumSubscriptions(ctx context.Context) (int, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()

	count := 0
	err = conn.QueryRow(ctx, "SELECT count(*) FROM subscriptions WHERE active='t'").Scan(&count)

	return count, err
}

// LastUpdated returns the date that the database was last updated
func (myLibrary *Library) LastUpdated(ctx context.Context) (time.Time, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer conn.Release()

	var lastUpdated time.Time

	err = conn.QueryRow(ctx, "SELECT coalesce(max(last_run), '0001-01-01'::timestamp) FROM subscriptions WHERE active='t'").Scan(&lastUpdated)
	if err != nil {
		return time.Time{}, err
	}

	return lastUpdated, nil
}

// TotalRecords returns the total number of records in the library
func (myLibrary *Library) TotalRecords(ctx context.Context) (int, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()

	count := 0
	err = conn.QueryRow(ctx, "SELECT coalesce(sum(total_records), 0) FROM subscriptions WHERE active='t'").Scan(&count)

	return count, err
}

// TotalSecurities returns the total number of securities in the library
func (myLibrary *Library) TotalSecurities(ctx context.Context) (int, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()

	count := 0
	err = conn.QueryRow(ctx, "SELECT coalesce(sum(total_records), 0) FROM subscriptions WHERE active='t'").Scan(&count)

	return count, err
}

// observationBatchSize is the row count at which buffered metrics and
// fundamentals are flushed via pgx.Batch. A round-trip per batch beats
// a round-trip per row for bulk file imports (Sharadar, etc.). 500 is
// tuned for the Postgres path; ClickHouse benefits from much larger
// batches (see intradayBatchSize).
const observationBatchSize = 500

// intradayBatchSize is the row count at which buffered IntradayBars
// are flushed to ClickHouse via the native batch protocol.
// ClickHouse's MergeTree ingest amortises a fixed per-batch overhead
// (block header, server ack, ReplacingMergeTree part creation) over
// the batch, so small batches turn an otherwise CPU-cheap bulk load
// into a network/round-trip-bound stall — the original 500-row size
// produced ~65ms per Send() on local CH per pprof block profile, so
// bumping it 50x makes minute-bar imports throughput-bound instead.
const intradayBatchSize = 25000

// defaultIntradayWriters is the number of ClickHouse writer goroutines
// SaveObservations spawns to drain the intraday flush queue. Each
// holds one in-flight INSERT, so total concurrency against ClickHouse
// is N.
// Multiple writers are needed because the consumer goroutine fans in
// rows from many download workers, but a single synchronous Send()
// stalls the entire pipeline for the duration of one network round-
// trip — at 24-year minute-bar scale this is the bottleneck.
const defaultIntradayWriters = 4

// defaultIntradayQueueDepth bounds how many full batches may sit
// queued for the writer pool. With writers=4 and depth=8 the steady-
// state in-flight footprint is roughly (writers + depth) * batchSize
// rows ≈ 300k IntradayBar pointers; producers back-pressure naturally
// once the queue fills.
const defaultIntradayQueueDepth = 8

type metricBuffer struct {
	subscriptionID uuid.UUID
	tbl            string
	rows           []*data.Metric
}

type fundamentalBuffer struct {
	subscriptionID uuid.UUID
	tbl            string
	rows           []*data.Fundamental
}

type intradayBuffer struct {
	subscriptionID uuid.UUID
	tbl            string
	rows           []*data.IntradayBar
}

// intradayFlushJob carries a sealed batch from the consumer goroutine
// to a writer in the pool. The slice is owned by the writer once the
// job is sent; the consumer must allocate a fresh slice for the next
// batch rather than reusing capacity, otherwise the writer's Append
// loop races the consumer's appends.
type intradayFlushJob struct {
	subscriptionID uuid.UUID
	tbl            string
	rows           []*data.IntradayBar
}

// intradayWriterCount returns the configured number of ClickHouse
// writer goroutines, falling back to defaultIntradayWriters when the
// `clickhouse.intraday_writers` viper key is unset or non-positive.
func intradayWriterCount() int {
	n := viper.GetInt("clickhouse.intraday_writers")
	if n <= 0 {
		return defaultIntradayWriters
	}

	return n
}

// intradayQueueDepth returns the configured intraday flush-queue
// buffer size, falling back to defaultIntradayQueueDepth when
// `clickhouse.intraday_queue_depth` is unset or non-positive.
func intradayQueueDepth() int {
	n := viper.GetInt("clickhouse.intraday_queue_depth")
	if n <= 0 {
		return defaultIntradayQueueDepth
	}

	return n
}

// SaveObservations continuously reads from the input queue. Observations that
// cannot be stored are counted in failures (which may be nil).
func (myLibrary *Library) SaveObservations(queue <-chan *data.Observation, wg *sync.WaitGroup, validator *checks.InlineValidator, failures *SaveFailures) {
	ctx := context.Background()

	defer wg.Done()

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		log.Panic().Err(err).Msg("cannot acquire database connection")
		return
	}
	defer conn.Release()

	subscriptionList, err := myLibrary.Subscriptions(ctx)
	if err != nil {
		log.Error().Err(err).Msg("could not get list of subscriptions")
	}

	subscriptions := make(map[uuid.UUID]*Subscription, len(subscriptionList))
	for _, sub := range subscriptionList {
		subscriptions[sub.ID] = sub
	}

	metricsBufs := map[uuid.UUID]*metricBuffer{}
	fundamentalsBufs := map[uuid.UUID]*fundamentalBuffer{}
	intradayBufs := map[uuid.UUID]*intradayBuffer{}
	incomplete := incompleteFiles{}

	// Snapshot the disable flag at run start so toggles mid-run cannot
	// land us in a half-committed state. When disabled, intraday rows
	// are dropped without buffering and without contacting ClickHouse;
	// the parquet archive (if any) runs inside the provider Fetch as
	// an independent side-effect so it is unaffected.
	chDisabled := myLibrary.IsClickHouseDisabled()
	if chDisabled {
		log.Warn().Msg("ClickHouse backend disabled; intraday observations will be dropped (parquet backups still run)")
	}

	// Intraday writer pool: N goroutines drain a bounded queue of
	// sealed batches. Decouples the consumer goroutine from each
	// ClickHouse network round-trip, which is the bottleneck on large
	// minute-bar backfills. Skipped entirely when ClickHouse is
	// disabled so we do not leak idle goroutines.
	var (
		intradayJobs chan intradayFlushJob
		intradayWg   sync.WaitGroup
	)

	if !chDisabled {
		intradayJobs = make(chan intradayFlushJob, intradayQueueDepth())

		writers := intradayWriterCount()
		log.Info().Int("writers", writers).Int("queue_depth", cap(intradayJobs)).Int("batch_size", intradayBatchSize).Msg("starting intraday clickhouse writer pool")

		for range writers {
			intradayWg.Go(func() {
				for job := range intradayJobs {
					chConn, chErr := myLibrary.ClickHouse(ctx)
					if chErr != nil {
						log.Error().Err(chErr).Msg("cannot acquire clickhouse connection for intraday flush")
						failures.Add(job.subscriptionID, len(job.rows))

						continue
					}

					if err := data.SaveIntradayBarsBatch(ctx, job.tbl, chConn, job.rows); err != nil {
						log.Error().Err(err).Int("rows", len(job.rows)).Msg("cannot save intraday batch to clickhouse")
						failures.Add(job.subscriptionID, len(job.rows))
					}
				}
			})
		}
	}

	flushMetrics := func(b *metricBuffer) {
		if len(b.rows) == 0 {
			return
		}

		if err := data.SaveMetricsBatch(ctx, b.tbl, conn, b.rows); err != nil {
			log.Error().Err(err).Msg("cannot save metrics batch to database")
			failures.Add(b.subscriptionID, len(b.rows))
		}

		b.rows = b.rows[:0]
	}

	flushFundamentals := func(b *fundamentalBuffer) {
		if len(b.rows) == 0 {
			return
		}

		if err := data.SaveFundamentalsBatch(ctx, b.tbl, conn, b.rows); err != nil {
			log.Error().Err(err).Msg("cannot save fundamentals batch to database")
			failures.Add(b.subscriptionID, len(b.rows))
		}

		b.rows = b.rows[:0]
	}

	// flushIntraday hands the sealed slice to the writer pool and
	// installs a fresh backing array on the buffer. Reusing capacity
	// (b.rows[:0]) is unsafe here: the writer would race the consumer
	// once the next row arrives.
	flushIntraday := func(b *intradayBuffer) {
		if len(b.rows) == 0 {
			return
		}

		if intradayJobs == nil {
			// ClickHouse disabled; drop the batch quietly. The
			// startup log already warned the operator.
			b.rows = b.rows[:0]
			return
		}

		intradayJobs <- intradayFlushJob{subscriptionID: b.subscriptionID, tbl: b.tbl, rows: b.rows}

		b.rows = make([]*data.IntradayBar, 0, intradayBatchSize)
	}

	defer func() {
		for _, b := range metricsBufs {
			flushMetrics(b)
		}

		for _, b := range fundamentalsBufs {
			flushFundamentals(b)
		}

		for _, b := range intradayBufs {
			flushIntraday(b)
		}

		if intradayJobs != nil {
			close(intradayJobs)
			intradayWg.Wait()
		}
	}()

	for elem := range queue {
		subscription, ok := subscriptions[elem.SubscriptionID]
		if !ok {
			log.Error().Str("SubscriptionID", elem.SubscriptionID.String()).Str("SubscriptionName", elem.SubscriptionName).Msg("subscription not found")
			failures.Add(elem.SubscriptionID, 1)

			continue
		}

		var filer data.Filer
		if filerPath, ok := subscription.Config["filer"]; ok {
			filer = FilerFromSpec(filerPath)
			if filer == nil {
				log.Warn().
					Str("SubscriptionName", subscription.Name).
					Str("FilerSpec", filerPath).
					Msg("unrecognised filer scheme; asset binaries will not be uploaded")
			}
		}

		if validator != nil {
			results, block := validator.Validate(ctx, elem)
			if len(results) > 0 {
				if err := checks.SaveResults(ctx, myLibrary.Pool, results, elem.SubscriptionID, uuid.Nil); err != nil {
					log.Error().Err(err).Msg("failed to save check results")
				}

				for _, r := range results {
					log.Warn().
						Str("check", r.CheckName).
						Str("severity", r.Severity.String()).
						Str("ticker", r.Ticker).
						Str("dimension", r.Dimension).
						Str("field", r.Field).
						Msg(r.Message)
				}
			}

			if block {
				blockedTicker := elem.SubscriptionName
				blockedDimension := ""

				if len(results) > 0 {
					blockedTicker = results[0].Ticker
					blockedDimension = results[0].Dimension
				}

				log.Error().
					Str("ticker", blockedTicker).
					Str("dimension", blockedDimension).
					Str("subscription", elem.SubscriptionName).
					Msg("observation blocked by inline check")

				continue
			}
		}

		if elem.AssetObject != nil && subscription.DataTablesMap[data.AssetKey] != "" {
			if filer != nil {
				err := elem.AssetObject.SaveFiles(ctx, filer)
				if err != nil {
					log.Error().Err(err).Msg("cannot save asset files")
					failures.Add(subscription.ID, 1)

					continue
				}
			}

			if err := elem.AssetObject.SaveDB(ctx, subscription.DataTablesMap[data.AssetKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save asset to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.CustomObject != nil && subscription.DataTablesMap[data.CustomKey] != "" {
			if err := elem.CustomObject.SaveDB(ctx, subscription.DataTablesMap[data.CustomKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save custom data to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.EconomicIndicator != nil && subscription.DataTablesMap[data.EconomicIndicatorKey] != "" {
			if err := elem.EconomicIndicator.SaveDB(ctx, subscription.DataTablesMap[data.EconomicIndicatorKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save economic indicator to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.FundFee != nil && subscription.DataTablesMap[data.FundFeeKey] != "" {
			if err := elem.FundFee.SaveDB(ctx, subscription.DataTablesMap[data.FundFeeKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save fund fees to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.AnalyticSnapshot != nil && subscription.DataTablesMap[data.AnalyticKey] != "" {
			if err := elem.AnalyticSnapshot.SaveDB(ctx, subscription.DataTablesMap[data.AnalyticKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save analytics to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.FundPortfolio != nil {
			if err := elem.FundPortfolio.SaveDB(ctx, subscription.DataTablesMap[data.FundPortfolioKey],
				subscription.DataTablesMap[data.FundHoldingKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save fund portfolio to database")
				failures.Add(subscription.ID, 1)
				incomplete.add(subscription.ID, elem.FundPortfolio)
			}
		}

		if elem.FundPortfolioLoad != nil && subscription.DataTablesMap[data.FundPortfolioKey] != "" {
			label := elem.FundPortfolioLoad.Label

			if incomplete.has(subscription.ID, label) {
				log.Warn().Str("File", label).Msg("some fund portfolios were not saved; the file will be read again next run")
			} else if err := elem.FundPortfolioLoad.SaveDB(ctx, subscription.DataTablesMap[data.FundPortfolioKey], conn); err != nil {
				log.Error().Err(err).Str("File", label).Msg("cannot record loaded file; it will be read again next run")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.EodQuote != nil && subscription.DataTablesMap[data.EODKey] != "" {
			if err := elem.EodQuote.SaveDB(ctx, subscription.DataTablesMap[data.EODKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save eod quote to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.Fundamental != nil && subscription.DataTablesMap[data.FundamentalsKey] != "" {
			tbl := subscription.DataTablesMap[data.FundamentalsKey]

			buf, ok := fundamentalsBufs[subscription.ID]
			if !ok {
				buf = &fundamentalBuffer{subscriptionID: subscription.ID, tbl: tbl, rows: make([]*data.Fundamental, 0, observationBatchSize)}
				fundamentalsBufs[subscription.ID] = buf
			}

			buf.rows = append(buf.rows, elem.Fundamental)

			if len(buf.rows) >= observationBatchSize {
				flushFundamentals(buf)
			}
		}

		if elem.IndexSnapshot != nil && subscription.DataTablesMap[data.IndexSnapshotKey] != "" {
			if err := elem.IndexSnapshot.SaveDB(ctx, subscription.DataTablesMap[data.IndexSnapshotKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save index snapshot to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.IndexChange != nil && subscription.DataTablesMap[data.IndexChangelogKey] != "" {
			if err := elem.IndexChange.SaveDB(ctx, subscription.DataTablesMap[data.IndexChangelogKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save index change to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.IntradayBar != nil && subscription.DataTablesMap[data.IntradayKey] != "" && !chDisabled {
			tbl := subscription.DataTablesMap[data.IntradayKey]

			buf, ok := intradayBufs[subscription.ID]
			if !ok {
				buf = &intradayBuffer{subscriptionID: subscription.ID, tbl: tbl, rows: make([]*data.IntradayBar, 0, intradayBatchSize)}
				intradayBufs[subscription.ID] = buf
			}

			buf.rows = append(buf.rows, elem.IntradayBar)

			if len(buf.rows) >= intradayBatchSize {
				flushIntraday(buf)
			}
		}

		if elem.MarketHoliday != nil && subscription.DataTablesMap[data.MarketHolidaysKey] != "" {
			if err := elem.MarketHoliday.SaveDB(ctx, subscription.DataTablesMap[data.MarketHolidaysKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save market holiday to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.Metric != nil && subscription.DataTablesMap[data.MetricKey] != "" {
			tbl := subscription.DataTablesMap[data.MetricKey]

			buf, ok := metricsBufs[subscription.ID]
			if !ok {
				buf = &metricBuffer{subscriptionID: subscription.ID, tbl: tbl, rows: make([]*data.Metric, 0, observationBatchSize)}
				metricsBufs[subscription.ID] = buf
			}

			buf.rows = append(buf.rows, elem.Metric)

			if len(buf.rows) >= observationBatchSize {
				flushMetrics(buf)
			}
		}

		if elem.Rating != nil && subscription.DataTablesMap[data.RatingKey] != "" {
			if err := elem.Rating.SaveDB(ctx, subscription.DataTablesMap[data.RatingKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save rating to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.Consensus != nil && subscription.DataTablesMap[data.ConsensusKey] != "" {
			if err := elem.Consensus.SaveDB(ctx, subscription.DataTablesMap[data.ConsensusKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save consensus to database")
				failures.Add(subscription.ID, 1)
			}
		}

		if elem.Estimate != nil && subscription.DataTablesMap[data.EstimateKey] != "" {
			if err := elem.Estimate.SaveDB(ctx, subscription.DataTablesMap[data.EstimateKey], conn); err != nil {
				log.Error().Err(err).Msg("cannot save estimate to database")
				failures.Add(subscription.ID, 1)
			}
		}
	}
}

// Subscriptions returns an array of subscription objects
func (myLibrary *Library) Subscriptions(ctx context.Context) ([]*Subscription, error) {
	var subscriptions []*Subscription

	// get nyc timezone
	nyc, err := time.LoadLocation("America/New_York")
	if err != nil {
		log.Panic().Err(err).Msg("could not load timezone")
	}

	scheduler, err := gocron.NewScheduler(
		gocron.WithLocation(nyc),
	)
	if err != nil {
		log.Panic().Err(err).Msg("could not create scheduler")
	}

	scheduler.Start()

	err = pgxscan.Select(ctx, myLibrary.Pool, &subscriptions,
		`SELECT id, name, provider, dataset, config, data_tables, data_types, total_records,
num_records_last_import, total_securities, num_securities_last_import,
coalesce(first_obs_date, '0001-01-01'::timestamp) as first_obs_date,
coalesce(last_obs_date, '0001-01-01'::timestamp) as last_obs_date, schedule, health_check_id,
coalesce(last_run, '0001-01-01'::timestamp) as last_run,
coalesce((SELECT status FROM run_history rh WHERE rh.subscription_id = subscriptions.id
          ORDER BY start_time DESC LIMIT 1), '') as last_run_status,
active, schema_version, created_on,
created_by FROM subscriptions`)
	for _, sub := range subscriptions {
		sub.Library = myLibrary

		sub.DataTablesMap = make(map[string]string, len(sub.DataTables))
		for idx, dataType := range sub.DataTypes {
			sub.DataTablesMap[dataType] = sub.DataTables[idx]
		}

		if sub.Schedule == "" || !sub.Active {
			continue
		}

		job, err := scheduler.NewJob(gocron.CronJob(sub.Schedule, false), gocron.NewTask(func() {}))
		if err != nil {
			log.Warn().Err(err).Str("schedule", sub.Schedule).Str("subscription", sub.Name).Msg("could not create cron job")
			continue
		}

		sub.NextRun, err = job.NextRun()
		if err != nil {
			log.Warn().Err(err).Msg("could not get next run time")
			continue
		}

		sub.NextRunHuman = strings.Replace(time.Until(sub.NextRun).Round(time.Minute).String(), "0s", "", 1)
	}

	if shutdownErr := scheduler.Shutdown(); shutdownErr != nil {
		log.Warn().Err(shutdownErr).Msg("error shutting down scheduler")
	}

	return subscriptions, err
}

// SubscriptionFromID fetches a subscription from the library with the given ID
func (myLibrary *Library) SubscriptionFromID(ctx context.Context, id string) (*Subscription, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	subscription := &Subscription{
		Library: myLibrary,
	}

	// Try UUID prefix match first
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT id, name, provider, dataset, config,
	data_tables, data_types, total_records, num_records_last_import, total_securities,
	num_securities_last_import, coalesce(first_obs_date, '0001-01-01'::timestamp) as first_obs_date,
	coalesce(last_obs_date, '0001-01-01'::timestamp) as last_obs_date,
	schedule, health_check_id, coalesce(last_run, '0001-01-01'::timestamp) as last_run,
	coalesce((SELECT status FROM run_history rh WHERE rh.subscription_id = subscriptions.id
	          ORDER BY start_time DESC LIMIT 1), '') as last_run_status,
	active,
	schema_version, created_on, created_by FROM subscriptions WHERE id::text like '%s%%' LIMIT 1`, id))
	if err != nil {
		return nil, err
	}

	err = pgxscan.ScanOne(subscription, rows)
	if err == nil {
		subscription.DataTablesMap = make(map[string]string, len(subscription.DataTables))
		for idx, dataType := range subscription.DataTypes {
			subscription.DataTablesMap[dataType] = subscription.DataTables[idx]
		}

		return subscription, nil
	}

	// Fallback: try case-insensitive name match
	rows, err = conn.Query(ctx, `SELECT id, name, provider, dataset, config,
	data_tables, data_types, total_records, num_records_last_import, total_securities,
	num_securities_last_import, coalesce(first_obs_date, '0001-01-01'::timestamp) as first_obs_date,
	coalesce(last_obs_date, '0001-01-01'::timestamp) as last_obs_date,
	schedule, health_check_id, coalesce(last_run, '0001-01-01'::timestamp) as last_run,
	coalesce((SELECT status FROM run_history rh WHERE rh.subscription_id = subscriptions.id
	          ORDER BY start_time DESC LIMIT 1), '') as last_run_status,
	active,
	schema_version, created_on, created_by FROM subscriptions WHERE lower(name) = lower($1) LIMIT 1`, id)
	if err != nil {
		return nil, err
	}

	err = pgxscan.ScanOne(subscription, rows)
	if err != nil {
		return nil, fmt.Errorf("subscription not found (tried ID prefix and name match): %s", id)
	}

	subscription.DataTablesMap = make(map[string]string, len(subscription.DataTables))
	for idx, dataType := range subscription.DataTypes {
		subscription.DataTablesMap[dataType] = subscription.DataTables[idx]
	}

	return subscription, nil
}
