# 2026-12-22 品牌与底层标识重命名为 PrismMX

## 目的
将项目从单协议时期遗留的 `Hysteria2MX` / `mxinhy` 命名统一重构为 `PrismMX` / `prismmx`，以匹配当前多协议（Hysteria2、VLESS + REALITY）、多节点 Agent 与分流规则控制面的定位。

## 范围与影响对象
- `server_nodes`
  - `agent_install_path`：默认值 `'/usr/local/bin/mxinhy-agent'` → `'/usr/local/bin/prismmx-agent'`
  - `agent_config_path`：默认值 `'/etc/mxinhy-agent.json'` → `'/etc/prismmx-agent.json'`
  - `agent_service_name`：默认值 `'mxinhy-agent'` → `'prismmx-agent'`
  - 仅条件更新仍为旧默认值的记录，保留自定义路径或服务名。
- `system_settings`
  - `site_title`、`smtp_from_name`：仅当当前值仍为 `'Hysteria2 Panel'` 时更新为 `'PrismMX'`。

## 可重复性
迁移脚本采用 `MODIFY COLUMN` 与带旧值条件的 `UPDATE`，可重复执行，不会产生重复数据或覆盖用户自定义值。

## 执行顺序
1. 备份当前数据库与面板/Agent 配置文件。
2. 先完成在线节点 Agent 服务的平滑迁移或维护窗口准备（因为 `server_nodes` 中的路径与服务名会切到 `prismmx-agent`）。
3. 执行 `database/migrations/2026-12-22_rename_brand_to_prismmx.sql`（或由新版 `prismmx-panel` 启动时自动执行）。
4. 部署并启动 `prismmx-panel` 与各节点 `prismmx-agent`（`0.1.15`），清理旧 `mxinhy-panel` / `mxinhy-agent` 服务单元。

## 回滚方案
1. 恢复迁移前备份或将 `server_nodes` 默认值及记录改回 `mxinhy-agent` 路径/服务名，并将 `system_settings` 改回原值。
2. 切回上一个 release 目录及 `mxinhy-panel` systemd 服务。
3. 将对应节点切回 `mxinhy-agent` 服务。

## 校验方法
1. `SHOW COLUMNS FROM server_nodes LIKE 'agent_%';` 确认默认值为 `prismmx-agent` 系列。
2. `SELECT id, agent_install_path, agent_config_path, agent_service_name FROM server_nodes;` 确认记录已更新且自定义项未被误改。
3. `SELECT setting_key, setting_value FROM system_settings WHERE setting_key IN ('site_title', 'smtp_from_name');` 确认已更新为 `PrismMX`。

## 风险与配合说明
- 仅更新数据库不会自动重命名远端节点上正在运行的 systemd 服务与配置文件。若节点仍运行 `mxinhy-agent`，面板执行卸载/日志读取/重启等操作前需先完成节点侧 Agent 服务迁移，避免服务名或日志路径不一致。
- 新版 Agent（`0.1.15`）会在运行时自动清理旧的 `mxinhy-logging.conf`、`/etc/logrotate.d/mxinhy-agent`、`/etc/sysctl.d/99-mxinhy-udp-buffer.conf` 以及 `mxinhy_hop` / `MXINHY_HOP` 端口跳跃规则。
