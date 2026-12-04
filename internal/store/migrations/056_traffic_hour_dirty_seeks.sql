-- Bound dirty-hour membership to its exact non-null primary key.
-- Preserve all 055 invalidation conditions and cache/source state.
DROP TRIGGER traffic_history_hours_insert;
DROP TRIGGER traffic_history_hours_delete;
DROP TRIGGER traffic_history_hours_update_old;
DROP TRIGGER traffic_history_hours_update_new;
CREATE TRIGGER traffic_history_hours_insert BEFORE INSERT ON traffic_rollups
WHEN (NEW.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',NEW.bucket_at)=NEW.bucket_at AND unixepoch(NEW.bucket_at)>=0 AND unixepoch(NEW.bucket_at)%NEW.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600
 WHERE NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600);
END;
CREATE TRIGGER traffic_history_hours_delete BEFORE DELETE ON traffic_rollups
WHEN (OLD.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',OLD.bucket_at)=OLD.bucket_at AND unixepoch(OLD.bucket_at)>=0 AND unixepoch(OLD.bucket_at)%OLD.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600
 WHERE NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600);
END;
CREATE TRIGGER traffic_history_hours_update_old BEFORE UPDATE ON traffic_rollups
WHEN (OLD.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',OLD.bucket_at)=OLD.bucket_at AND unixepoch(OLD.bucket_at)>=0 AND unixepoch(OLD.bucket_at)%OLD.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT OLD.node_id,unixepoch(OLD.bucket_at)/3600*3600
 WHERE NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty WHERE node_id=OLD.node_id AND hour_unix=unixepoch(OLD.bucket_at)/3600*3600);
END;
CREATE TRIGGER traffic_history_hours_update_new BEFORE UPDATE ON traffic_rollups
WHEN (NEW.bucket_seconds IN (60,300) AND strftime('%Y-%m-%dT%H:%M:%SZ',NEW.bucket_at)=NEW.bucket_at AND unixepoch(NEW.bucket_at)>=0 AND unixepoch(NEW.bucket_at)%NEW.bucket_seconds=0)
BEGIN
 DELETE FROM traffic_history_hours WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600;
 INSERT INTO traffic_history_hours_dirty SELECT NEW.node_id,unixepoch(NEW.bucket_at)/3600*3600
 WHERE NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty WHERE node_id=NEW.node_id AND hour_unix=unixepoch(NEW.bucket_at)/3600*3600);
END;
