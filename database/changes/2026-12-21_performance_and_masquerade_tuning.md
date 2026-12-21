# 2026-12-21 性能优化与伪装模式变更

## 目的
- 为 Hysteria2 节点增加零回源静态伪装模式（`masquerade_type`：`proxy` / `string`），避免公网扫描器触发反向代理回源流量损耗。
- 为 `node_traffic_history.recorded_at` 增加索引，支撑面板定时分批清理历史流量数据，避免全表扫描。
- 将 Agent 默认心跳上报间隔由 `2` 秒调整为 `10` 秒，降低控制面请求量、流量损耗与 MySQL 写入压力。

## 范围
- 迁移脚本：`database/migrations/2026-12-21_performance_and_masquerade_tuning.sql`
- 基线 Schema：`database/schema.sql`

## 影响的表 / 列 / 索引
- `server_nodes`
  - 新增列 `masquerade_type ENUM('proxy', 'string') NOT NULL DEFAULT 'proxy'`（位于 `disable_loss_compensation` 之后）。
  - 修改列 `agent_report_interval_seconds` 默认值为 `10`，并将原值为 `2` 的记录更新为 `10`。
- `node_traffic_history`
  - 新增索引 `idx_node_traffic_history_recorded_at (recorded_at)`。
- `node_agents`
  - 修改列 `report_interval_seconds` 默认值为 `10`，并将原值为 `2` 的记录更新为 `10`。

## 执行顺序
1. 面板启动时由 `migrationService.ensureUpToDate` 自动按文件名顺序执行（或手动在目标库执行该 SQL）。
2. 该脚本对新增列与新增索引使用 `information_schema` 存在性判断，支持重复执行。
3. 心跳间隔更新仅命中值为 `2` 的存量记录，重复执行不会覆盖用户自定义的非 `2` 秒间隔。

## 回滚方案
```sql
ALTER TABLE server_nodes MODIFY COLUMN agent_report_interval_seconds INT NOT NULL DEFAULT 2;
UPDATE server_nodes SET agent_report_interval_seconds = 2 WHERE agent_report_interval_seconds = 10;
ALTER TABLE node_agents MODIFY COLUMN report_interval_seconds INT NOT NULL DEFAULT 2;
UPDATE node_agents SET report_interval_seconds = 2 WHERE report_interval_seconds = 10;
ALTER TABLE node_traffic_history DROP INDEX idx_node_traffic_history_recorded_at;
ALTER TABLE server_nodes DROP COLUMN masquerade_type;
```
回滚后需同步回滚面板与 Agent 代码版本。

## 验证方法
- 检查 `SHOW COLUMNS FROM server_nodes LIKE 'masquerade_type';` 返回 `enum('proxy','string')`，默认 `proxy`。
- 检查 `SHOW INDEX FROM node_traffic_history WHERE Key_name = 'idx_node_traffic_history_recorded_at';` 存在索引。
- 检查 `SELECT agent_report_interval_seconds FROM server_nodes;` 与 `SELECT report_interval_seconds FROM node_agents;` 默认及存量 `2` 已更新为 `10`。

## 风险说明
- `masquerade_type` 默认为 `proxy`，存量节点行为完全不变，仅在用户主动切换为 `string` 后生效。
- 心跳默认改为 `10` 秒后，面板离线判定宽限（`3 × report_interval`）同步调整为 `30` 秒；监控采样仍保持 `5` 秒一次并在心跳中批量上报，图表精度不受影响。
