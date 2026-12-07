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
package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
	"golang.org/x/time/rate"
)

// EodRow holds the fields needed to compute adjusted close prices.
type EodRow struct {
	Close       float64
	Dividend    float64
	SplitFactor float64
	AdjClose    float64
}

// ComputeAdjustedClose implements CRSP dividend/split adjustment.
// Rows must be in reverse chronological order (newest first).
// See: http://crsp.org/products/documentation/crsp-calculations
func ComputeAdjustedClose(rows []EodRow) []EodRow {
	adjustFactor := 1.0
	for i := range rows {
		rows[i].AdjClose = rows[i].Close / adjustFactor
		if rows[i].Close > 0 {
			adjustFactor *= (1 + (rows[i].Dividend / rows[i].Close)) * rows[i].SplitFactor
		} else {
			adjustFactor = 1.0
		}
	}

	return rows
}

// PurgeExpiredData is a PostFetch hook that deletes rows older than the
// dataset's TTL from all of the subscription's data tables. The TTL is
// retrieved from the dataset configuration via the subscription's provider.
func PurgeExpiredData(ctx context.Context, subscription *library.Subscription) error {
	subProvider, ok := Map[subscription.Provider]
	if !ok {
		return nil
	}

	subDataset, ok := subProvider.Datasets()[subscription.Dataset]
	if !ok || subDataset.TTL == 0 {
		return nil
	}

	cutoff := time.Now().Add(-subDataset.TTL)

	conn, err := subscription.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for purge: %w", err)
	}
	defer conn.Release()

	for _, tableName := range subscription.DataTables {
		tag, err := conn.Exec(ctx,
			fmt.Sprintf("DELETE FROM %s WHERE event_date < $1", tableName),
			cutoff,
		)
		if err != nil {
			log.Error().Err(err).Str("Table", tableName).Msg("purge expired data failed")
			continue
		}

		if tag.RowsAffected() > 0 {
			log.Info().Str("Table", tableName).Int64("Deleted", tag.RowsAffected()).Time("Cutoff", cutoff).Msg("purged expired data")
		}
	}

	return nil
}

// adjustEodWorkerCount returns the parallelism used by AdjustEodPrices.
// Override via db.adjust_workers. Default 8 — comfortably under the
// 25-conn pool default so other queries are not starved.
func adjustEodWorkerCount() int {
	n := viper.GetInt("db.adjust_workers")
	if n <= 0 {
		return 8
	}

	return n
}

// SourcedEodRow is one EOD row tagged with the table it was read from.
type SourcedEodRow struct {
	Table     string
	EventDate time.Time
	EodRow
}

// StitchEodSources merges rows read from each source of a published view
// into one newest-first history. Rows outside a source's date window are
// dropped; when two sources hold the same date, the earlier source wins.
func StitchEodSources(sources []data.ViewSource, rowsByTable map[string][]SourcedEodRow) []SourcedEodRow {
	seen := make(map[time.Time]bool)

	var stitched []SourcedEodRow

	for _, src := range sources {
		for _, r := range rowsByTable[src.TableName] {
			if src.FromDate != nil && r.EventDate.Before(*src.FromDate) {
				continue
			}

			if src.UntilDate != nil && !r.EventDate.Before(*src.UntilDate) {
				continue
			}

			if seen[r.EventDate] {
				continue
			}

			seen[r.EventDate] = true
			r.Table = src.TableName
			stitched = append(stitched, r)
		}
	}

	sort.SliceStable(stitched, func(i, j int) bool {
		return stitched[i].EventDate.After(stitched[j].EventDate)
	})

	return stitched
}

// sourceWindowClause returns the SQL date filter for a view source, with
// placeholders numbered from firstArg.
func sourceWindowClause(src data.ViewSource, firstArg int) (string, []any) {
	var (
		clause string
		args   []any
	)

	if src.FromDate != nil {
		clause += fmt.Sprintf(" AND event_date >= $%d", firstArg+len(args))
		args = append(args, *src.FromDate)
	}

	if src.UntilDate != nil {
		clause += fmt.Sprintf(" AND event_date < $%d", firstArg+len(args))
		args = append(args, *src.UntilDate)
	}

	return clause, args
}

// adjustEodFigi runs the CRSP adjustment for a single figi over every
// source of the view, then writes each adj_close back to the table the
// row came from. Each call acquires its own pool connection so callers
// may invoke it concurrently.
func adjustEodFigi(ctx context.Context, lib *library.Library, sources []data.ViewSource, figi string) error {
	conn, err := lib.AcquireWithTimeout(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for %s: %w", figi, err)
	}
	defer conn.Release()

	rowsByTable := make(map[string][]SourcedEodRow, len(sources))

	for _, src := range sources {
		window, windowArgs := sourceWindowClause(src, 2)

		rows, err := conn.Query(ctx,
			fmt.Sprintf("SELECT event_date, close, dividend, split_factor FROM %s WHERE composite_figi = $1%s",
				src.TableName, window),
			append([]any{figi}, windowArgs...)...)
		if err != nil {
			return fmt.Errorf("query %s for %s: %w", src.TableName, figi, err)
		}

		for rows.Next() {
			var r SourcedEodRow
			if err := rows.Scan(&r.EventDate, &r.Close, &r.Dividend, &r.SplitFactor); err != nil {
				rows.Close()
				return fmt.Errorf("scan %s row for %s: %w", src.TableName, figi, err)
			}

			rowsByTable[src.TableName] = append(rowsByTable[src.TableName], r)
		}

		rows.Close()

		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate %s rows for %s: %w", src.TableName, figi, err)
		}
	}

	records := StitchEodSources(sources, rowsByTable)
	if len(records) == 0 {
		return nil
	}

	eodRows := make([]EodRow, len(records))
	for i, r := range records {
		eodRows[i] = r.EodRow
	}

	ComputeAdjustedClose(eodRows)

	type update struct {
		dates []time.Time
		adjs  []float64
	}

	updates := make(map[string]*update)

	for i, r := range records {
		u, ok := updates[r.Table]
		if !ok {
			u = &update{}
			updates[r.Table] = u
		}

		u.dates = append(u.dates, r.EventDate)
		u.adjs = append(u.adjs, eodRows[i].AdjClose)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin adj_close update for %s: %w", figi, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	for table, u := range updates {
		if _, err := tx.Exec(ctx,
			fmt.Sprintf(`UPDATE %s SET adj_close = u.adj
			FROM unnest($1::date[], $2::float8[]) AS u(d, adj)
			WHERE composite_figi = $3 AND event_date = u.d
			  AND adj_close IS DISTINCT FROM u.adj`, table),
			u.dates, u.adjs, figi); err != nil {
			return fmt.Errorf("batch update adj_close in %s for %s: %w", table, figi, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit adj_close update for %s: %w", figi, err)
	}

	return nil
}

// eodAdjustmentSources returns the sources adj_close must be computed over
// for tableName: the sources of the published EOD view that contains it,
// or the table alone when no view does.
func eodAdjustmentSources(ctx context.Context, lib *library.Library, tableName string) ([]data.ViewSource, error) {
	views, err := library.LoadPublishedViews(ctx, lib.Pool)
	if err != nil {
		return nil, fmt.Errorf("load published views: %w", err)
	}

	var matched []*library.PublishedView

	for _, pv := range views {
		if pv.DataTypeKey != data.EODKey {
			continue
		}

		for _, src := range pv.Sources {
			if src.TableName == tableName {
				matched = append(matched, pv)
				break
			}
		}
	}

	switch len(matched) {
	case 0:
		return []data.ViewSource{{TableName: tableName}}, nil
	case 1:
		return matched[0].Sources, nil
	default:
		names := make([]string, len(matched))
		for i, pv := range matched {
			names[i] = pv.ViewName
		}

		return nil, fmt.Errorf("table %s is in more than one published EOD view (%s); adj_close can only follow one", tableName, strings.Join(names, ", "))
	}
}

// AdjustEodPrices is a PostFetch hook that computes adjusted close prices.
// When the subscription's EOD table is part of a published view, adj_close
// is computed over all of the view's sources together, because it depends
// on every later dividend and split, including those in other tables.
// Figis are processed concurrently by a worker pool; each worker takes its
// own pool connection. Worker count is configurable via db.adjust_workers.
func AdjustEodPrices(ctx context.Context, subscription *library.Subscription) error {
	tableName := subscription.DataTablesMap[data.EODKey]
	if tableName == "" {
		return nil
	}

	log.Info().Str("Table", tableName).Msg("adjusting EOD prices")

	sources, err := eodAdjustmentSources(ctx, subscription.Library, tableName)
	if err != nil {
		return err
	}

	figis, err := loadDistinctFigis(ctx, subscription.Library, sources)
	if err != nil {
		return err
	}

	if len(figis) == 0 {
		log.Info().Str("Table", tableName).Msg("no figis to adjust")
		return nil
	}

	workers := min(adjustEodWorkerCount(), len(figis))

	log.Info().
		Str("Table", tableName).
		Int("Assets", len(figis)).
		Int("Workers", workers).
		Msg("starting EOD price adjustment")

	started := time.Now()
	heartbeat := rate.Sometimes{Interval: 15 * time.Second}

	var processed, failed atomic.Int64

	jobs := make(chan string)
	g, gctx := errgroup.WithContext(ctx)

	for range workers {
		g.Go(func() error {
			for figi := range jobs {
				if err := adjustEodFigi(gctx, subscription.Library, sources, figi); err != nil {
					if gctx.Err() != nil {
						return err
					}

					// One bad figi must not leave every remaining figi unadjusted.
					failed.Add(1)
					log.Error().Err(err).Str("Table", tableName).Str("Figi", figi).Msg("EOD price adjustment failed for figi")
				}

				done := processed.Add(1)

				heartbeat.Do(func() {
					elapsed := time.Since(started)
					pct := float64(done) / float64(len(figis)) * 100

					var eta time.Duration
					if done > 0 {
						eta = time.Duration(float64(elapsed) * float64(int64(len(figis))-done) / float64(done))
					}

					log.Info().
						Str("Table", tableName).
						Int64("processed", done).
						Int("total", len(figis)).
						Str("progress", fmt.Sprintf("%.1f%%", pct)).
						Str("elapsed", elapsed.Round(time.Second).String()).
						Str("eta", eta.Round(time.Second).String()).
						Msg("EOD price adjustment in progress")
				})
			}

			return nil
		})
	}

	g.Go(func() error {
		defer close(jobs)

		for _, figi := range figis {
			select {
			case <-gctx.Done():
				return gctx.Err()
			case jobs <- figi:
			}
		}

		return nil
	})

	if err := g.Wait(); err != nil {
		return fmt.Errorf("eod price adjustment: %w", err)
	}

	log.Info().
		Str("Table", tableName).
		Int("Assets", len(figis)).
		Int64("Failed", failed.Load()).
		Str("elapsed", time.Since(started).Round(time.Second).String()).
		Msg("EOD price adjustment complete")

	if n := failed.Load(); n > 0 {
		return fmt.Errorf("eod price adjustment failed for %d of %d figis; see log for each figi", n, len(figis))
	}

	return nil
}

// loadDistinctFigis returns the set of composite_figis visible across the
// sources, used to drive the per-figi adjustment loop.
func loadDistinctFigis(ctx context.Context, lib *library.Library, sources []data.ViewSource) ([]string, error) {
	conn, err := lib.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire connection for figi list: %w", err)
	}
	defer conn.Release()

	var (
		legs []string
		args []any
	)

	for _, src := range sources {
		window, windowArgs := sourceWindowClause(src, len(args)+1)
		legs = append(legs, fmt.Sprintf("SELECT DISTINCT composite_figi FROM %s WHERE TRUE%s", src.TableName, window))
		args = append(args, windowArgs...)
	}

	rows, err := conn.Query(ctx, strings.Join(legs, " UNION "), args...)
	if err != nil {
		return nil, fmt.Errorf("query distinct figis: %w", err)
	}
	defer rows.Close()

	var figis []string

	for rows.Next() {
		var figi string
		if err := rows.Scan(&figi); err != nil {
			return nil, fmt.Errorf("scan figi: %w", err)
		}

		figis = append(figis, figi)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate figis: %w", err)
	}

	return figis, nil
}
