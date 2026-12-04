package store

import (
	"context"
	"database/sql"
	"time"
)

const trafficRetainedHourBatch = 128

// Time eligibility is deliberately independent of payload types. A replacement
// with an invalid payload must still invalidate the formerly valid hour.
const trafficRetainedHourTime = `(bucket_seconds IN (60,300)
	AND strftime('%Y-%m-%dT%H:%M:%SZ',bucket_at)=bucket_at
	AND unixepoch(bucket_at)>=0 AND unixepoch(bucket_at)%bucket_seconds=0)`

const trafficRetainedHourEligible = `(typeof(rx_bytes)='integer' AND typeof(tx_bytes)='integer'
	AND ` + trafficRetainedHourTime + `)`

const trafficRetainedLimbValues = `SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)&4294967295)&4294967295,
	(SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)>>32)+
	 (SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)&4294967295)>>32))&4294967295,
	SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)&4294967295)&4294967295,
	(SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)>>32)+
	 (SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)&4294967295)>>32))&4294967295`

func refreshTrafficRetainedHours(ctx context.Context, tx *sql.Tx, limit int) (bool, error) {
	const todo = `SELECT node_id,hour_unix FROM traffic_history_hours_dirty ORDER BY node_id,hour_unix LIMIT ?`
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_history_hours WHERE (node_id,hour_unix) IN (`+todo+`)`, limit); err != nil {
		return false, err
	}
	// At most 60 minute rows plus 12 five-minute rows per canonical hour. Each
	// limb SUM is below 2^39; stored uint32 limbs retain uint64 wrap exactly.
	const rebuild = `WITH todo AS MATERIALIZED (` + todo + `)
		INSERT INTO traffic_history_hours
		SELECT d.node_id,d.hour_unix,` + trafficRetainedLimbValues + `
		FROM todo d CROSS JOIN traffic_rollups r INDEXED BY idx_traffic_rollups_history_cover
		WHERE r.node_id=d.node_id AND bucket_seconds IN (60,300)
		AND bucket_at>=strftime('%Y-%m-%dT%H:%M:%SZ',d.hour_unix,'unixepoch')
		AND bucket_at<strftime('%Y-%m-%dT%H:%M:%SZ',d.hour_unix+3600,'unixepoch')
		AND ` + trafficRetainedHourEligible + `
		AND EXISTS(SELECT 1 FROM nodes WHERE id=d.node_id)
		GROUP BY d.node_id,d.hour_unix`
	if _, err := tx.ExecContext(ctx, rebuild, limit); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_history_hours_dirty WHERE (node_id,hour_unix) IN (`+todo+`)`, limit); err != nil {
		return false, err
	}
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM traffic_history_hours_dirty)`).Scan(&pending)
	return pending, err
}

const trafficRetainedHourRead = `SELECT (h.hour_unix/:bucket)*:bucket,h.rx_low,h.rx_high,h.tx_low,h.tx_high
	FROM traffic_history_hours h WHERE h.node_id=:node AND h.hour_unix>=:hours_start AND h.hour_unix<:hours_end
	AND ` + historyNodeScope + `
	AND NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty d WHERE d.node_id=h.node_id AND d.hour_unix=h.hour_unix)`

// Give every source seek one lower and one upper time boundary. Competing
// full-window inequalities can make SQLite scan the full retained range before
// applying the hour edge, even when EXPLAIN QUERY PLAN still shows a range seek.
const trafficRetainedHourSource = `SELECT bucket_at,rx_bytes,tx_bytes
	FROM traffic_rollups INDEXED BY idx_traffic_rollups_history_cover
	WHERE node_id=:node AND ` + historyNodeScope + ` AND bucket_seconds IN (60,300)
	AND bucket_at>=:rollup_start AND bucket_at<:hours_start_text
	AND unixepoch(bucket_at)+bucket_seconds<=:end_second AND ` + trafficRetainedHourEligible + `
	UNION ALL
	SELECT bucket_at,rx_bytes,tx_bytes FROM traffic_rollups INDEXED BY idx_traffic_rollups_history_cover
	WHERE node_id=:node AND ` + historyNodeScope + ` AND bucket_seconds IN (60,300)
	AND bucket_at>=:hours_end_text AND bucket_at<:scan_end
	AND unixepoch(bucket_at)+bucket_seconds<=:end_second AND ` + trafficRetainedHourEligible + `
	UNION ALL
	SELECT bucket_at,rx_bytes,tx_bytes
	FROM traffic_history_hours_dirty d CROSS JOIN traffic_rollups r INDEXED BY idx_traffic_rollups_history_cover
	WHERE d.node_id=:node AND d.hour_unix>=:hours_start AND d.hour_unix<:hours_end
	AND r.node_id=d.node_id AND ` + historyNodeScope + ` AND bucket_seconds IN (60,300)
	AND bucket_at>=strftime('%Y-%m-%dT%H:%M:%SZ',d.hour_unix,'unixepoch')
	AND bucket_at<strftime('%Y-%m-%dT%H:%M:%SZ',d.hour_unix+3600,'unixepoch')
	AND ` + trafficRetainedHourEligible + `
	UNION ALL
	SELECT bucket_at,rx_bytes,tx_bytes
	FROM traffic_rollups INDEXED BY idx_traffic_rollups_uncanonical_hours
	WHERE node_id=:node AND ` + historyNodeScope + ` AND ` + historyRollupBounds + `
	AND ` + trafficRetainedHourEligible + ` IS NOT TRUE`

func accumulateTrafficRetainedHours(ctx context.Context, read *sql.Tx, args []any, start, end time.Time, bucketSeconds int, deltas map[int64]trafficSample) error {
	first := start.Unix() / 3600 * 3600
	if first != start.Unix() || start.Nanosecond() != 0 {
		first += 3600
	}
	last := end.Unix() / 3600 * 3600
	if bucketSeconds%3600 != 0 || first >= last {
		return accumulateTrafficRollups(ctx, read, args, bucketSeconds, deltas)
	}
	args = append(args, sql.Named("hours_start", first), sql.Named("hours_end", last), sql.Named("hours_start_text", formatTime(time.Unix(first, 0))), sql.Named("hours_end_text", formatTime(time.Unix(last, 0))))
	rows, err := read.QueryContext(ctx, trafficRetainedHourRead, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var bucket, rxLow, rxHigh, txLow, txHigh int64
		if err := rows.Scan(&bucket, &rxLow, &rxHigh, &txLow, &txHigh); err != nil {
			rows.Close()
			return err
		}
		addTrafficHistoryDelta(deltas, time.Unix(bucket, 0).UTC(), uint64(rxLow)+(uint64(rxHigh)<<32), uint64(txLow)+(uint64(txHigh)<<32), bucketSeconds)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	rows, err = read.QueryContext(ctx, trafficRetainedHourSource, args...)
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
