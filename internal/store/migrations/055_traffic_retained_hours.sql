-- Derived retained-traffic hours; authoritative rollups and exact fallback remain.
CREATE TABLE traffic_history_hours (
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 hour_unix INTEGER NOT NULL,
 rx_low INTEGER NOT NULL CHECK(rx_low BETWEEN 0 AND 4294967295),
 rx_high INTEGER NOT NULL CHECK(rx_high BETWEEN 0 AND 4294967295),
 tx_low INTEGER NOT NULL CHECK(tx_low BETWEEN 0 AND 4294967295),
 tx_high INTEGER NOT NULL CHECK(tx_high BETWEEN 0 AND 4294967295),
 PRIMARY KEY(node_id,hour_unix)
) WITHOUT ROWID;
CREATE TABLE traffic_history_hours_dirty (
 node_id TEXT NOT NULL, hour_unix INTEGER NOT NULL,
 PRIMARY KEY(node_id,hour_unix)
) WITHOUT ROWID;
CREATE INDEX idx_traffic_rollups_uncanonical_hours ON traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes)
 WHERE (typeof(rx_bytes)='integer' AND typeof(tx_bytes)='integer' AND (bucket_seconds IN (60,300)
	AND strftime('%Y-%m-%dT%H:%M:%SZ',bucket_at)=bucket_at
	AND unixepoch(bucket_at)>=0 AND unixepoch(bucket_at)%bucket_seconds=0)) IS NOT TRUE;
INSERT INTO traffic_history_hours
SELECT node_id,unixepoch(bucket_at)/3600*3600,SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)&4294967295)&4294967295,
	(SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)>>32)+
	 (SUM((CASE WHEN rx_bytes>0 THEN rx_bytes ELSE 0 END)&4294967295)>>32))&4294967295,
	SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)&4294967295)&4294967295,
	(SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)>>32)+
	 (SUM((CASE WHEN tx_bytes>0 THEN tx_bytes ELSE 0 END)&4294967295)>>32))&4294967295
FROM traffic_rollups INDEXED BY idx_traffic_rollups_history_cover
WHERE (typeof(rx_bytes)='integer' AND typeof(tx_bytes)='integer' AND (bucket_seconds IN (60,300)
	AND strftime('%Y-%m-%dT%H:%M:%SZ',bucket_at)=bucket_at
	AND unixepoch(bucket_at)>=0 AND unixepoch(bucket_at)%bucket_seconds=0)) AND EXISTS(SELECT 1 FROM nodes WHERE id=traffic_rollups.node_id)
GROUP BY node_id,unixepoch(bucket_at)/3600*3600;
CREATE TRIGGER traffic_history_hours_insert BEFORE INSERT ON traffic_rollups
WHEN (NEW.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',NEW.bucket_at)=NEW.bucket_at AND unixepoch(NEW.bucket_at)>=0 AND unixepoch(NEW.bucket_at)%NEW.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600
 WHERE (NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600) NOT IN (SELECT node_id,hour_unix FROM traffic_history_hours_dirty);
END;
CREATE TRIGGER traffic_history_hours_delete BEFORE DELETE ON traffic_rollups
WHEN (OLD.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',OLD.bucket_at)=OLD.bucket_at AND unixepoch(OLD.bucket_at)>=0 AND unixepoch(OLD.bucket_at)%OLD.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600
 WHERE (OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600) NOT IN (SELECT node_id,hour_unix FROM traffic_history_hours_dirty);
END;
CREATE TRIGGER traffic_history_hours_update_old BEFORE UPDATE ON traffic_rollups
WHEN (OLD.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',OLD.bucket_at)=OLD.bucket_at AND unixepoch(OLD.bucket_at)>=0 AND unixepoch(OLD.bucket_at)%OLD.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600
 WHERE (OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600) NOT IN (SELECT node_id,hour_unix FROM traffic_history_hours_dirty);
END;
CREATE TRIGGER traffic_history_hours_update_new BEFORE UPDATE ON traffic_rollups
WHEN (NEW.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',NEW.bucket_at)=NEW.bucket_at AND unixepoch(NEW.bucket_at)>=0 AND unixepoch(NEW.bucket_at)%NEW.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600
 WHERE (NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600) NOT IN (SELECT node_id,hour_unix FROM traffic_history_hours_dirty);
END;
