export type ServiceStatus = 'running' | 'degraded' | 'stopped'
export type UserStatus = 'active' | 'suspended'
export type ServiceAction = 'start' | 'stop' | 'restart' | 'status' | 'upgrade-agent'
export type TlsMode = 'acme' | 'self_signed'
export type AdminRole = 'super_admin' | 'operator' | 'auditor' | 'viewer'
export type AdminStatus = 'active' | 'disabled'
export type NodeDeployMode = 'ssh' | 'local'
export type ProtocolMode = 'hysteria2' | 'vless_reality' | 'dual'
export type NodeLogSource = 'service' | 'agent'
export type NodeManageMode = 'agent' | 'ssh'
export type AgentStatus = 'pending' | 'online' | 'offline' | 'error'

export interface CPUProtectionConfig {
  enabled: boolean
  high_percent: number
  low_percent: number
  max_quota_percent: number
  min_quota_percent: number
}

export interface CPUProtectionState {
  config: CPUProtectionConfig
  configured: boolean
  applied: boolean
}
export type Permission =
  | '*'
  | 'panel.view'
  | 'node.view'
  | 'node.manage'
  | 'user.view'
  | 'user.manage'
  | 'config.view'
  | 'config.manage'
  | 'service.view'
  | 'service.manage'
  | 'logs.view'
  | 'traffic.sync'
  | 'audit.view'
  | 'appearance.manage'
  | 'notification.manage'
  | 'system.upgrade'
  | 'admin.manage'
  | 'job.view'

export interface RemoteCommandResult {
  command: string
  output: string
  exitCode: number
}

export interface CommandJob {
  id: string
  action: 'install' | 'uninstall'
  status: 'pending' | 'running' | 'done' | 'error'
  message: string
  result: RemoteCommandResult | null
  created_at: string
  updated_at: string
}

export interface PanelMetrics {
  nodeCount: number
  userCount: number
  activeUserCount: number
  quotaTotalGb: number
  quotaUsedGb: number
}

export interface PaginationMeta {
  page: number
  pageSize: number
  total: number
  totalPages: number
}

export interface PaginatedResult<T> {
  items: T[]
  pagination: PaginationMeta
}

export interface NodeAgentInfo {
	 system_metrics?: NodeSystemMetrics | null
  agent_id: string
  status: AgentStatus
  version: string
  report_interval_seconds: number
  task_poll_interval_seconds: number
  installed_at: string | null
  last_seen_at: string | null
  last_ip: string | null
  last_error: string | null
  last_service_status: string
  last_service_message: string
  last_total_rx: number
  last_total_tx: number
  last_user_count: number
  last_online_count: number
}

export interface HysteriaNodeConfig {
	 obfs_enabled: boolean
  id: number
  current_node: number
  deploy_mode: NodeDeployMode
  protocol_mode?: ProtocolMode
  vless_listen_port?: number
  vless_service_name?: string
  vless_config_path?: string
  vless_api_listen?: string
  reality_dest?: string
  reality_server_names?: string
  reality_private_key?: string
  reality_private_key_saved?: boolean
  reality_public_key?: string
  reality_short_ids?: string
  reality_fingerprint?: string
  reality_flow?: string
  reality_xver?: number
  name: string
  host: string
  ssh_port: number
  ssh_username: string
  ssh_auth_type: 'password' | 'key'
  ssh_password_saved?: boolean
  sudo_password_saved?: boolean
  traffic_stats_secret_saved?: boolean
  obfs_password_saved?: boolean
  ssh_password: string | null
  ssh_private_key_path: string | null
  ssh_private_key_uploaded?: boolean
  ssh_private_key_name?: string | null
  ssh_public_key_name?: string | null
  sudo_password: string | null
  install_script: string
  service_name: string
  config_path: string
  listen_port: number
  port_hop_enabled?: boolean
  port_hop_range?: string
  port_hop_interval_seconds?: number
  traffic_stats_listen: string
  traffic_stats_secret: string
  tls_mode: TlsMode
  tls_cert_path: string | null
  tls_key_path: string | null
  domain: string
  acme_email: string
  obfs_password: string
  masquerade_type?: 'proxy' | 'string'
  masquerade_url: string
  disable_loss_compensation: boolean
  bandwidth_up_mbps: number
  bandwidth_down_mbps: number
  udp_buffer_mb?: number
  manage_mode: NodeManageMode
  agent_enabled: boolean
  agent_report_interval_seconds: number
  agent_task_poll_interval_seconds: number
  watchdog_interval_seconds?: number
  agent_install_path: string
  agent_config_path: string
  agent_service_name: string
  agent?: NodeAgentInfo | null
  created_at: string
  updated_at: string
}

export interface HysteriaNodePayload {
	 obfs_enabled: boolean
  name: string
  deploy_mode: NodeDeployMode
  protocol_mode: ProtocolMode
  vless_listen_port: number
  vless_service_name: string
  vless_config_path: string
  vless_api_listen: string
  reality_dest: string
  reality_server_names: string
  reality_private_key: string
  reality_private_key_saved?: boolean
  reality_public_key: string
  reality_short_ids: string
  reality_fingerprint: string
  reality_flow: string
  reality_xver: number
  host: string
  ssh_port: number
  ssh_username: string
  ssh_auth_type: 'password' | 'key'
  ssh_password_saved?: boolean
  sudo_password_saved?: boolean
  traffic_stats_secret_saved?: boolean
  obfs_password_saved?: boolean
  ssh_password: string
  ssh_private_key_path: string
  ssh_private_key_token?: string
  ssh_private_key_uploaded?: boolean
  ssh_private_key_name?: string
  ssh_public_key_name?: string
  sudo_password: string
  install_script: string
  service_name: string
  config_path: string
  listen_port: number
  port_hop_enabled: boolean
  port_hop_range: string
  port_hop_interval_seconds: number
  traffic_stats_listen: string
  traffic_stats_secret: string
  tls_mode: TlsMode
  tls_cert_path: string
  tls_key_path: string
  domain: string
  acme_email: string
  obfs_password: string
  masquerade_type: 'proxy' | 'string'
  masquerade_url: string
  disable_loss_compensation: boolean
  bandwidth_up_mbps: number
  bandwidth_down_mbps: number
  udp_buffer_mb: number
  manage_mode: NodeManageMode
  agent_enabled: boolean
  agent_report_interval_seconds: number
  agent_task_poll_interval_seconds: number
  watchdog_interval_seconds: number
  agent_install_path: string
  agent_config_path: string
  agent_service_name: string
}

export interface SshKeyUploadResult {
  token: string
  private_key_name: string
  public_key_name: string
}

export interface HysteriaUser {
  id: number
  public_id: string
  node_id: number
  node_name?: string
  username: string
  auth_password: string
  status: UserStatus
  quota_gb: number
  used_gb: number
  speed_limit_mbps: number
  expires_at: string | null
  created_at: string
  updated_at: string
}

export interface HysteriaUserPayload {
  node_id: number
  username: string
  auth_password: string
  status: UserStatus
  quota_gb: number
  used_gb: number
  speed_limit_mbps: number
  expires_at: string | null
}

export type LogicalUserStatus = 'normal' | 'partial_abnormal'

export interface LogicalUserNode {
  id: number
  name: string
}

export interface HysteriaLogicalUser {
  username: string
  status: LogicalUserStatus
  node_count: number
  quota_gb: number
  used_gb: number
  abnormal_count: number
  nodes: LogicalUserNode[]
  details: HysteriaUser[]
}

export interface HysteriaPanelState {
  node: HysteriaNodeConfig | null
  service: RemoteCommandResult
  metrics: PanelMetrics
}

export interface AuditLogItem {
  id: number
  admin_id: number | null
  admin_username: string | null
  admin_display_name: string | null
  action: string
  target_type: string
  target_id: string | null
  ip_address: string | null
  details: Record<string, unknown>
  created_at: string
}

export interface HysteriaOnlineClient {
  id: string
  connections: number
}

export interface UserTrafficStats {
  node_id: number
  username: string
  rx: number
  tx: number
  rx_bps?: number
  tx_bps?: number
  sampled_at_ms?: number
  live_used_bytes?: number
  live_used_gb?: number
  rx_human: string
  tx_human: string
  total_human: string
}

export interface NodeTrafficHistoryItem {
  recorded_at: string
  total_rx: number
  total_tx: number
}

export interface TrafficNodeSummary {
  id: number
  name: string
  host: string
  onlineCount: number
  userCount: number
  totalRx: number
  totalTx: number
  recordedAt: string
}

export interface TrafficOverviewResponse extends PaginatedResult<TrafficNodeSummary> {
  series: NodeTrafficHistoryItem[]
}

export interface HysteriaStreamItem {
  state?: string
  auth?: string
  connection?: number
  stream?: number
  req_addr?: string
  hooked_req_addr?: string
  tx?: number
  rx?: number
  initial_at?: string
  last_active_at?: string
}

export interface AuthSession {
  id: number
  username: string
  displayName: string
  role: AdminRole
  status: AdminStatus
  permissions: Permission[]
  token: string
  expiresAt: number
}

export interface AdminUser {
  id: number
  username: string
  display_name: string
  role: AdminRole
  status: AdminStatus
  last_login_at: string | null
  created_at: string
  updated_at: string
}

export interface AdminUserPayload {
  username: string
  display_name: string
  role: AdminRole
  status: AdminStatus
  password?: string
}

export interface LoginBackgroundConfig {
  customUrl: string
}

export interface SetupStatus {
  configured: boolean
  databaseReady: boolean
  requiresSetup: boolean
  message: string
  setupMode?: 'fresh' | 'ready'
}

export interface SetupPayload {
  host: string
  port: number
  database: string
  username: string
  password: string
  charset?: string
  public_api_base_url?: string
  admin_username?: string
  admin_password?: string
}

export interface SystemSettings {
  site_title: string
  public_api_base_url: string
  site_icon_url: string
  login_background_url: string
  console_background_url: string
  mock_panel_enabled: boolean
  mock_node_count: number
  mock_user_count: number
  mock_running_node_count: number
  mock_degraded_node_count: number
  mock_stopped_node_count: number
  mock_suspended_user_count: number
  bruteforce_enabled: boolean
  bruteforce_max_attempts: number
  bruteforce_window_minutes: number
  bruteforce_lock_minutes: number
  retention_agent_tasks_days: number
  retention_traffic_history_days: number
  retention_audit_logs_days: number
}

export interface PublicAppSettings {
  site_title: string
  site_icon_url: string
  login_background_url: string
  console_background_url: string
}

export interface UserSubscriptionInfo {
  url: string
  clash_url?: string
  clash_minimal_url?: string
  rule_providers?: Record<string, string>
  rule_provider_snippet?: string
  username: string
  node_count: number
  nodes: Array<{
    id: number
    name: string
  }>
}

export type RoutingRuleScope = 'global' | 'user'
export type RoutingRuleTier = 'force' | 'normal'
export type RoutingRuleMatchType = 'DOMAIN' | 'DOMAIN-SUFFIX' | 'DOMAIN-KEYWORD' | 'IP-CIDR' | 'IP-CIDR6'
export type RoutingRuleAction = 'PROXY' | 'DIRECT' | 'REJECT'

export interface RoutingRuleItem {
  id: number
  scope: RoutingRuleScope
  username: string
  tier: RoutingRuleTier
  match_type: RoutingRuleMatchType
  pattern: string
  action: RoutingRuleAction
  priority: number
  enabled: boolean
  note: string
  created_at: string
  updated_at: string
}

export interface RoutingRuleSettings {
  default_action: 'PROXY' | 'DIRECT'
  bypass_private: boolean
  update_interval_hours: number
}

export interface RoutingRuleConflict {
  kind: string
  message: string
  match_type: string
  pattern: string
  winner_id?: number
  loser_id?: number
}

export interface RoutingRulesResponse {
  items: RoutingRuleItem[]
  settings: RoutingRuleSettings
  conflicts: RoutingRuleConflict[]
  usernames: string[]
}

export interface RoutingRulesPreview {
  username: string
  mode: string
  settings: RoutingRuleSettings
  conflicts: RoutingRuleConflict[]
  rules_yaml: string
}

export interface SystemHealthIssue {
  level: 'error' | 'warning' | 'info'
  title: string
  message: string
}

export interface SystemHealth {
  ok: boolean
  checked_at: string
  issues: SystemHealthIssue[]
}

export interface NotificationSettings {
  smtp_enabled: boolean
  smtp_host: string
  smtp_port: number
  smtp_encryption: 'none' | 'ssl' | 'tls'
  smtp_username: string
  smtp_password: string
  smtp_password_configured: boolean
  smtp_from_email: string
  smtp_from_name: string
  node_alert_enabled: boolean
  node_alert_timeout_seconds: number
  smtp_notify_email: string
}

export interface NodeSystemMetrics {
  sampled_at_ms: number
  boot_id: string
  cpu_cores: number
  cpu_percent: number | null
  memory_total: number
  memory_used: number
  memory_percent: number
  swap_total: number
  swap_used: number
  swap_percent: number
  disk_total: number
  disk_used: number
  disk_percent: number
  load1: number
  uptime_seconds: number
  network_rx: number
  network_tx: number
  rx_bytes_per_second: number | null
  tx_bytes_per_second: number | null
}
export interface NodeMonitorPoint {
  sampled_at_ms: number
  cpu_percent: number | null
  cpu_peak: number | null
  memory_percent: number
  swap_percent: number
  disk_percent: number
  load1: number
  rx_bytes_per_second: number | null
  tx_bytes_per_second: number | null
}
export interface MonitorNode {
  id: number
  name: string
  host: string
  agent_enabled: boolean
  obfs_enabled: boolean
}
export interface NodeMonitorData {
  latest_agent_version: string
  node_id: number
  latest: NodeSystemMetrics | null
  points: NodeMonitorPoint[]
  abnormal: boolean
  fresh: boolean
  agent: NodeAgentInfo | null
  from_ms: number
  to_ms: number
  bucket_ms: number
  retention_days: number
}
