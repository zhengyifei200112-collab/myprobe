-- Match the complete existing traffic order while covering its counter values.
-- Keep the wider metric index for metric reads and preserve every source row.
CREATE INDEX idx_metric_samples_traffic_history_cover ON metric_samples(
    node_id,captured_sort_ns,captured_at,id,net_rx_total,net_tx_total
);

-- Retained reads seek by node, tier and time without fetching each aggregate
-- payload from the table. No aggregate values or accounting rules change.
CREATE INDEX idx_metric_rollups_history_cover ON metric_rollups(
    node_id,bucket_seconds,bucket_at,sample_count,cpu_sum,memory_percent_sum,
    disk_percent_sum,net_rx_rate_sum,net_tx_rate_sum
);
CREATE INDEX idx_traffic_rollups_history_cover ON traffic_rollups(
    node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes
);
