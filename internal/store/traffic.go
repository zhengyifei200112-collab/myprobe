package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

type trafficSample struct {
	at     time.Time
	rx, tx uint64
}
type sqlQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func billingPeriod(now time.Time, resetDay *int) (time.Time, time.Time) {
	now = now.UTC()
	day := 1
	if resetDay != nil {
		day = *resetDay
	}
	start := monthBoundary(now.Year(), now.Month(), day)
	if now.Before(start) {
		previous := time.Date(start.Year(), start.Month()-1, 1, 0, 0, 0, 0, time.UTC)
		start = monthBoundary(previous.Year(), previous.Month(), day)
	}
	nextMonth := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	end := monthBoundary(nextMonth.Year(), nextMonth.Month(), day)
	return start, end
}
func monthBoundary(year int, month time.Month, day int) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func (s *Store) TrafficUsage(ctx context.Context, nodeID string, resetDay *int, now time.Time) (TrafficUsage, error) {
	start, end := billingPeriod(now, resetDay)
	var storedStart, storedEnd string
	var storedRX, storedTX int64
	err := s.publicQueryDB().QueryRowContext(ctx, `SELECT period_start,period_end,cycle_rx_bytes,cycle_tx_bytes FROM traffic_state WHERE node_id=?`, nodeID).Scan(&storedStart, &storedEnd, &storedRX, &storedTX)
	if err == nil {
		parsedStart, _ := parseTime(storedStart)
		parsedEnd, _ := parseTime(storedEnd)
		if parsedStart.Equal(start) {
			return TrafficUsage{PeriodStart: parsedStart, PeriodEnd: parsedEnd, RXBytes: uint64(max(storedRX, 0)), TXBytes: uint64(max(storedTX, 0))}, nil
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TrafficUsage{}, err
	}
	samples, err := s.trafficSamples(ctx, nodeID, start, now)
	if err != nil {
		return TrafficUsage{}, err
	}
	rx, tx := trafficDelta(samples)
	return TrafficUsage{PeriodStart: start, PeriodEnd: end, RXBytes: rx, TXBytes: tx}, nil
}

func (s *Store) updateTrafficState(ctx context.Context, tx *sql.Tx, nodeID string, captured time.Time, rxTotal, txTotal uint64) error {
	var reset sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT traffic_reset_day FROM nodes WHERE id=?", nodeID).Scan(&reset); err != nil {
		return err
	}
	var resetDay *int
	if reset.Valid {
		value := int(reset.Int64)
		resetDay = &value
	}
	start, end := billingPeriod(captured, resetDay)
	var storedStart, lastCaptured string
	var lastRX, lastTX, cycleRX, cycleTX int64
	err := tx.QueryRowContext(ctx, `SELECT period_start,last_captured_at,last_rx_total,last_tx_total,cycle_rx_bytes,cycle_tx_bytes FROM traffic_state WHERE node_id=?`, nodeID).Scan(&storedStart, &lastCaptured, &lastRX, &lastTX, &cycleRX, &cycleTX)
	if errors.Is(err, sql.ErrNoRows) {
		samples, sampleErr := queryTrafficSamples(ctx, tx, nodeID, start, captured)
		if sampleErr != nil {
			return sampleErr
		}
		backfillRX, backfillTX := trafficDelta(samples)
		_, err = tx.ExecContext(ctx, `INSERT INTO traffic_state(node_id,period_start,period_end,last_captured_at,last_rx_total,last_tx_total,cycle_rx_bytes,cycle_tx_bytes,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, nodeID, formatTime(start), formatTime(end), formatTime(captured), rxTotal, txTotal, backfillRX, backfillTX, nowText())
		return err
	}
	if err != nil {
		return err
	}
	previousAt, _ := parseTime(lastCaptured)
	if !captured.After(previousAt) {
		return nil
	}
	if storedStart != formatTime(start) {
		cycleRX = 0
		cycleTX = 0
	} else {
		cycleRX += int64(counterDelta(uint64(max(lastRX, 0)), rxTotal))
		cycleTX += int64(counterDelta(uint64(max(lastTX, 0)), txTotal))
	}
	if storedStart != formatTime(start) {
		samples, sampleErr := queryTrafficSamples(ctx, tx, nodeID, start, captured)
		if sampleErr != nil {
			return sampleErr
		}
		backfillRX, backfillTX := trafficDelta(samples)
		cycleRX = int64(backfillRX)
		cycleTX = int64(backfillTX)
	}
	_, err = tx.ExecContext(ctx, `UPDATE traffic_state SET period_start=?,period_end=?,last_captured_at=?,last_rx_total=?,last_tx_total=?,cycle_rx_bytes=?,cycle_tx_bytes=?,updated_at=? WHERE node_id=?`, formatTime(start), formatTime(end), formatTime(captured), rxTotal, txTotal, cycleRX, cycleTX, nowText(), nodeID)
	return err
}

func (s *Store) TrafficHistory(ctx context.Context, nodeID string, start, end time.Time, bucketSeconds int) ([]TrafficHistoryPoint, error) {
	if bucketSeconds < 1 {
		return nil, errors.New("invalid traffic bucket")
	}
	rollups, err := s.trafficRollups(ctx, nodeID, start, end)
	if err != nil {
		return nil, err
	}
	samples, err := s.trafficSamples(ctx, nodeID, start, end)
	if err != nil {
		return nil, err
	}
	return aggregateTrafficHistory(samples, rollups, bucketSeconds), nil
}

// TrafficHistoryRange is the half-open history view. It does not change billing
// queries, which deliberately use inclusive captured-at bounds. Raw traffic uses
// the first in-range counter as baseline; retained deltas are attributed to their
// bucket, without pretending to interpolate exact transfer times.
func (s *Store) TrafficHistoryRange(ctx context.Context, nodeID string, start, end time.Time, bucketSeconds int) ([]TrafficHistoryPoint, error) {
	return s.trafficHistoryRange(ctx, nodeID, start, end, bucketSeconds, false)
}

func (s *Store) AdminTrafficHistoryRange(ctx context.Context, nodeID string, start, end time.Time, bucketSeconds int) ([]TrafficHistoryPoint, error) {
	return s.trafficHistoryRange(ctx, nodeID, start, end, bucketSeconds, true)
}

// Keep the old exact-instant, timestamp-spelling and row-ID counter order in
// SQLite. Only adjacent counters and final buckets need to remain in Go memory.
const trafficHistoryRangeQuery = `SELECT captured_at,net_rx_total,net_tx_total
		FROM metric_samples INDEXED BY idx_metric_samples_traffic_history_cover
		WHERE node_id=:node AND ` + historyNodeScope + ` AND ` + historyRawBounds + `
		ORDER BY captured_sort_ns,captured_at,id`

// The indexed key is the persisted UTC spelling. Preserve the earlier Go
// comparator for legacy rows with a numeric zone or comma decimal separator.
// Split whole seconds and the fraction before converting, avoiding SQLite's
// fractional-second rounding. Numeric offsets are applied with integer math.
const trafficHistoryLegacyOrderQuery = `SELECT captured_at,net_rx_total,net_tx_total
		FROM metric_samples INDEXED BY idx_metric_samples_traffic_history_cover
		WHERE node_id=:node AND ` + historyNodeScope + ` AND ` + historyRawBounds + `
		ORDER BY unixepoch(substr(captured_at,1,19)||'Z')-
			CASE WHEN substr(captured_at,-1)='Z' THEN 0 ELSE
				(CASE WHEN substr(captured_at,-6,1)='-' THEN -1 ELSE 1 END)*
				(CAST(substr(captured_at,-5,2) AS INTEGER)*3600+CAST(substr(captured_at,-2,2) AS INTEGER)*60) END,
			substr(CASE WHEN substr(captured_at,20,1) IN ('.',',') THEN
				substr(captured_at,21,length(captured_at)-20-CASE WHEN substr(captured_at,-1)='Z' THEN 1 ELSE 6 END)
				ELSE '' END||'000000000',1,9),captured_at,id`

var errTrafficCounterOrder = errors.New("traffic counter scan is not in parsed timestamp order")

const trafficHistoryRollupQuery = `SELECT bucket_at,rx_bytes,tx_bytes
		FROM traffic_rollups
		WHERE node_id=:node AND ` + historyNodeScope + ` AND ` + historyRollupBounds

func (s *Store) trafficHistoryRange(ctx context.Context, nodeID string, start, end time.Time, bucketSeconds int, includeHidden bool) ([]TrafficHistoryPoint, error) {
	args, err := historyQueryArgs(nodeID, start, end, bucketSeconds, includeHidden)
	if err != nil {
		return nil, err
	}
	// Retention moves counters into rollups atomically. Both scans must see one
	// snapshot so a concurrent retention commit cannot lose or count them twice.
	read, err := s.historyQueryDB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer read.Rollback()
	deltas := make(map[int64]trafficSample)
	if err := accumulateTrafficCounters(ctx, read, trafficHistoryRangeQuery, args, bucketSeconds, deltas); errors.Is(err, errTrafficCounterOrder) {
		// Nothing has been returned. Discard only the bounded partial buckets
		// and rescan the same snapshot in exact legacy order.
		deltas = make(map[int64]trafficSample)
		if err := accumulateTrafficCounters(ctx, read, trafficHistoryLegacyOrderQuery, args, bucketSeconds, deltas); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := accumulateTrafficRetainedHours(ctx, read, args, start, end, bucketSeconds, deltas); err != nil {
		return nil, err
	}
	if err := read.Commit(); err != nil {
		return nil, err
	}
	return trafficHistoryPoints(deltas), nil
}

func accumulateTrafficCounters(ctx context.Context, read *sql.Tx, query string, args []any, bucketSeconds int, deltas map[int64]trafficSample) error {
	rows, err := read.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var previous trafficSample
	var previousSpelling string
	hasPrevious := false
	for rows.Next() {
		var raw string
		var rx, tx int64
		if err := rows.Scan(&raw, &rx, &tx); err != nil {
			return err
		}
		at, err := parseTime(raw)
		if err != nil {
			return err
		}
		current := trafficSample{at: at, rx: uint64(max(rx, 0)), tx: uint64(max(tx, 0))}
		if hasPrevious {
			if current.at.Before(previous.at) || current.at.Equal(previous.at) && strings.Compare(raw, previousSpelling) < 0 {
				return errTrafficCounterOrder
			}
			addTrafficHistoryDelta(deltas, current.at, counterDelta(previous.rx, current.rx), counterDelta(previous.tx, current.tx), bucketSeconds)
		}
		previous, hasPrevious = current, true
		previousSpelling = raw
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func accumulateTrafficRollups(ctx context.Context, read *sql.Tx, args []any, bucketSeconds int, deltas map[int64]trafficSample) error {
	rows, err := read.QueryContext(ctx, trafficHistoryRollupQuery, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var rx, tx int64
		if err := rows.Scan(&raw, &rx, &tx); err != nil {
			return err
		}
		at, err := parseTime(raw)
		if err != nil {
			return err
		}
		addTrafficHistoryDelta(deltas, at, uint64(max(rx, 0)), uint64(max(tx, 0)), bucketSeconds)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func addTrafficHistoryDelta(deltas map[int64]trafficSample, at time.Time, rx, tx uint64, bucketSeconds int) {
	bucket := at.Unix() / int64(bucketSeconds) * int64(bucketSeconds)
	item := deltas[bucket]
	item.at = time.Unix(bucket, 0).UTC()
	item.rx += rx
	item.tx += tx
	deltas[bucket] = item
}

func aggregateTrafficHistory(samples, rollups []trafficSample, bucketSeconds int) []TrafficHistoryPoint {
	if len(samples) < 2 && len(rollups) == 0 {
		return []TrafficHistoryPoint{}
	}
	deltas := make(map[int64]trafficSample)
	for _, item := range rollups {
		bucket := item.at.Unix() / int64(bucketSeconds) * int64(bucketSeconds)
		current := deltas[bucket]
		current.at = time.Unix(bucket, 0).UTC()
		current.rx += item.rx
		current.tx += item.tx
		deltas[bucket] = current
	}
	if len(samples) >= 2 {
		previous := samples[0]
		for _, current := range samples[1:] {
			bucket := current.at.Unix() / int64(bucketSeconds) * int64(bucketSeconds)
			item := deltas[bucket]
			item.at = time.Unix(bucket, 0).UTC()
			item.rx += counterDelta(previous.rx, current.rx)
			item.tx += counterDelta(previous.tx, current.tx)
			deltas[bucket] = item
			previous = current
		}
	}
	return trafficHistoryPoints(deltas)
}

func trafficHistoryPoints(deltas map[int64]trafficSample) []TrafficHistoryPoint {
	buckets := make([]int64, 0, len(deltas))
	for bucket := range deltas {
		buckets = append(buckets, bucket)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })
	result := make([]TrafficHistoryPoint, 0, len(buckets))
	var rxTotal, txTotal uint64
	for _, bucket := range buckets {
		item := deltas[bucket]
		rxTotal += item.rx
		txTotal += item.tx
		result = append(result, TrafficHistoryPoint{Time: item.at, RXBytes: rxTotal, TXBytes: txTotal, Total: rxTotal + txTotal})
	}
	return result
}

func (s *Store) trafficRollups(ctx context.Context, nodeID string, start, end time.Time) ([]trafficSample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.bucket_at,r.rx_bytes,r.tx_bytes FROM traffic_rollups r
		JOIN nodes n ON n.id=r.node_id WHERE r.node_id=? AND n.hidden=0 AND r.bucket_at>=? AND r.bucket_at<=?
		ORDER BY r.bucket_at`, nodeID, formatTime(start), formatTime(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]trafficSample, 0)
	for rows.Next() {
		var raw string
		var rx, tx int64
		if err := rows.Scan(&raw, &rx, &tx); err != nil {
			return nil, err
		}
		at, err := parseTime(raw)
		if err != nil {
			return nil, err
		}
		items = append(items, trafficSample{at: at, rx: uint64(max(rx, 0)), tx: uint64(max(tx, 0))})
	}
	return items, rows.Err()
}

func (s *Store) trafficSamples(ctx context.Context, nodeID string, start, end time.Time) ([]trafficSample, error) {
	return queryTrafficSamples(ctx, s.publicQueryDB(), nodeID, start, end)
}
func queryTrafficSamples(ctx context.Context, q sqlQueryer, nodeID string, start, end time.Time) ([]trafficSample, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.captured_at,m.net_rx_total,m.net_tx_total FROM metric_samples m JOIN nodes n ON n.id=m.node_id WHERE m.node_id=? AND n.hidden=0 AND m.captured_sort_ns>=? AND m.captured_sort_ns<=? ORDER BY m.captured_sort_ns,m.id`, nodeID, formatCapturedTime(start), formatCapturedTime(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]trafficSample, 0)
	for rows.Next() {
		var raw string
		var rx, tx int64
		if err := rows.Scan(&raw, &rx, &tx); err != nil {
			return nil, err
		}
		at, err := parseTime(raw)
		if err != nil {
			return nil, err
		}
		items = append(items, trafficSample{at: at, rx: uint64(max(rx, 0)), tx: uint64(max(tx, 0))})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
func trafficDelta(samples []trafficSample) (uint64, uint64) {
	if len(samples) < 2 {
		return 0, 0
	}
	var rx, tx uint64
	previous := samples[0]
	for _, current := range samples[1:] {
		rx += counterDelta(previous.rx, current.rx)
		tx += counterDelta(previous.tx, current.tx)
		previous = current
	}
	return rx, tx
}
func counterDelta(previous, current uint64) uint64 {
	if current >= previous {
		return current - previous
	}
	return current
}
