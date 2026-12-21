SET @has_masquerade_type := (
    SELECT COUNT(*)
    FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE()
      AND TABLE_NAME = 'server_nodes'
      AND COLUMN_NAME = 'masquerade_type'
);
SET @sql := IF(
    @has_masquerade_type = 0,
    'ALTER TABLE server_nodes ADD COLUMN masquerade_type ENUM(''proxy'', ''string'') NOT NULL DEFAULT ''proxy'' AFTER disable_loss_compensation',
    'SELECT 1'
);
PREPARE stmt FROM @sql;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @has_traffic_recorded_idx := (
    SELECT COUNT(*)
    FROM information_schema.STATISTICS
    WHERE TABLE_SCHEMA = DATABASE()
      AND TABLE_NAME = 'node_traffic_history'
      AND INDEX_NAME = 'idx_node_traffic_history_recorded_at'
);
SET @sql := IF(
    @has_traffic_recorded_idx = 0,
    'ALTER TABLE node_traffic_history ADD INDEX idx_node_traffic_history_recorded_at (recorded_at)',
    'SELECT 1'
);
PREPARE stmt FROM @sql;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

ALTER TABLE server_nodes
    MODIFY COLUMN agent_report_interval_seconds INT NOT NULL DEFAULT 10;

UPDATE server_nodes
SET agent_report_interval_seconds = 10
WHERE agent_report_interval_seconds = 2;

ALTER TABLE node_agents
    MODIFY COLUMN report_interval_seconds INT NOT NULL DEFAULT 10;

UPDATE node_agents
SET report_interval_seconds = 10
WHERE report_interval_seconds = 2;
