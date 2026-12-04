package store

import (
	"context"
	"database/sql"
	"time"
)

const metricHourBatch = 128

// Keep the raw query's UTC-prefix interpretation, including legacy timestamp
// spellings. Invalid prefixes stay on the original SQL/error path.
const canonicalMetricHour = `(strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z'
	AND unixepoch(substr(captured_at,1,19))>=0)`

func refreshMetricHistoryHours(ctx context.Context, tx *sql.Tx, limit int) (bool, error) {
	const todo = `SELECT node_id,hour_unix FROM metric_history_hours_dirty ORDER BY node_id,hour_unix LIMIT ?`
	if _, err := tx.ExecContext(ctx, `DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (`+todo+`)`, limit); err != nil {
		return false, err
	}
	const rebuild = `WITH todo AS MATERIALIZED (` + todo + `)
		INSERT INTO metric_history_hours
		SELECT d.node_id,d.hour_unix,COUNT(*),SUM(m.cpu_usage),
		SUM(CASE WHEN m.memory_total>0 THEN 100.0*m.memory_used/m.memory_total ELSE 0 END),
		SUM(CASE WHEN m.disk_total>0 THEN 100.0*m.disk_used/m.disk_total ELSE 0 END),
		SUM(m.net_rx_rate),SUM(m.net_tx_rate)
		FROM todo d CROSS JOIN metric_samples m INDEXED BY idx_metric_samples_history_cover
		WHERE m.node_id=d.node_id
		AND captured_sort_ns>=strftime('%Y-%m-%dT%H:%M:%S.000000000Z',d.hour_unix,'unixepoch')
		AND captured_sort_ns<strftime('%Y-%m-%dT%H:%M:%S.000000000Z',d.hour_unix+3600,'unixepoch')
		AND ` + canonicalMetricHour + `
		AND EXISTS(SELECT 1 FROM nodes WHERE id=d.node_id)
		AND NOT EXISTS(SELECT 1 FROM history_retention_anchors a WHERE a.node_id=d.node_id AND a.sample_id=m.id)
		GROUP BY d.node_id,d.hour_unix`
	if _, err := tx.ExecContext(ctx, rebuild, limit); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM metric_history_hours_dirty WHERE (node_id,hour_unix) IN (`+todo+`)`, limit); err != nil {
		return false, err
	}
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM metric_history_hours_dirty)`).Scan(&pending)
	return pending, err
}

const metricRawHourValues = `(unixepoch(substr(m.captured_at,1,19)||'Z')/:bucket)*:bucket AS bucket,
	1 AS sample_count,m.cpu_usage AS cpu_sum,
	CASE WHEN m.memory_total>0 THEN 100.0*m.memory_used/m.memory_total ELSE 0 END AS memory_sum,
	CASE WHEN m.disk_total>0 THEN 100.0*m.disk_used/m.disk_total ELSE 0 END AS disk_sum,
	m.net_rx_rate AS rx_sum,m.net_tx_rate AS tx_sum`

const metricHourHistoryQuery = `WITH history AS (
	SELECT ` + metricRawHourValues + ` FROM metric_samples m INDEXED BY idx_metric_samples_history_cover
	WHERE m.node_id=:node AND captured_sort_ns>=:start AND captured_sort_ns<:hours_start_text
	AND ` + historyNodeScope + ` AND ` + canonicalMetricHour + `
	AND m.id NOT IN (SELECT sample_id FROM history_retention_anchors WHERE node_id=:node AND sample_id IS NOT NULL)
	UNION ALL
	SELECT ` + metricRawHourValues + ` FROM metric_samples m INDEXED BY idx_metric_samples_history_cover
	WHERE m.node_id=:node AND captured_sort_ns>=:hours_end_text AND captured_sort_ns<:end
	AND ` + historyNodeScope + ` AND ` + canonicalMetricHour + `
	AND m.id NOT IN (SELECT sample_id FROM history_retention_anchors WHERE node_id=:node AND sample_id IS NOT NULL)
	UNION ALL
	SELECT (h.hour_unix/:bucket)*:bucket,h.sample_count,h.cpu_sum,h.memory_percent_sum,h.disk_percent_sum,h.net_rx_rate_sum,h.net_tx_rate_sum
	FROM metric_history_hours h WHERE h.node_id=:node AND h.hour_unix>=:hours_start AND h.hour_unix<:hours_end
	AND ` + historyNodeScope + `
	AND NOT EXISTS(SELECT 1 FROM metric_history_hours_dirty d WHERE d.node_id=h.node_id AND d.hour_unix=h.hour_unix)
	UNION ALL
	SELECT ` + metricRawHourValues + `
	FROM metric_history_hours_dirty d CROSS JOIN metric_samples m INDEXED BY idx_metric_samples_history_cover
	WHERE d.node_id=:node AND d.hour_unix>=:hours_start AND d.hour_unix<:hours_end AND m.node_id=d.node_id
	AND captured_sort_ns>=strftime('%Y-%m-%dT%H:%M:%S.000000000Z',d.hour_unix,'unixepoch')
	AND captured_sort_ns<strftime('%Y-%m-%dT%H:%M:%S.000000000Z',d.hour_unix+3600,'unixepoch')
	AND ` + historyNodeScope + ` AND ` + canonicalMetricHour + `
	AND m.id NOT IN (SELECT sample_id FROM history_retention_anchors WHERE node_id=:node AND sample_id IS NOT NULL)
	UNION ALL
	SELECT ` + metricRawHourValues + ` FROM metric_samples m INDEXED BY idx_metric_samples_uncanonical_history
	WHERE m.node_id=:node AND ` + historyRawBounds + ` AND ` + historyNodeScope + ` AND ` + canonicalMetricHour + ` IS NOT TRUE
	AND m.id NOT IN (SELECT sample_id FROM history_retention_anchors WHERE node_id=:node AND sample_id IS NOT NULL)
	UNION ALL
	SELECT (unixepoch(substr(bucket_at,1,19)||'Z')/:bucket)*:bucket,sample_count,cpu_sum,memory_percent_sum,disk_percent_sum,net_rx_rate_sum,net_tx_rate_sum
	FROM metric_rollups WHERE node_id=:node AND ` + historyRollupBounds + ` AND ` + historyNodeScope + `
	)
	SELECT bucket,SUM(cpu_sum)/SUM(sample_count),SUM(memory_sum)/SUM(sample_count),SUM(disk_sum)/SUM(sample_count),
	SUM(rx_sum)/SUM(sample_count),SUM(tx_sum)/SUM(sample_count)
	FROM history GROUP BY bucket ORDER BY bucket`

func metricHistoryReadQuery(start, end time.Time, bucketSeconds int, args []any) (string, []any) {
	first := start.Unix() / 3600 * 3600
	if first != start.Unix() || start.Nanosecond() != 0 {
		first += 3600
	}
	last := end.Unix() / 3600 * 3600
	if bucketSeconds%3600 != 0 || first >= last {
		return metricHistoryQuery, args
	}
	const fixed = "2006-01-02T15:04:05.000000000Z"
	return metricHourHistoryQuery, append(args, sql.Named("hours_start", first), sql.Named("hours_end", last),
		sql.Named("hours_start_text", time.Unix(first, 0).UTC().Format(fixed)), sql.Named("hours_end_text", time.Unix(last, 0).UTC().Format(fixed)))
}
