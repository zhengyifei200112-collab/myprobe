-- Derived raw-metric hours retain sums and counts, never averages. Mutations
-- invalidate their affected hours atomically; pending hours read source rows.
CREATE TABLE metric_history_hours (
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    hour_unix INTEGER NOT NULL,
    sample_count INTEGER NOT NULL,
    cpu_sum REAL NOT NULL,
    memory_percent_sum REAL NOT NULL,
    disk_percent_sum REAL NOT NULL,
    net_rx_rate_sum REAL NOT NULL,
    net_tx_rate_sum REAL NOT NULL,
    PRIMARY KEY(node_id,hour_unix)
) WITHOUT ROWID;

-- A cascaded parent deletion may leave an invalidation tombstone until refresh.
CREATE TABLE metric_history_hours_dirty (
    node_id TEXT NOT NULL,
    hour_unix INTEGER NOT NULL,
    PRIMARY KEY(node_id,hour_unix)
) WITHOUT ROWID;

-- Preserve the previous expression/error behavior for legacy invalid prefixes.
-- Normal RFC3339Nano fractions and numeric-zone spellings share the old UTC key.
CREATE INDEX idx_metric_samples_uncanonical_history ON metric_samples(
    node_id,captured_sort_ns,id,captured_at,cpu_usage,
    memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate
) WHERE (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0) IS NOT TRUE;

INSERT INTO metric_history_hours
SELECT m.node_id,unixepoch(substr(m.captured_at,1,19))/3600*3600,COUNT(*),SUM(m.cpu_usage),
       SUM(CASE WHEN m.memory_total>0 THEN 100.0*m.memory_used/m.memory_total ELSE 0 END),
       SUM(CASE WHEN m.disk_total>0 THEN 100.0*m.disk_used/m.disk_total ELSE 0 END),
       SUM(m.net_rx_rate),SUM(m.net_tx_rate)
FROM metric_samples m INDEXED BY idx_metric_samples_history_cover
WHERE (strftime('%Y-%m-%dT%H:%M:%SZ',substr(m.captured_at,1,19))=substr(m.captured_at,1,19)||'Z' AND unixepoch(substr(m.captured_at,1,19))>=0)
  AND EXISTS(SELECT 1 FROM nodes WHERE id=m.node_id)
  AND NOT EXISTS(SELECT 1 FROM history_retention_anchors a WHERE a.node_id=m.node_id AND a.sample_id=m.id)
GROUP BY m.node_id,unixepoch(substr(m.captured_at,1,19))/3600*3600;

CREATE TRIGGER metric_history_hours_insert BEFORE INSERT ON metric_samples
WHEN (strftime('%Y-%m-%dT%H:%M:%SZ',substr(NEW.captured_at,1,19))=substr(NEW.captured_at,1,19)||'Z' AND unixepoch(substr(NEW.captured_at,1,19))>=0)
BEGIN
    DELETE FROM metric_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(substr(NEW.captured_at,1,19))/3600*3600;
    INSERT INTO metric_history_hours_dirty SELECT NEW.node_id,unixepoch(substr(NEW.captured_at,1,19))/3600*3600
        WHERE (NEW.node_id,unixepoch(substr(NEW.captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_delete BEFORE DELETE ON metric_samples
WHEN (strftime('%Y-%m-%dT%H:%M:%SZ',substr(OLD.captured_at,1,19))=substr(OLD.captured_at,1,19)||'Z' AND unixepoch(substr(OLD.captured_at,1,19))>=0)
BEGIN
    DELETE FROM metric_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(substr(OLD.captured_at,1,19))/3600*3600;
    INSERT INTO metric_history_hours_dirty SELECT OLD.node_id,unixepoch(substr(OLD.captured_at,1,19))/3600*3600
        WHERE (OLD.node_id,unixepoch(substr(OLD.captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_update_old BEFORE UPDATE ON metric_samples
WHEN (strftime('%Y-%m-%dT%H:%M:%SZ',substr(OLD.captured_at,1,19))=substr(OLD.captured_at,1,19)||'Z' AND unixepoch(substr(OLD.captured_at,1,19))>=0)
BEGIN
    DELETE FROM metric_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(substr(OLD.captured_at,1,19))/3600*3600;
    INSERT INTO metric_history_hours_dirty SELECT OLD.node_id,unixepoch(substr(OLD.captured_at,1,19))/3600*3600
        WHERE (OLD.node_id,unixepoch(substr(OLD.captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_update_new BEFORE UPDATE ON metric_samples
WHEN (strftime('%Y-%m-%dT%H:%M:%SZ',substr(NEW.captured_at,1,19))=substr(NEW.captured_at,1,19)||'Z' AND unixepoch(substr(NEW.captured_at,1,19))>=0)
BEGIN
    DELETE FROM metric_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(substr(NEW.captured_at,1,19))/3600*3600;
    INSERT INTO metric_history_hours_dirty SELECT NEW.node_id,unixepoch(substr(NEW.captured_at,1,19))/3600*3600
        WHERE (NEW.node_id,unixepoch(substr(NEW.captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_replace BEFORE INSERT ON metric_samples
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples WHERE id=NEW.id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples WHERE id=NEW.id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0)
        AND (node_id,unixepoch(substr(captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_anchor_insert BEFORE INSERT ON history_retention_anchors
WHEN NEW.sample_id IS NOT NULL
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=NEW.sample_id AND node_id=NEW.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=NEW.sample_id AND node_id=NEW.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0)
        AND (node_id,unixepoch(substr(captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_anchor_delete BEFORE DELETE ON history_retention_anchors
WHEN OLD.sample_id IS NOT NULL
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=OLD.sample_id AND node_id=OLD.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=OLD.sample_id AND node_id=OLD.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0)
        AND (node_id,unixepoch(substr(captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_anchor_update_old BEFORE UPDATE ON history_retention_anchors
WHEN OLD.sample_id IS NOT NULL
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=OLD.sample_id AND node_id=OLD.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=OLD.sample_id AND node_id=OLD.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0)
        AND (node_id,unixepoch(substr(captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_anchor_update_new BEFORE UPDATE ON history_retention_anchors
WHEN NEW.sample_id IS NOT NULL
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=NEW.sample_id AND node_id=NEW.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT node_id,unixepoch(substr(captured_at,1,19))/3600*3600 FROM metric_samples
        WHERE id=NEW.sample_id AND node_id=NEW.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(captured_at,1,19))=substr(captured_at,1,19)||'Z' AND unixepoch(substr(captured_at,1,19))>=0)
        AND (node_id,unixepoch(substr(captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;

CREATE TRIGGER metric_history_hours_anchor_replace BEFORE INSERT ON history_retention_anchors
BEGIN
    DELETE FROM metric_history_hours WHERE (node_id,hour_unix) IN (
        SELECT m.node_id,unixepoch(substr(m.captured_at,1,19))/3600*3600 FROM metric_samples m JOIN history_retention_anchors a ON a.sample_id=m.id
        WHERE (a.node_id=NEW.node_id OR a.sample_id=NEW.sample_id) AND m.node_id=a.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(m.captured_at,1,19))=substr(m.captured_at,1,19)||'Z' AND unixepoch(substr(m.captured_at,1,19))>=0));
    INSERT INTO metric_history_hours_dirty SELECT m.node_id,unixepoch(substr(m.captured_at,1,19))/3600*3600 FROM metric_samples m JOIN history_retention_anchors a ON a.sample_id=m.id
        WHERE (a.node_id=NEW.node_id OR a.sample_id=NEW.sample_id) AND m.node_id=a.node_id AND (strftime('%Y-%m-%dT%H:%M:%SZ',substr(m.captured_at,1,19))=substr(m.captured_at,1,19)||'Z' AND unixepoch(substr(m.captured_at,1,19))>=0)
        AND (m.node_id,unixepoch(substr(m.captured_at,1,19))/3600*3600) NOT IN (SELECT node_id,hour_unix FROM metric_history_hours_dirty);
END;
