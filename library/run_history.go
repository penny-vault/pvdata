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
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/penny-vault/pvdata/data"
	"github.com/rs/zerolog/log"
)

// StatusToString converts a StatusType to its string representation.
func StatusToString(s data.StatusType) string {
	switch s {
	case data.RunSuccess:
		return "success"
	case data.RunInProgress:
		return "running"
	case data.RunCancelled:
		return "cancelled"
	default:
		return "failed"
	}
}

// RunHistoryEntry represents a row from the run_history table.
type RunHistoryEntry struct {
	ID              string    `json:"id"`
	SubscriptionID  string    `json:"subscription_id"`
	StartTime       time.Time `json:"start_time"`
	EndTime         time.Time `json:"end_time"`
	NumObservations int       `json:"num_observations"`
	Status          string    `json:"status"`
	CreatedOn       time.Time `json:"created_on"`
}

// SparklineData holds a single day's aggregated observation count.
type SparklineData struct {
	Date            string `json:"date"`
	NumObservations int    `json:"num_observations"`
}

// SaveRunHistory persists a RunSummary to the run_history table and updates
// the subscription's stats (last_run, num_records_last_import, total_records,
// first_obs_date, last_obs_date). Returns the inserted run_history id.
func (myLibrary *Library) SaveRunHistory(ctx context.Context, summary data.RunSummary) error {
	_, err := myLibrary.InsertRunHistory(ctx, summary)

	return err
}

// InsertRunHistory inserts a RunSummary and returns the new run_history id.
// Use UpdateRunLog to attach captured log output once it is fully drained.
func (myLibrary *Library) InsertRunHistory(ctx context.Context, summary data.RunSummary) (string, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()

	var runID string

	err = conn.QueryRow(ctx,
		`INSERT INTO run_history (subscription_id, start_time, end_time, num_observations, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text`,
		summary.SubscriptionID, summary.StartTime, summary.EndTime, summary.NumObservations,
		StatusToString(summary.Status),
	).Scan(&runID)
	if err != nil {
		return "", err
	}

	log.Info().
		Str("SubscriptionID", summary.SubscriptionID.String()).
		Str("SubscriptionName", summary.SubscriptionName).
		Int("NumObservations", summary.NumObservations).
		Str("Status", StatusToString(summary.Status)).
		Msg("saved run history")

	if summary.Status == data.RunSuccess {
		if err := myLibrary.updateSubscriptionStats(ctx, conn, summary); err != nil {
			log.Error().Err(err).Str("SubscriptionID", summary.SubscriptionID.String()).Msg("failed to update subscription stats")
		}
	}

	return runID, nil
}

// UpdateRunLog attaches captured log output to a run_history row that has
// already been inserted. Use this after draining the LogCapture buffer at
// the end of a run so the persisted log includes post-fetch hooks,
// healthcheck pings, and the final completion line.
func (myLibrary *Library) UpdateRunLog(ctx context.Context, runID, runLog string) error {
	if runID == "" || runLog == "" {
		return nil
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx,
		`UPDATE run_history SET log = $1 WHERE id = $2`,
		runLog, runID,
	)

	return err
}

// BeginRun inserts a run_history row with status='running' and
// num_observations=0 and returns its id. end_time is initialised
// to start_time as a placeholder; FinalizeRun overwrites it on
// completion.
func (myLibrary *Library) BeginRun(ctx context.Context, summary data.RunSummary) (string, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()

	var runID string

	err = conn.QueryRow(ctx,
		`INSERT INTO run_history (subscription_id, start_time, end_time, num_observations, status)
		VALUES ($1, $2, $2, 0, 'running')
		RETURNING id::text`,
		summary.SubscriptionID, summary.StartTime,
	).Scan(&runID)
	if err != nil {
		return "", err
	}

	log.Info().
		Str("SubscriptionID", summary.SubscriptionID.String()).
		Str("SubscriptionName", summary.SubscriptionName).
		Str("RunID", runID).
		Msg("started run")

	return runID, nil
}

// UpdateRunProgress overwrites num_observations on a running row.
// No-op when runID is empty so callers don't have to branch when
// BeginRun failed. The UPDATE is filtered by status='running', so
// late ticks that arrive after FinalizeRun has flipped the status
// silently affect zero rows and return nil — by design, callers
// don't need to coordinate the throttle's last flush against the
// finaliser.
func (myLibrary *Library) UpdateRunProgress(ctx context.Context, runID string, numObservations int) error {
	if runID == "" {
		return nil
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx,
		`UPDATE run_history SET num_observations = $1
		 WHERE id = $2 AND status = 'running'`,
		numObservations, runID,
	)

	return err
}

// FinalizeRun updates a running run_history row to its terminal
// state. On success it also refreshes subscription stats. When
// runID is empty it falls back to InsertRunHistory so callers
// that didn't use BeginRun still record a row.
func (myLibrary *Library) FinalizeRun(ctx context.Context, runID string, summary data.RunSummary) error {
	if runID == "" {
		_, err := myLibrary.InsertRunHistory(ctx, summary)

		return err
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// A cancelled row stays cancelled. A 'failed' row may be replaced: when
	// the server starts it marks every running row failed, including those of
	// `pvdata run` processes that are still going.
	tag, err := conn.Exec(ctx,
		`UPDATE run_history
		 SET end_time = $1, num_observations = $2, status = $3
		 WHERE id = $4 AND status IN ('running', 'failed')`,
		summary.EndTime, summary.NumObservations, StatusToString(summary.Status), runID,
	)
	if err != nil {
		return err
	}

	// If no row was updated (already terminal — e.g. force-cancelled) skip
	// the success-only stats refresh; the cancel handler is responsible for
	// any cleanup it wants.
	if tag.RowsAffected() == 0 {
		log.Info().
			Str("RunID", runID).
			Msg("run_history row already terminal; skipping FinalizeRun update")

		return nil
	}

	log.Info().
		Str("SubscriptionID", summary.SubscriptionID.String()).
		Str("SubscriptionName", summary.SubscriptionName).
		Int("NumObservations", summary.NumObservations).
		Str("Status", StatusToString(summary.Status)).
		Str("RunID", runID).
		Msg("finalised run")

	if summary.Status == data.RunSuccess {
		if err := myLibrary.updateSubscriptionStats(ctx, conn, summary); err != nil {
			log.Error().Err(err).Str("SubscriptionID", summary.SubscriptionID.String()).Msg("failed to update subscription stats")
		}
	}

	return nil
}

// MarkRunCancelled flips a single run_history row from 'running' to
// 'cancelled' and stamps end_time = now(). The status='running' guard
// makes this idempotent — a row that has already terminated (via
// FinalizeRun or a prior cancel) is left untouched.
func (myLibrary *Library) MarkRunCancelled(ctx context.Context, runID string) error {
	if runID == "" {
		return nil
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx,
		`UPDATE run_history SET status = 'cancelled', end_time = now()
		 WHERE id = $1 AND status = 'running'`,
		runID,
	)

	return err
}

// MarkAbandonedRunsFailed transitions every run_history row still
// in status='running' to 'failed'. Any in-flight goroutines were
// lost with the previous process so these rows are permanently
// abandoned. end_time is set to now() — i.e., server restart time
// — which is a conservative upper bound on the actual run
// duration; the goroutine could have died any time between
// start_time and now(), and we don't have a more accurate
// timestamp to record. Returns the number of rows updated.
func (myLibrary *Library) MarkAbandonedRunsFailed(ctx context.Context) (int64, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx,
		`UPDATE run_history
		 SET status = 'failed', end_time = now()
		 WHERE status = 'running'`,
	)
	if err != nil {
		return 0, err
	}

	return tag.RowsAffected(), nil
}

// LastSuccessfulRun returns when the subscription's latest successful run
// started, or the zero time when there is none.
func (myLibrary *Library) LastSuccessfulRun(ctx context.Context, subscriptionID uuid.UUID) (time.Time, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer conn.Release()

	var started *time.Time

	if err := conn.QueryRow(ctx,
		`SELECT max(start_time) FROM run_history WHERE subscription_id = $1 AND status = 'success'`,
		subscriptionID,
	).Scan(&started); err != nil || started == nil {
		return time.Time{}, err
	}

	return *started, nil
}

// updateSubscriptionStats updates a subscription's stats after a successful run.
func (myLibrary *Library) updateSubscriptionStats(ctx context.Context, conn *pgxpool.Conn, summary data.RunSummary) error {
	sub, err := myLibrary.SubscriptionFromID(ctx, summary.SubscriptionID.String())
	if err != nil {
		return fmt.Errorf("load subscription for stats update: %w", err)
	}

	// Count total records and date range across all data tables. Tables
	// backed by ClickHouse are counted through the CH connection; the rest
	// stay on the existing pgx path.
	var totalRecords int64

	for idx, tableName := range sub.DataTables {
		dt := data.DataTypes[sub.DataTypes[idx]]

		if dt != nil && dt.Backend == data.BackendClickHouse {
			chConn, chErr := myLibrary.ClickHouse(ctx)
			if chErr != nil {
				log.Warn().Err(chErr).Str("table", tableName).Msg("could not acquire clickhouse connection for count")
				continue
			}

			var count uint64
			if err := chConn.QueryRow(ctx, fmt.Sprintf("SELECT count() FROM %s", tableName)).Scan(&count); err != nil {
				log.Warn().Err(err).Str("table", tableName).Msg("could not count records in clickhouse table")
				continue
			}

			totalRecords += int64(count)

			continue
		}

		var count int64

		err := conn.QueryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s", tableName)).Scan(&count)
		if err != nil {
			log.Warn().Err(err).Str("table", tableName).Msg("could not count records in table")
			continue
		}

		totalRecords += count
	}

	_, err = conn.Exec(ctx,
		`UPDATE subscriptions
		 SET last_run = $1, num_records_last_import = $2, total_records = $3
		 WHERE id = $4`,
		summary.EndTime, summary.NumObservations, totalRecords, summary.SubscriptionID,
	)
	if err != nil {
		return fmt.Errorf("update subscription stats: %w", err)
	}

	log.Info().
		Str("SubscriptionID", summary.SubscriptionID.String()).
		Int64("TotalRecords", totalRecords).
		Int("NumRecordsLastImport", summary.NumObservations).
		Msg("updated subscription stats")

	return nil
}

// RunHistory returns paginated run history entries for a subscription.
// It returns the entries, the total count of matching rows, and any error.
func (myLibrary *Library) RunHistory(ctx context.Context, subscriptionID string, limit, offset int) ([]RunHistoryEntry, int, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Release()

	pattern := subscriptionID + "%"

	var total int

	err = conn.QueryRow(ctx,
		`SELECT count(*) FROM run_history WHERE subscription_id::text LIKE $1`,
		pattern,
	).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	rows, err := conn.Query(ctx,
		`SELECT id::text, subscription_id::text, start_time, end_time,
		num_observations, status, created_on
		FROM run_history
		WHERE subscription_id::text LIKE $1
		ORDER BY start_time DESC
		LIMIT $2 OFFSET $3`,
		pattern, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []RunHistoryEntry

	for rows.Next() {
		var entry RunHistoryEntry

		err = rows.Scan(&entry.ID, &entry.SubscriptionID, &entry.StartTime, &entry.EndTime,
			&entry.NumObservations, &entry.Status, &entry.CreatedOn)
		if err != nil {
			return nil, 0, err
		}

		entries = append(entries, entry)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, err
	}

	return entries, total, nil
}

// RunHistoryLog returns the captured log text for a single run_history row,
// addressed by its UUID. An empty string is returned when no log is stored
// (either the run pre-dates the log column or the 30-day retention has
// already cleared it).
func (myLibrary *Library) RunHistoryLog(ctx context.Context, runID string) (string, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()

	var runLog *string

	err = conn.QueryRow(ctx,
		`SELECT log FROM run_history WHERE id = $1`,
		runID,
	).Scan(&runLog)
	if err != nil {
		return "", err
	}

	if runLog == nil {
		return "", nil
	}

	return *runLog, nil
}

// RunHistoryLogPage holds a paged slice of captured log lines in
// chronological order (oldest first). StartLine is the 1-indexed line
// number of Lines[0] within the full log; pass it back as `before` to
// fetch the page immediately preceding this one. Total is the total
// number of lines across the entire captured log.
type RunHistoryLogPage struct {
	Lines     []string `json:"lines"`
	Total     int      `json:"total"`
	StartLine int      `json:"start_line"`
}

// RunHistoryLogPageQuery requests a slice of a captured log addressed by
// run_history UUID. Before is the upper-bound cursor (exclusive) on line
// numbers, in the 1-indexed line space of the full log; a non-positive
// value asks for the tail — the last `Limit` lines. Limit is clamped to
// [1, 5000]; zero becomes the default 1000.
type RunHistoryLogPageQuery struct {
	RunID  string
	Before int
	Limit  int
}

const (
	defaultLogPageLimit = 1000
	maxLogPageLimit     = 5000
)

// LogPageRow is one row returned by the page SQL: a single log line, its
// 1-indexed line number, and the total line count. Exposed for the
// finalizer below to be unit-testable without a database.
type LogPageRow struct {
	Line   string
	Lineno int
	Total  int
}

// NormalizeLogPageBounds applies clamping and sentinels to a page request:
// limit is clamped to [1, maxLogPageLimit] (zero becomes the default), and
// a non-positive `before` becomes a sentinel that selects the tail.
func NormalizeLogPageBounds(limit, before int) (int, int) {
	if limit <= 0 {
		limit = defaultLogPageLimit
	}

	if limit > maxLogPageLimit {
		limit = maxLogPageLimit
	}

	if before <= 0 {
		before = 1<<31 - 1
	}

	return limit, before
}

// FinalizeLogPage flips a tail-first (DESC) batch of rows into chronological
// order and packages it as a RunHistoryLogPage. An empty input yields an
// empty page with Total=0.
func FinalizeLogPage(rows []LogPageRow) RunHistoryLogPage {
	if len(rows) == 0 {
		return RunHistoryLogPage{Lines: []string{}}
	}

	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[len(rows)-1-i] = r.Line
	}

	return RunHistoryLogPage{
		Lines:     lines,
		Total:     rows[0].Total,
		StartLine: rows[len(rows)-1].Lineno,
	}
}

// RunHistoryLogPageFor returns a tail-first slice of the captured log for
// a run, plus the total line count. The page is computed in Postgres so
// only the requested lines cross the wire — large logs are not pulled into
// memory in full. A missing run_history row, NULL log, or empty log all
// return an empty page with Total=0.
func (myLibrary *Library) RunHistoryLogPageFor(ctx context.Context, q RunHistoryLogPageQuery) (RunHistoryLogPage, error) {
	limit, before := NormalizeLogPageBounds(q.Limit, q.Before)

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return RunHistoryLogPage{}, err
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, `
WITH numbered AS MATERIALIZED (
  SELECT t.line, t.lineno
  FROM run_history,
       LATERAL unnest(
         CASE
           WHEN log IS NULL OR log = '' THEN ARRAY[]::text[]
           ELSE string_to_array(rtrim(log, E'\n'), E'\n')
         END
       ) WITH ORDINALITY AS t(line, lineno)
  WHERE id = $1
)
SELECT line, lineno::int, (SELECT count(*) FROM numbered)::int AS total
FROM numbered
WHERE lineno < $2
ORDER BY lineno DESC
LIMIT $3`,
		q.RunID, before, limit,
	)
	if err != nil {
		return RunHistoryLogPage{}, err
	}
	defer rows.Close()

	var collected []LogPageRow

	for rows.Next() {
		var r LogPageRow
		if err := rows.Scan(&r.Line, &r.Lineno, &r.Total); err != nil {
			return RunHistoryLogPage{}, err
		}

		collected = append(collected, r)
	}

	if err := rows.Err(); err != nil {
		return RunHistoryLogPage{}, err
	}

	return FinalizeLogPage(collected), nil
}

// SweepRunLogs nulls out captured log text on run_history rows older than
// retention. Returns the number of rows whose log was cleared.
func (myLibrary *Library) SweepRunLogs(ctx context.Context, retention time.Duration) (int64, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()

	cutoff := time.Now().Add(-retention)

	tag, err := conn.Exec(ctx,
		`UPDATE run_history SET log = NULL
		 WHERE log IS NOT NULL AND created_on < $1`,
		cutoff,
	)
	if err != nil {
		return 0, err
	}

	return tag.RowsAffected(), nil
}

// MaxSuccessfulRunDuration returns the longest wall-clock duration among
// the last `limit` successful runs for the given subscription. The
// boolean is false when no qualifying runs were found, signalling the
// caller to fall back to a declared expected duration. MAX rather than
// AVG so a single slow-but-successful run lifts the healthcheck grace
// instead of being smoothed away — averaging high-variance runs leaves
// the grace too tight on tail runs and produces premature failure
// alerts even though the run eventually succeeds.
func (myLibrary *Library) MaxSuccessfulRunDuration(ctx context.Context, subscriptionID string, limit int) (time.Duration, bool, error) {
	if limit <= 0 {
		limit = 10
	}

	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return 0, false, err
	}
	defer conn.Release()

	var maxSeconds *float64

	err = conn.QueryRow(ctx,
		`SELECT MAX(EXTRACT(EPOCH FROM (end_time - start_time)))
		 FROM (
			SELECT end_time, start_time
			FROM run_history
			WHERE subscription_id = $1 AND status = 'success'
			  AND end_time > start_time
			ORDER BY start_time DESC
			LIMIT $2
		 ) t`,
		subscriptionID, limit,
	).Scan(&maxSeconds)
	if err != nil {
		return 0, false, err
	}

	if maxSeconds == nil || *maxSeconds <= 0 {
		return 0, false, nil
	}

	return time.Duration(*maxSeconds * float64(time.Second)), true, nil
}

// RunHistorySparkline returns daily aggregated observation counts for the last 30 days.
func (myLibrary *Library) RunHistorySparkline(ctx context.Context, subscriptionID string) ([]SparklineData, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	pattern := subscriptionID + "%"

	rows, err := conn.Query(ctx,
		`SELECT start_time::date::text AS date, sum(num_observations)::int AS num_observations
		FROM run_history
		WHERE subscription_id::text LIKE $1
		AND start_time >= now() - interval '30 days'
		GROUP BY start_time::date
		ORDER BY start_time::date`,
		pattern,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sparkline []SparklineData

	for rows.Next() {
		var entry SparklineData

		err = rows.Scan(&entry.Date, &entry.NumObservations)
		if err != nil {
			return nil, err
		}

		sparkline = append(sparkline, entry)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return sparkline, nil
}
