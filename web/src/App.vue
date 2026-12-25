<script setup lang="ts">
import { formatLogText } from './logText'
import NodeLossCompensation from './components/NodeLossCompensation.vue'
import NodePortHopSettings from './components/NodePortHopSettings.vue'
import NodeRadioGroup from './components/NodeRadioGroup.vue'
import ToggleSwitch from './components/ToggleSwitch.vue'
import NodeObfsSettings from './components/NodeObfsSettings.vue'
import CPUProtectionDialog from './components/CPUProtectionDialog.vue'
import VersionUpdateDialog from './components/VersionUpdateDialog.vue'
import type { ECharts } from 'echarts/core'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchCurrentSession, getStoredSession, login, logout } from './services/authService'
import {
  createAdmin,
  fetchAppSettings,
  fetchAuditLogs,
  fetchAdmins,
  fetchNotificationSettings,
  fetchNodes,
  fetchNodeSecret,
  generateRealityKeyPair,
  probeRealityTarget,
  fetchOnlineClientPage,
  createNodeWithInstall,
  createUser,
  deleteAdmin,
  deleteNode,
  deleteUser,
  deployHysteriaConfig,
  fetchSystemSettings,
  fetchSystemHealth,
  fetchLogs,
  fetchPanelState,
  fetchStreamPage,
  fetchLogicalUsers,
  fetchUserSubscriptionInfo,
  fetchUserTrafficStats,
  subscribeUserTrafficStream,
  fetchTrafficHistory,
  installHysteria,
  performServiceAction,
  refreshUserSubscription,
  saveNodeConfig,
  syncTrafficUsage,
  sendTestNotification,
  uninstallHysteria,
  uploadNodeSshKey,
  updateNotificationSettings,
  updateSystemSettings,
  updateAdmin,
  updateUser,
} from './services/hysteriaService'
import type { RealityProbeResult, UserTrafficStreamEvent } from './services/hysteriaService'
import { applyMockPanelConfig, getMockNodeRuntimeStatuses, isMockPanelEnabled } from './services/mockPanelData'
import { fetchSetupStatus, initializeSetup } from './services/setupService'
import { checkVersion, upgradeVersion } from './services/versionService'
import {
  buildLoginBackgroundUrl,
  DEFAULT_LOGIN_BACKGROUND_CONFIG,
  readCachedConsoleBackgroundUrl,
  sanitizeBackgroundUrl,
  writeCachedConsoleBackgroundUrl,
} from './services/loginBackgroundService'
import type {
  AdminRole,
  AdminStatus,
  AdminUser,
  AdminUserPayload,
  AuditLogItem,
  AuthSession,
  HysteriaNodeConfig,
  HysteriaLogicalUser,
  HysteriaNodePayload,
  HysteriaPanelState,
  HysteriaUser,
  HysteriaUserPayload,
  LoginBackgroundConfig,
  NodeLogSource,
  NotificationSettings,
  NodeTrafficHistoryItem,
  PaginationMeta,
  Permission,
  PublicAppSettings,
  RemoteCommandResult,
  ServiceStatus,
  SshKeyUploadResult,
  SetupPayload,
  SetupStatus,
  SystemHealth,
  SystemSettings,
  TrafficNodeSummary,
  UserSubscriptionInfo,
  UserTrafficStats,
} from './types'

const NodeMonitor = defineAsyncComponent(() => import('./components/NodeMonitor.vue'))
const RoutingRulesPanel = defineAsyncComponent(() => import('./components/RoutingRulesPanel.vue'))

let echartsInitPromise: Promise<(typeof import('echarts/core'))['init']> | null = null
async function loadEChartsInit() {
  if (!echartsInitPromise) {
    echartsInitPromise = Promise.all([
      import('echarts/core'),
      import('echarts/charts'),
      import('echarts/components'),
      import('echarts/renderers'),
    ]).then(([core, charts, components, renderers]) => {
      core.use([charts.LineChart, components.GridComponent, components.LegendComponent, components.TooltipComponent, renderers.CanvasRenderer])
      return core.init
    })
  }
  return echartsInitPromise
}

function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError'
}

const sections = [
  { id: 'overview', label: '总览' },
  { id: 'traffic', label: '流量统计' },
  { id: 'nodes', label: '节点配置' },
  { id: 'monitor', label: '节点监控' },
  { id: 'users', label: '用户管理' },
  { id: 'routingRules', label: '分流规则' },
  { id: 'logsAudit', label: '日志审计' },
  { id: 'appearance', label: '综合配置' },
  { id: 'notifications', label: '邮件通知' },
  { id: 'permissions', label: '权限控制' },
] as const

const listPageSizeOptions = [10, 20, 50, 100] as const
const trafficPageSizeOptions = [6, 12, 24, 48] as const

type SectionId = (typeof sections)[number]['id']

type UserEditorForm = {
  node_id: number
  username: string
  auth_password: string
  status: HysteriaUser['status']
  quota_gb: number
  used_gb: number
  speed_limit_mbps: number
  expires_at: string
}

type AdminEditorForm = {
  username: string
  display_name: string
  role: AdminRole
  status: AdminStatus
  password: string
}

type SetupEditorForm = SetupPayload

type ToastType = 'success' | 'error' | 'info'
type UserViewFilter = 'all' | 'abnormal' | 'single' | 'multi'
type UserTrafficRate = {
  rxMbps: number | null
  txMbps: number | null
}
type UserTrafficSnapshot = {
  capturedAt: number
  stats: Record<string, { rx: number, tx: number }>
}

const NODE_STATUS_SYNC_INTERVAL_MS = 60 * 1000

function createEmptyPanelState(): HysteriaPanelState {
  return {
    node: null,
    service: {
      command: '',
      output: '未配置节点',
      exitCode: 1,
    },
    metrics: {
      nodeCount: 0,
      userCount: 0,
      activeUserCount: 0,
      quotaTotalGb: 0,
      quotaUsedGb: 0,
    },
  }
}

function createPaginationMeta(pageSize = 10): PaginationMeta {
  return {
    page: 1,
    pageSize,
    total: 0,
    totalPages: 1,
  }
}

function createDefaultObfsPassword(): string {
  return `hy2-${Math.random().toString(36).slice(2, 10)}`
}

function createEmptyNodeForm(): HysteriaNodePayload {
  return {
    name: 'default-node',
    protocol_mode: 'hysteria2',
    vless_listen_port: 443,
    vless_service_name: 'xray',
    vless_config_path: '/usr/local/etc/xray/config.json',
    vless_api_listen: '127.0.0.1:10085',
    reality_dest: 'www.microsoft.com:443',
    reality_server_names: 'www.microsoft.com',
    reality_private_key: '',
    reality_private_key_saved: false,
    reality_public_key: '',
    reality_short_ids: '',
    reality_fingerprint: 'chrome',
    reality_flow: 'xtls-rprx-vision',
    reality_xver: 0,
    deploy_mode: 'ssh',
    host: '',
    ssh_port: 22,
    ssh_username: 'root',
    ssh_auth_type: 'password',
    ssh_password: '',
    ssh_private_key_path: '',
    ssh_private_key_token: '',
    ssh_private_key_uploaded: false,
    ssh_private_key_name: '',
    ssh_public_key_name: '',
    sudo_password: '',
    install_script: 'bash <(curl -fsSL https://get.hy2.sh/)',
    service_name: 'hysteria-server',
    config_path: '/etc/hysteria/config.yaml',
    listen_port: 443,
    port_hop_enabled: false,
    port_hop_range: '20000-40000',
    port_hop_interval_seconds: 30,
    traffic_stats_listen: '127.0.0.1:9999',
    traffic_stats_secret: '',
    tls_mode: 'self_signed',
    tls_cert_path: '/etc/hysteria/server.crt',
    tls_key_path: '/etc/hysteria/server.key',
    domain: '',
    acme_email: '',
    obfs_password: createDefaultObfsPassword(),
    obfs_enabled: true,
    masquerade_type: 'proxy',
    masquerade_url: 'https://www.bing.com',
    disable_loss_compensation: false,
    bandwidth_up_mbps: 200,
    bandwidth_down_mbps: 200,
    udp_buffer_mb: 16,
    manage_mode: 'agent',
    agent_enabled: true,
    agent_report_interval_seconds: 10,
    agent_task_poll_interval_seconds: 1,
    watchdog_interval_seconds: 30,
    agent_install_path: '/usr/local/bin/prismmx-agent',
    agent_config_path: '/etc/prismmx-agent.json',
    agent_service_name: 'prismmx-agent',
  }
}

function mapNodeToForm(node: HysteriaNodeConfig): HysteriaNodePayload {
  return {
    name: node.name,
    protocol_mode: node.protocol_mode ?? 'hysteria2',
    vless_listen_port: Number(node.vless_listen_port ?? 443),
    vless_service_name: node.vless_service_name ?? 'xray',
    vless_config_path: node.vless_config_path ?? '/usr/local/etc/xray/config.json',
    vless_api_listen: node.vless_api_listen ?? '127.0.0.1:10085',
    reality_dest: node.reality_dest ?? 'www.microsoft.com:443',
    reality_server_names: node.reality_server_names ?? 'www.microsoft.com',
    reality_private_key: '',
    reality_private_key_saved: Boolean(node.reality_private_key_saved),
    reality_public_key: node.reality_public_key ?? '',
    reality_short_ids: node.reality_short_ids ?? '',
    reality_fingerprint: node.reality_fingerprint ?? 'chrome',
    reality_flow: node.reality_flow ?? 'xtls-rprx-vision',
    reality_xver: Number(node.reality_xver ?? 0),
    deploy_mode: node.deploy_mode ?? 'ssh',
    host: node.host,
    ssh_port: Number(node.ssh_port),
    ssh_username: node.ssh_username,
    ssh_auth_type: node.ssh_auth_type,
    ssh_password: node.ssh_password ?? '',
    ssh_private_key_path: '',
    ssh_private_key_token: '',
    ssh_private_key_uploaded: Boolean(node.ssh_private_key_uploaded),
    ssh_private_key_name: node.ssh_private_key_name ?? '',
    ssh_public_key_name: node.ssh_public_key_name ?? '',
    sudo_password: node.sudo_password ?? '',
    install_script: node.install_script,
    service_name: node.service_name,
    config_path: node.config_path,
    listen_port: Number(node.listen_port),
    port_hop_enabled: Boolean(node.port_hop_enabled),
    port_hop_range: node.port_hop_range || '20000-40000',
    port_hop_interval_seconds: Number(node.port_hop_interval_seconds || 30),
    traffic_stats_listen: node.traffic_stats_listen || '127.0.0.1:9999',
    traffic_stats_secret: node.traffic_stats_secret ?? '',
    tls_mode: node.tls_mode,
    tls_cert_path: node.tls_cert_path ?? '/etc/hysteria/server.crt',
    tls_key_path: node.tls_key_path ?? '/etc/hysteria/server.key',
    domain: node.domain,
    acme_email: node.acme_email,
    obfs_password: node.obfs_password,
    obfs_enabled: node.obfs_enabled,
    masquerade_type: node.masquerade_type === 'string' ? 'string' : 'proxy',
    masquerade_url: node.masquerade_url,
    disable_loss_compensation: Boolean(node.disable_loss_compensation),
    bandwidth_up_mbps: Number(node.bandwidth_up_mbps),
    bandwidth_down_mbps: Number(node.bandwidth_down_mbps),
    udp_buffer_mb: Number(node.udp_buffer_mb ?? 0),
    manage_mode: node.manage_mode,
    agent_enabled: Boolean(node.agent_enabled),
    agent_report_interval_seconds: Number(node.agent_report_interval_seconds),
    agent_task_poll_interval_seconds: Number(node.agent_task_poll_interval_seconds),
    watchdog_interval_seconds: Number(node.watchdog_interval_seconds || 30),
    agent_install_path: node.agent_install_path,
    agent_config_path: node.agent_config_path,
    agent_service_name: node.agent_service_name,
  }
}

function createEmptyUserForm(): UserEditorForm {
  return {
    node_id: 0,
    username: '',
    auth_password: '',
    status: 'active',
    quota_gb: 300,
    used_gb: 0,
    speed_limit_mbps: 0,
    expires_at: '',
  }
}

function resolveDefaultUserNodeId(): number {
  return nodes.value[0]?.id ?? panel.value.node?.id ?? 0
}

function createEmptyAdminForm(): AdminEditorForm {
  return {
    username: '',
    display_name: '',
    role: 'viewer',
    status: 'active',
    password: '',
  }
}

function createEmptySetupForm(): SetupEditorForm {
  return {
    host: '127.0.0.1',
    port: 3306,
    database: 'prismmx',
    username: 'root',
    password: '',
    charset: 'utf8mb4',
    public_api_base_url: '',
    admin_username: 'admin',
    admin_password: '',
  }
}

function toDateTimeLocal(value: string | null): string {
  if (!value) return ''
  return value.replace(' ', 'T').slice(0, 16)
}

function normalizeDateTime(value: string): string | null {
  if (!value) return null
  const normalized = value.replace('T', ' ')
  return normalized.length === 16 ? `${normalized}:00` : normalized.slice(0, 19)
}

function sanitizeAdminUsername(value: string): string {
  return value.replace(/[^A-Za-z0-9]/g, '')
}

function assertAdminUsername(value: string): string {
  const normalized = sanitizeAdminUsername(value.trim())
  if (!normalized) {
    throw new Error('用户名不能为空')
  }
  if (!/^[A-Za-z0-9]+$/.test(normalized)) {
    throw new Error('用户名仅支持英文和数字')
  }
  return normalized
}

function handleLoginUsernameInput() {
  loginForm.value.username = sanitizeAdminUsername(loginForm.value.username)
}

function handleSetupAdminUsernameInput() {
  setupForm.value.admin_username = sanitizeAdminUsername(setupForm.value.admin_username ?? '')
}

function handleAdminUsernameInput() {
  adminForm.value.username = sanitizeAdminUsername(adminForm.value.username)
}

function isPasswordVisible(key: string): boolean {
  return Boolean(passwordVisibility.value[key])
}

const nodeSecretLoading=ref<Record<string,boolean>>({})
async function revealNodeObfs(){
 if(!editingNodeId.value||nodeForm.value.obfs_password||!nodeSecretSaved('obfs_password'))return
 const id=editingNodeId.value
 try{const result=await fetchNodeSecret(id,'obfs_password');if(editingNodeId.value===id&&showNodeModal.value&&!nodeForm.value.obfs_password)nodeForm.value.obfs_password=result.value}catch{showToast('密码读取失败，请重试','error')}
}
function nodeSecretSaved(field:string):boolean{return Boolean(nodes.value.find(n=>n.id===editingNodeId.value)?.[`${field}_saved` as keyof HysteriaNodeConfig])}
async function togglePasswordVisibility(key: string): Promise<void> {
 const fields:Record<string,string>={nodeSsh:'ssh_password',nodeSudo:'sudo_password',nodeTrafficSecret:'traffic_stats_secret',nodeRealityPrivateKey:'reality_private_key'}
 const field=fields[key]
 if(field && !isPasswordVisible(key) && editingNodeId.value && nodeSecretSaved(field) && !(nodeForm.value as any)[field]){
  if(nodeSecretLoading.value[key])return
  nodeSecretLoading.value[key]=true
  const id=editingNodeId.value
  try{const result=await fetchNodeSecret(id,field);if(editingNodeId.value!==id||!showNodeModal.value)return;if(!(nodeForm.value as any)[field])(nodeForm.value as any)[field]=result.value}
  catch{showToast('密码读取失败，请重试','error');return}
  finally{nodeSecretLoading.value[key]=false}
 }

  passwordVisibility.value[key] = !isPasswordVisible(key)
}

function mapUserToForm(user: HysteriaUser): UserEditorForm {
  return {
    node_id: user.node_id,
    username: user.username,
    auth_password: user.auth_password,
    status: user.status,
    quota_gb: Number(user.quota_gb),
    used_gb: Number(user.used_gb),
    speed_limit_mbps: Number(user.speed_limit_mbps),
    expires_at: toDateTimeLocal(user.expires_at),
  }
}

function getErrorMessage(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败，请稍后重试'
}

function clearNodeKeyFileSelection() {
  nodePrivateKeyFile.value = null
  if (nodePrivateKeyInput.value) {
    nodePrivateKeyInput.value.value = ''
  }
}

function syncNodeKeyState(form: HysteriaNodePayload) {
  form.ssh_private_key_token = ''
  form.ssh_private_key_uploaded = Boolean(form.ssh_private_key_uploaded || form.ssh_private_key_name)
  form.ssh_private_key_name = form.ssh_private_key_name ?? ''
  form.ssh_public_key_name = form.ssh_public_key_name ?? ''
  clearNodeKeyFileSelection()
}

function handleNodePrivateKeyFileChange(event: Event) {
  const target = event.target as HTMLInputElement
  nodePrivateKeyFile.value = target.files?.[0] ?? null
  nodeForm.value.ssh_private_key_token = ''
}

function openNodePrivateKeyPicker() {
  nodePrivateKeyInput.value?.click()
}

function applyUploadedNodeKey(result: SshKeyUploadResult) {
  nodeForm.value.ssh_private_key_token = result.token
  nodeForm.value.ssh_private_key_uploaded = true
  nodeForm.value.ssh_private_key_name = result.private_key_name
  nodeForm.value.ssh_public_key_name = result.public_key_name
  nodeForm.value.ssh_password = ''
  clearNodeKeyFileSelection()
}

function hasPermission(permission: Permission): boolean {
  if (!session.value) return false
  return session.value.permissions.includes('*') || session.value.permissions.includes(permission)
}

function canAccessSection(sectionId: SectionId): boolean {
  switch (sectionId) {
    case 'overview':
      return hasPermission('panel.view')
    case 'traffic':
      return hasPermission('panel.view')
    case 'monitor':
    case 'nodes':
      return hasPermission('node.view')
    case 'users':
      return hasPermission('user.view')
    case 'routingRules':
      return hasPermission('config.view')
    case 'logsAudit':
      return hasPermission('logs.view') || hasPermission('audit.view')
    case 'appearance':
      return hasPermission('appearance.manage')
    case 'notifications':
      return hasPermission('notification.manage')
    case 'permissions':
      return hasPermission('admin.manage')
  }
}

function resolveNodeRuntimeStatus(nodeId: number): ServiceStatus | 'unknown' {
  return nodeRuntimeStatuses.value[nodeId] ?? 'unknown'
}

function nodeRuntimeStatusLabel(nodeId: number): string {
  const status = resolveNodeRuntimeStatus(nodeId)
  return status === 'unknown' ? '检测中' : statusLabelMap[status]
}

function isNodeAgentOffline(node: HysteriaNodeConfig): boolean {
  return node.manage_mode === 'agent' && !!node.agent && node.agent.status !== 'online'
}

function shouldUninstallBeforeNodeDelete(node: HysteriaNodeConfig): boolean {
  return !isNodeAgentOffline(node)
}

function resolveAgentStatusClass(node: HysteriaNodeConfig): string {
  const status = node.agent?.status
  if (status === 'online') return 'running'
  if (status === 'error') return 'degraded'
  return 'suspended'
}

function resolveAgentStatusLabel(node: HysteriaNodeConfig): string {
  return node.agent ? agentStatusLabelMap[node.agent.status] : '未部署'
}

function resolveNodeManageLabel(node: HysteriaNodeConfig): string {
  return node.manage_mode === 'agent' ? 'Agent' : 'SSH'
}

function resolveNodeProtocolLabel(node: HysteriaNodeConfig): string {
  const mode = node.protocol_mode ?? 'hysteria2'
  if (mode === 'vless_reality') return 'VLESS+REALITY'
  if (mode === 'dual') return '双协议'
  return 'Hysteria2'
}

function resolveNodePortLabel(node: HysteriaNodeConfig): string {
  const mode = node.protocol_mode ?? 'hysteria2'
  if (mode === 'vless_reality') return `${node.vless_listen_port ?? 443}/tcp`
  if (mode === 'dual') return `${node.listen_port}/udp + ${node.vless_listen_port ?? 443}/tcp`
  return `${node.listen_port}/udp`
}
function resolveNodeDeployLabel(node: HysteriaNodeConfig): string {
  return node.deploy_mode === 'local' ? '本机' : '远端'
}

function ensureSectionAccess() {
  const allowed = visibleSections.value
  if (!allowed.find((item) => item.id === currentSection.value)) {
    currentSection.value = allowed[0]?.id ?? 'overview'
  }
}

const SECTION_STORAGE_KEY = 'prismmx_current_section'

function parseSectionId(raw: string | null | undefined): SectionId | null {
  const normalized = (raw ?? '').trim()
  return sections.some((item) => item.id === normalized) ? (normalized as SectionId) : null
}

function readInitialSection(): SectionId {
  if (typeof window === 'undefined') return 'overview'
  const fromHash = parseSectionId(window.location.hash.replace(/^#\/?/, ''))
  if (fromHash) return fromHash
  try {
    const fromStorage = parseSectionId(window.sessionStorage.getItem(SECTION_STORAGE_KEY))
    if (fromStorage) return fromStorage
  } catch {
    // ignore storage errors
  }
  return 'overview'
}

function syncSectionLocation(id: SectionId) {
  if (typeof window === 'undefined') return
  try {
    window.sessionStorage.setItem(SECTION_STORAGE_KEY, id)
  } catch {
    // ignore storage errors
  }
  const targetHash = `#${id}`
  if (window.location.hash !== targetHash) {
    window.history.replaceState(null, '', targetHash)
  }
}

const panel = ref<HysteriaPanelState>(createEmptyPanelState())
const currentSection = ref<SectionId>(readInitialSection())
const session = ref<AuthSession | null>(getStoredSession())
const appVersion = ref(import.meta.env.VITE_APP_VERSION || 'dev')
const latestVersion = ref<string | null>(null)
const versionUpdateAvailable = computed(() => latestVersion.value !== null)
const versionChecking = ref(false)
const versionUpgrading = ref(false)
const upgradeTargetVersion = ref<string | null>(null)
const versionUpgradeComplete = ref(false)
const versionUpgradeError = ref('')
let versionReloadTimer: ReturnType<typeof setTimeout> | undefined
const setupStatus = ref<SetupStatus | null>(null)
const setupSubmitting = ref(false)
const setupError = ref('')
const loginLoading = ref(false)
const loginError = ref('')
const authNotice = ref('')
const userFilter = ref('')
const userFilterKeyword = ref('')
const userViewFilter = ref<UserViewFilter>('all')
const busyAction = ref('')
const logsLoaded = ref(false)
const logsText = ref('')
const displayLogsText = computed(() => formatLogText(logsText.value))
const nodes = ref<HysteriaNodeConfig[]>([])
const nodesLoaded = ref(false)
const listLoadErrors = ref<Record<string, boolean>>({})
const nodePageSize = ref<(typeof listPageSizeOptions)[number]>(10)
const nodePage = ref(1)
const nodePagination = ref<PaginationMeta>(createPaginationMeta(nodePageSize.value))
const users = ref<HysteriaUser[]>([])
const logicalUsers = ref<HysteriaLogicalUser[]>([])
const usersLoaded = ref(false)
const userPageSize = ref<(typeof listPageSizeOptions)[number]>(10)
const userPage = ref(1)
const userPagination = ref<PaginationMeta>(createPaginationMeta(userPageSize.value))
const auditLogs = ref<AuditLogItem[]>([])
const auditLogsLoaded = ref(false)
const auditLogPageSize = ref<(typeof listPageSizeOptions)[number]>(10)
const auditLogPage = ref(1)
const auditLogPagination = ref<PaginationMeta>(createPaginationMeta(auditLogPageSize.value))
const systemHealth = ref<SystemHealth | null>(null)
const notificationSettingsLoaded = ref(false)
const onlineClientTotal = ref(0)
const streamTotal = ref(0)
const userTrafficStats = ref<UserTrafficStats[]>([])
const userTrafficRates = ref<Record<string, UserTrafficRate>>({})
const expandedLogicalUsers = ref<Record<string, boolean>>({})
const trafficHistory = ref<NodeTrafficHistoryItem[]>([])
const trafficNodeSummaries = ref<TrafficNodeSummary[]>([])
const trafficHistoryLoaded = ref(false)
const trafficPageSize = ref<(typeof trafficPageSizeOptions)[number]>(12)
const trafficPage = ref(1)
const trafficPagination = ref<PaginationMeta>(createPaginationMeta(trafficPageSize.value))
const trafficChartContainer = ref<HTMLDivElement | null>(null)
const logsOutputRef = ref<HTMLElement | null>(null)
const auditLogListRef = ref<HTMLElement | null>(null)
const admins = ref<AdminUser[]>([])
const adminsLoaded = ref(false)
const adminPageSize = ref<(typeof listPageSizeOptions)[number]>(10)
const adminPage = ref(1)
const adminPagination = ref<PaginationMeta>(createPaginationMeta(adminPageSize.value))
const nodeRuntimeStatuses = ref<Record<number, ServiceStatus | 'unknown'>>({})
const refreshingNodeStatuses = ref(false)
const operationOutput = ref<RemoteCommandResult | null>(null)
const nodeKeyUploading = ref(false)
const editingUserId = ref<number | null>(null)
const editingNodeId = ref<number | null>(null)
const cpuProtectionNode = ref<HysteriaNodeConfig | null>(null)
const editingAdminId = ref<number | null>(null)
const showNodeModal = ref(false)
const showUserModal = ref(false)
const showAdminModal = ref(false)
const nodeSaveLocked = ref(false)
const showUserDeleteModal = ref(false)
const showNodeDeleteModal = ref(false)
const showAdminDeleteModal = ref(false)
const showNodeAdvancedOptions = ref(false)
const showSubscriptionModal = ref(false)
const qrModalTitle = ref('')
const qrModalValue = ref('')
const subscriptionInfo = ref<UserSubscriptionInfo | null>(null)
const subscriptionUserId = ref<number | null>(null)
const toastMessage = ref('')
const toastType = ref<ToastType>('success')
const selectedLogNodeId = ref<number | null>(null)
const selectedLogSource = ref<NodeLogSource>('service')
const pendingDeleteUser = ref<HysteriaUser | null>(null)
const pendingDeleteNode = ref<HysteriaNodeConfig | null>(null)
const pendingDeleteAdmin = ref<AdminUser | null>(null)
const activeLogTab = ref<'logs' | 'audit'>('logs')
const logRefreshModes = ref<Record<'logs' | 'audit', 'auto' | 'manual'>>({ logs: 'auto', audit: 'auto' })
const auditLogRefreshMode = computed({
  get: () => logRefreshModes.value[activeLogTab.value],
  set: (mode: 'auto' | 'manual') => {
    logRefreshModes.value[activeLogTab.value] = mode
  },
})
let auditLogAutoRefreshTimer: number | null = null
let userFilterTimer: number | null = null
let logsRequestController: AbortController | null = null
let auditLogsRequestController: AbortController | null = null
let userTrafficStatsController: AbortController | null = null
let logsInFlight = false
let auditLogsInFlight = false
let userTrafficStatsInFlight = false

let toastTimer: number | null = null
let nodeStatusSyncTimer: number | null = null
let userTrafficStatsTimer: number | null = null
let stopUserTrafficStream: (() => void) | null = null
let previousUserTrafficSnapshot: UserTrafficSnapshot | null = null
let trafficChart: ECharts | null = null

const loginForm = ref({
  username: '',
  password: '',
})
const passwordVisibility = ref<Record<string, boolean>>({
  login: false,
  setupDb: false,
  setupAdmin: false,
  nodeSsh: false,
  nodeSudo: false,
  nodeTrafficSecret: false,
  admin: false,
})
const setupForm = ref<SetupEditorForm>(createEmptySetupForm())
const systemSettingsForm = ref<SystemSettings>({
  site_title: 'PrismMX',
  public_api_base_url: '',
  site_icon_url: '',
  login_background_url: '',
  console_background_url: '',
  mock_panel_enabled: false,
  mock_node_count: 6,
  mock_user_count: 32,
  mock_running_node_count: 4,
  mock_degraded_node_count: 1,
  mock_stopped_node_count: 1,
  mock_suspended_user_count: 4,
  bruteforce_enabled: true,
  bruteforce_max_attempts: 5,
  bruteforce_window_minutes: 15,
  bruteforce_lock_minutes: 15,
  retention_agent_tasks_days: 7,
  retention_traffic_history_days: 90,
  retention_audit_logs_days: 180,
})
const notificationSettingsForm = ref<NotificationSettings>({
  smtp_enabled: false,
  smtp_host: '',
  smtp_port: 587,
  smtp_encryption: 'tls',
  smtp_username: '',
  smtp_password: '',
  smtp_password_configured: false,
  smtp_from_email: '',
  smtp_from_name: 'PrismMX',
  node_alert_enabled: true,
  node_alert_timeout_seconds: 120,
  smtp_notify_email: '',
})
const monitorNodeId = ref<number | undefined>(undefined)
const nodeForm = ref<HysteriaNodePayload>(createEmptyNodeForm())
const userForm = ref<UserEditorForm>(createEmptyUserForm())
const adminForm = ref<AdminEditorForm>(createEmptyAdminForm())
const loginBackgroundConfig = ref<LoginBackgroundConfig>(DEFAULT_LOGIN_BACKGROUND_CONFIG)
const backgroundForm = ref<LoginBackgroundConfig>({ ...DEFAULT_LOGIN_BACKGROUND_CONFIG })
const appliedConsoleBackgroundUrl = ref(readCachedConsoleBackgroundUrl())
const previewTarget = ref<'console' | 'login'>('console')
const nodePrivateKeyFile = ref<File | null>(null)
const nodePrivateKeyInput = ref<HTMLInputElement | null>(null)

const statusLabelMap: Record<ServiceStatus, string> = {
  running: '运行中',
  degraded: '处理中',
  stopped: '已停止',
}

const userViewFilterOptions: Array<{ value: UserViewFilter, label: string }> = [
  { value: 'all', label: '全部用户' },
  { value: 'abnormal', label: '异常用户' },
  { value: 'single', label: '单节点用户' },
  { value: 'multi', label: '多节点用户' },
]

const adminRoleLabelMap: Record<AdminRole, string> = {
  super_admin: '超级管理员',
  operator: '运维管理员',
  auditor: '审计员',
  viewer: '只读成员',
}

const adminStatusLabelMap: Record<AdminStatus, string> = {
  active: '启用',
  disabled: '停用',
}

const agentStatusLabelMap = {
  pending: '待注册',
  online: '在线',
  offline: '离线',
  error: '异常',
} as const

const auditActionLabelMap: Record<string, string> = {
  'admin.create': '创建管理员',
  'admin.update': '更新管理员',
  'admin.delete': '删除管理员',
  'hysteria.deploy_config': '下发节点配置',
  'hysteria.install': '安装节点服务',
  'hysteria.service.restart': '重启节点服务',
  'hysteria.service.start': '启动节点服务',
  'hysteria.service.stop': '停止节点服务',
  'hysteria.service.upgrade-agent': '升级 Agent',
  'hysteria.sync_traffic': '同步节点流量',
  'hysteria.uninstall': '卸载节点服务',
  'node.create': '创建节点',
  'node.create_install': '创建并安装节点',
  'node.delete': '删除节点',
  'node.reality_keypair': '生成 REALITY 密钥对',
  'node.update': '更新节点',
  'notification_settings.test': '测试邮件通知',
  'notification_settings.update': '更新邮件通知配置',
  'routing_rule.batch': '批量导入分流规则',
  'routing_rule.create': '创建分流规则',
  'routing_rule.delete': '删除分流规则',
  'routing_rule.settings': '更新分流策略',
  'routing_rule.update': '更新分流规则',
  'system.upgrade': '系统升级',
  'system_settings.update': '更新系统配置',
  'user.create': '创建用户',
  'user.delete': '删除用户',
  'user.subscription.refresh': '刷新订阅链接',
  'user.update': '更新用户',
}

const nodeList = computed(() => nodes.value)

const visibleSections = computed(() => sections.filter((item) => canAccessSection(item.id)))
const insecureRemoteLogin = computed(() => {
  if (typeof window === 'undefined') return false
  const hostname = window.location.hostname
  return window.location.protocol !== 'https:' && !['localhost', '127.0.0.1', '::1'].includes(hostname)
})

const filteredLogicalUsers = computed(() => logicalUsers.value)

const filteredActiveUsers = computed(() => filteredLogicalUsers.value.filter((user) => user.abnormal_count === 0).length)
const filteredSuspendedUsers = computed(() => filteredLogicalUsers.value.filter((user) => user.abnormal_count > 0).length)
const filteredQuotaTotalGb = computed(() => filteredLogicalUsers.value.reduce((total, user) => total + Number(user.quota_gb || 0), 0))
const filteredQuotaUsedGb = computed(() => filteredLogicalUsers.value.reduce((total, user) => total + resolveLogicalUserUsedGb(user), 0))

const selectedLogNode = computed(() => nodeList.value.find((node) => node.id === selectedLogNodeId.value) ?? panel.value.node ?? null)
const selectedLogNodeUsesAgent = computed(() => {
  const node = selectedLogNode.value
  return Boolean(node && node.manage_mode === 'agent' && node.agent_enabled && node.agent)
})
const selectedLogHeading = computed(() => {
  if (selectedLogSource.value === 'agent') return 'Agent 运行日志'
  const mode = selectedLogNode.value?.protocol_mode ?? 'hysteria2'
  if (mode === 'vless_reality') return 'VLESS (Xray) 运行日志'
  if (mode === 'dual') return '双协议运行日志（Hysteria2 + Xray）'
  return 'Hysteria 运行日志'
})
const realtimeLogRefreshEnabled = computed(() => auditLogRefreshMode.value === 'auto' && (activeLogTab.value === 'audit' || selectedLogNodeUsesAgent.value))
const totalNodeCount = computed(() => panel.value.metrics.nodeCount)
const nodeOverview = computed(() => {
  const totals = {
    running: 0,
    degraded: 0,
    stopped: 0,
    unknown: 0,
  }

  for (const node of nodeList.value) {
    const status = resolveNodeRuntimeStatus(node.id)
    totals[status] += 1
  }

  return totals
})
const nodeOverviewRatio = computed(() => `${nodeOverview.value.running}/${totalNodeCount.value}`)
const nodeOverviewDetail = computed(() => {
  const overview = nodeOverview.value
  if (!totalNodeCount.value) return '暂无节点'
  return `异常 ${overview.degraded} · 停止 ${overview.stopped} · 检测中 ${overview.unknown}`
})
const activeUserRatio = computed(() => `${panel.value.metrics.activeUserCount}/${panel.value.metrics.userCount}`)
const onlineUserRatio = computed(() => `${onlineClientTotal.value}/${panel.value.metrics.userCount}`)
const appliedSiteTitle = ref('PrismMX')
const appearanceSiteTitle = computed(() => systemSettingsForm.value.site_title.trim() || 'PrismMX')
const appearanceApiBaseUrl = computed(() => systemSettingsForm.value.public_api_base_url.trim() || '未设置')
const appearanceMockSummary = computed(() => {
  if (!systemSettingsForm.value.mock_panel_enabled) return '已关闭'
  return `${systemSettingsForm.value.mock_node_count} 节点 / ${systemSettingsForm.value.mock_user_count} 用户`
})
const appearanceSecuritySummary = computed(() => {
  if (!systemSettingsForm.value.bruteforce_enabled) return '未启用'
  return `${systemSettingsForm.value.bruteforce_max_attempts} 次失败后锁定 ${systemSettingsForm.value.bruteforce_lock_minutes} 分钟`
})

const userTrafficStatsMap = computed(() => {
  const map: Record<string, UserTrafficStats> = {}
  for (const stat of userTrafficStats.value) {
    map[userTrafficKey(stat.node_id, stat.username)] = stat
  }
  return map
})

const userTrafficRateMap = computed(() => userTrafficRates.value)

const filteredRealtimeUsers = computed(() => {
  return filteredLogicalUsers.value.filter((group) => group.details.some((user) => Boolean(userTrafficStatsMap.value[userTrafficKey(user.node_id, user.username)]))).length
})

const aggregatedTrafficSeries = computed(() => {
  if (!trafficHistory.value.length) {
    return {
      timestamps: [] as string[],
      totalRxData: [] as number[],
      totalTxData: [] as number[],
      maxVal: 1,
    }
  }

  const timestamps = trafficHistory.value.map((item) => item.recorded_at)
  const totalRxData = trafficHistory.value.map((item) => item.total_rx)
  const totalTxData = trafficHistory.value.map((item) => item.total_tx)

  let maxVal = 0
  for (const val of [...totalRxData, ...totalTxData]) {
    if (val > maxVal) maxVal = val
  }

  return {
    timestamps,
    totalRxData,
    totalTxData,
    maxVal: maxVal || 1,
  }
})

const auditLogTotalPages = computed(() => auditLogPagination.value.totalPages)
const paginatedAuditLogs = computed(() => auditLogs.value)
const auditLogPageStart = computed(() => (auditLogPagination.value.total ? (auditLogPagination.value.page - 1) * auditLogPagination.value.pageSize + 1 : 0))
const auditLogPageEnd = computed(() => Math.min(auditLogPagination.value.page * auditLogPagination.value.pageSize, auditLogPagination.value.total))

const nodeModalTitle = computed(() => (editingNodeId.value ? '编辑节点' : '新增节点'))
const userModalTitle = computed(() => (editingUserId.value ? '编辑用户' : '新增用户'))
const adminModalTitle = computed(() => (editingAdminId.value ? '编辑管理员' : '新增管理员'))
const nodeSubmitLabel = computed(() => (editingNodeId.value ? '保存并同步' : '保存并安装'))
const protocolHasHysteria = computed(() => nodeForm.value.protocol_mode !== 'vless_reality')
const protocolHasVless = computed(() => nodeForm.value.protocol_mode !== 'hysteria2')
const realityProbeResult = ref<RealityProbeResult | null>(null)
const realityProbeBusy = ref(false)
const realityKeyBusy = ref(false)

async function handleGenerateRealityKeyPair() {
  if (realityKeyBusy.value) return
  realityKeyBusy.value = true
  try {
    const pair = await generateRealityKeyPair()
    nodeForm.value.reality_private_key = pair.private_key
    nodeForm.value.reality_public_key = pair.public_key
    if (!nodeForm.value.reality_short_ids.trim()) {
      nodeForm.value.reality_short_ids = pair.short_id
    }
    showToast('已生成新的 REALITY 密钥对', 'success')
  } catch (error) {
    showToast(error instanceof Error ? error.message : 'REALITY 密钥对生成失败', 'error')
  } finally {
    realityKeyBusy.value = false
  }
}

async function handleProbeReality() {
  if (realityProbeBusy.value) return
  realityProbeBusy.value = true
  realityProbeResult.value = null
  try {
    const serverName = nodeForm.value.reality_server_names.split(/[,\s]+/).filter(Boolean)[0] ?? ''
    realityProbeResult.value = await probeRealityTarget(nodeForm.value.reality_dest, serverName)
  } catch (error) {
    showToast(error instanceof Error ? error.message : 'REALITY 目标探测失败', 'error')
  } finally {
    realityProbeBusy.value = false
  }
}

const pendingDeleteNodeMessage = computed(() => {
  const nodeName = pendingDeleteNode.value?.name || '-'
  return `是否删除节点：${nodeName}`
})

const loginBackgroundStyle = computed(() => {
  const url = buildLoginBackgroundUrl(loginBackgroundConfig.value)
  if (!url) return {}
  return {
    backgroundImage: `linear-gradient(180deg, rgba(6, 10, 20, 0.2), rgba(6, 10, 20, 0.82)), url("${url}")`,
  }
})

const backgroundPreviewStyle = computed(() => {
  const url = buildLoginBackgroundUrl(backgroundForm.value)
  if (!url) return {}
  return {
    backgroundImage: `linear-gradient(180deg, rgba(6, 10, 20, 0.16), rgba(6, 10, 20, 0.72)), url("${url}")`,
  }
})

const consoleShellStyle = computed(() => {
  const url = sanitizeBackgroundUrl(appliedConsoleBackgroundUrl.value)
  if (!url) return {}
  return {
    backgroundImage: `linear-gradient(135deg, rgba(6, 11, 22, 0.52), rgba(8, 15, 28, 0.68)), url("${url}")`,
  }
})

const consolePreviewStyle = computed(() => {
  const url = sanitizeBackgroundUrl(systemSettingsForm.value.console_background_url)
  if (!url) return {}
  return {
    backgroundImage: `linear-gradient(135deg, rgba(6, 11, 22, 0.48), rgba(8, 15, 28, 0.66)), url("${url}")`,
  }
})

function applySiteIcon(url: string) {
  if (typeof document === 'undefined') return
  const existing = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  const link = existing ?? document.createElement('link')
  link.rel = 'icon'
  link.href = url || '/favicon.ico'
  if (!existing) {
    document.head.appendChild(link)
  }
}

function applySiteTitle(title: string) {
  const nextTitle = title.trim() || 'PrismMX'
  appliedSiteTitle.value = nextTitle
  if (typeof document === 'undefined') return
  document.title = nextTitle
}

function applyPublicAppSettings(settings: PublicAppSettings) {
  applySiteTitle(settings.site_title)
  applySiteIcon(settings.site_icon_url)
  const nextBackground = {
    customUrl: settings.login_background_url?.trim() || '',
  } satisfies LoginBackgroundConfig
  loginBackgroundConfig.value = nextBackground
  backgroundForm.value = { ...nextBackground }
  const nextConsoleBg = sanitizeBackgroundUrl(settings.console_background_url)
  appliedConsoleBackgroundUrl.value = nextConsoleBg
  writeCachedConsoleBackgroundUrl(nextConsoleBg)
}

function clearToast() {
  toastMessage.value = ''
  if (toastTimer !== null) {
    window.clearTimeout(toastTimer)
    toastTimer = null
  }
}

function showToast(message: string, type: ToastType = 'success') {
  clearToast()
  toastType.value = type
  toastMessage.value = message
  toastTimer = window.setTimeout(() => {
    toastMessage.value = ''
    toastTimer = null
  }, 3200)
}

function stopNodeStatusSyncTimer() {
  if (nodeStatusSyncTimer !== null) {
    window.clearInterval(nodeStatusSyncTimer)
    nodeStatusSyncTimer = null
  }
}

function stopAuditLogAutoRefreshTimer() {
  if (auditLogAutoRefreshTimer !== null) {
    window.clearInterval(auditLogAutoRefreshTimer)
    auditLogAutoRefreshTimer = null
  }
  logsRequestController?.abort()
  logsRequestController = null
  auditLogsRequestController?.abort()
  auditLogsRequestController = null
}

function stopUserTrafficStatsTimer(resetSnapshot = true) {
  if (stopUserTrafficStream) {
    stopUserTrafficStream()
    stopUserTrafficStream = null
  }
  if (userTrafficStatsTimer !== null) {
    window.clearInterval(userTrafficStatsTimer)
    userTrafficStatsTimer = null
  }
  userTrafficStatsController?.abort()
  userTrafficStatsController = null
  if (!resetSnapshot) return
  previousUserTrafficSnapshot = null
  userTrafficRates.value = {}
}

function applyUserTrafficStreamEvent(event: UserTrafficStreamEvent) {
  if (!hasPermission('user.view')) return
  let merged: UserTrafficStats[]
  if (event.type === 'traffic' && event.node_id && event.node_id > 0) {
    const others = userTrafficStats.value.filter((item) => item.node_id !== event.node_id)
    merged = [...others, ...event.items]
  } else {
    merged = event.items
  }
  userTrafficStats.value = merged
  updateUserTrafficRates(merged)
}

function startUserTrafficStatsAutoRefresh() {
  stopUserTrafficStatsTimer(false)
  if (!session.value || currentSection.value !== 'users' || !hasPermission('user.view') || document.hidden) {
    return
  }

  const nodeIds = [...new Set(users.value.map((user) => user.node_id))].filter((id) => id > 0)
  stopUserTrafficStream = subscribeUserTrafficStream(nodeIds, {
    onUpdate: (event) => {
      if (currentSection.value !== 'users' || document.hidden) return
      applyUserTrafficStreamEvent(event)
    },
  })
}

async function loadUserTrafficStats(force = true) {
  if (!hasPermission('user.view') || !users.value.length) {
    userTrafficStats.value = []
    previousUserTrafficSnapshot = null
    userTrafficRates.value = {}
    return
  }
  if (!force && userTrafficStatsInFlight) {
    return
  }
  userTrafficStatsController?.abort()
  const controller = new AbortController()
  userTrafficStatsController = controller
  userTrafficStatsInFlight = true
  try {
    const statsGroups = await Promise.all(
      [...new Set(users.value.map((user) => user.node_id))]
        .filter((nodeId) => nodeId > 0)
        .map((nodeId) => fetchUserTrafficStats(
          nodeId,
          users.value.filter((user) => user.node_id === nodeId).map((user) => user.username),
          controller.signal,
        )),
    )
    if (userTrafficStatsController !== controller) return
    const stats = statsGroups.flat()
    userTrafficStats.value = stats
    updateUserTrafficRates(stats)
  } catch (error) {
    if (isAbortError(error)) return
    // Keep the last visible rate on transient cache/API failures.
  } finally {
    if (userTrafficStatsController === controller) {
      userTrafficStatsController = null
      userTrafficStatsInFlight = false
    }
  }
}

function updateUserTrafficRates(stats: UserTrafficStats[]) {
  const capturedAt = Date.now()
  const nextSnapshot: UserTrafficSnapshot = {
    capturedAt,
    stats: {},
  }
  const nextRates: Record<string, UserTrafficRate> = {}
  const elapsedSeconds = previousUserTrafficSnapshot ? (capturedAt - previousUserTrafficSnapshot.capturedAt) / 1000 : 0

  for (const stat of stats) {
    const rx = Number(stat.rx || 0)
    const tx = Number(stat.tx || 0)
    const key = userTrafficKey(stat.node_id, stat.username)
    nextSnapshot.stats[key] = { rx, tx }

    if (typeof stat.rx_bps === 'number' && Number.isFinite(stat.rx_bps) && typeof stat.tx_bps === 'number' && Number.isFinite(stat.tx_bps)) {
      nextRates[key] = {
        rxMbps: bytesPerSecondToMbps(stat.rx_bps),
        txMbps: bytesPerSecondToMbps(stat.tx_bps),
      }
      continue
    }

    const previous = previousUserTrafficSnapshot?.stats[key]
    if (!previous || elapsedSeconds <= 0 || rx < previous.rx || tx < previous.tx) {
      nextRates[key] = { rxMbps: null, txMbps: null }
      continue
    }

    if (rx === previous.rx && tx === previous.tx && elapsedSeconds < 15) {
      const existingRate = userTrafficRates.value[key]
      if (existingRate) {
        nextSnapshot.stats[key] = previous
        nextRates[key] = existingRate
        continue
      }
    }

    nextRates[key] = {
      rxMbps: bytesPerSecondToMbps((rx - previous.rx) / elapsedSeconds),
      txMbps: bytesPerSecondToMbps((tx - previous.tx) / elapsedSeconds),
    }
  }

  previousUserTrafficSnapshot = nextSnapshot
  userTrafficRates.value = nextRates
}

async function loadTrafficHistory(page = trafficPage.value) {
  try {
    const result = await fetchTrafficHistory(24, page, trafficPageSize.value)
    trafficHistory.value = result.series
    trafficNodeSummaries.value = result.items
    trafficPagination.value = result.pagination
    trafficPage.value = result.pagination.page
    trafficHistoryLoaded.value = true
    await nextTick()
    renderTrafficChart()
  } catch {
    trafficHistory.value = []
    trafficNodeSummaries.value = []
    trafficHistoryLoaded.value = true
    trafficChart?.clear()
  }
}

async function handleRefreshTrafficHistory() {
  if (busyAction.value !== '') {
    return
  }

  trafficHistoryLoaded.value = false
  if (!hasPermission('traffic.sync')) {
    await loadTrafficHistory()
    await refreshTrafficNodeRuntimeStatuses()
    return
  }

  await syncTrafficUsageForTrafficView(true)
}

async function syncTrafficUsageForTrafficView(showSuccessMessage = false) {
  const runSync = async () => {
    if (!trafficHistoryLoaded.value) {
      await loadTrafficHistory(trafficPage.value)
    }

    let lastResult: RemoteCommandResult | null = null
    const nodeIds = [...new Set(trafficNodeSummaries.value.map((item) => item.id))]
    if (!nodeIds.length) {
      lastResult = await syncTrafficUsage()
    } else {
      for (const nodeId of nodeIds) {
        lastResult = await syncTrafficUsage(nodeId)
      }
    }
    if (lastResult) {
      operationOutput.value = lastResult
    }
    await loadState()
    await loadTrafficHistory(trafficPage.value)
    await refreshTrafficNodeRuntimeStatuses()
    return lastResult
  }

  if (showSuccessMessage) {
    await withBusyAction('traffic-refresh', runSync, '已刷新当前页节点流量', false)
    return
  }

  if (!session.value || !hasPermission('traffic.sync') || busyAction.value !== '') {
    return
  }

  busyAction.value = 'traffic-sync-enter'
  try {
    await runSync()
  } catch (error) {
    showToast(getErrorMessage(error), 'error')
  } finally {
    if (busyAction.value === 'traffic-sync-enter') {
      busyAction.value = ''
    }
  }
}

async function renderTrafficChart() {
  const container = trafficChartContainer.value
  if (!container) return

  const { timestamps, totalRxData, totalTxData } = aggregatedTrafficSeries.value
  if (!timestamps.length) {
    trafficChart?.clear()
    return
  }

  const initChart = await loadEChartsInit()
  if (trafficChartContainer.value !== container) return

  if (!trafficChart || trafficChart.getDom() !== container) {
    trafficChart?.dispose()
    trafficChart = initChart(container)
  }

  const xAxisData = timestamps.map((value) => {
    const date = new Date(value)
    return `${date.getHours().toString().padStart(2, '0')}:${date.getMinutes().toString().padStart(2, '0')}`
  })

  trafficChart.setOption({
    backgroundColor: 'transparent',
    animation: false,
    tooltip: {
      trigger: 'axis',
      backgroundColor: 'rgba(8, 17, 32, 0.92)',
      borderColor: 'rgba(148, 163, 184, 0.18)',
      borderWidth: 1,
      padding: [10, 12],
      textStyle: {
        color: '#e2e8f0',
        fontSize: 12,
      },
      formatter: (params: unknown) => {
        const items = Array.isArray(params) ? params as Array<{ axisValueLabel?: string, marker?: string, seriesName?: string, data?: number }> : []
        const title = items[0]?.axisValueLabel ?? ''
        return [
          `<div style="margin-bottom:6px;color:#f8fafc;font-weight:600;">${title}</div>`,
          ...items.map((item) => `${item.marker ?? ''}${item.seriesName ?? ''} ${formatChartBytes(Number(item.data ?? 0))}`),
        ].join('<br/>')
      },
    },
    legend: {
      data: ['总下行', '总上行'],
      top: 0,
      right: 0,
      textStyle: {
        color: 'rgba(226, 232, 240, 0.82)',
      },
      itemWidth: 18,
      itemHeight: 3,
    },
    grid: {
      left: 12,
      right: 18,
      top: 42,
      bottom: 12,
      containLabel: true,
    },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: xAxisData,
      axisLabel: {
        color: 'rgba(148, 163, 184, 0.82)',
      },
      axisLine: {
        lineStyle: {
          color: 'rgba(148, 163, 184, 0.16)',
        },
      },
      axisTick: {
        show: false,
      },
    },
    yAxis: {
      type: 'value',
      axisLabel: {
        color: 'rgba(148, 163, 184, 0.82)',
        formatter: (value: number) => formatChartBytes(value),
      },
      splitLine: {
        lineStyle: {
          color: 'rgba(148, 163, 184, 0.12)',
        },
      },
      axisLine: {
        show: false,
      },
    },
    series: [
      {
        name: '总下行',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: totalRxData,
        lineStyle: {
          width: 2.4,
          color: '#3b82f6',
        },
        areaStyle: {
          color: 'rgba(59, 130, 246, 0.14)',
        },
      },
      {
        name: '总上行',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: totalTxData,
        lineStyle: {
          width: 2,
          color: '#f59e0b',
        },
        areaStyle: {
          color: 'rgba(245, 158, 11, 0.10)',
        },
      },
    ],
  })
}

function resizeTrafficChart() {
  if (trafficChart && trafficChart.getDom().isConnected) {
    trafficChart.resize()
  }
}

function formatChartBytes(val: number): string {
  if (val < 1024) return Math.round(val) + ' B'
  if (val < 1024 * 1024) return Math.round(val / 1024) + ' KB'
  if (val < 1024 * 1024 * 1024) return (val / 1024 / 1024).toFixed(1) + ' MB'
  return (val / 1024 / 1024 / 1024).toFixed(1) + ' GB'
}

function bytesPerSecondToMbps(bytesPerSecond: number): number {
  return (bytesPerSecond * 8) / 1000 / 1000
}

function formatMbps(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '0 Mbps'
  if (value < 100) return `${value.toFixed(2)} Mbps`
  return `${value.toFixed(1)} Mbps`
}

function formatTrafficGB(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '0'
  const normalized = Number(value)
  if (Number.isInteger(normalized)) return String(normalized)
  return normalized.toFixed(2).replace(/\.?0+$/, '')
}

function formatAuditAction(action: string): string {
  return auditActionLabelMap[action] ?? action
}

function userTrafficKey(nodeId: number | null | undefined, username: string): string {
  return `${nodeId ?? 0}:${username}`
}

function resolveUserUsedGb(user: HysteriaUser): number {
  const stat = userTrafficStatsMap.value[userTrafficKey(user.node_id, user.username)]
  if (stat && Number.isFinite(Number(stat.live_used_gb))) {
    return Number(stat.live_used_gb)
  }
  return Number(user.used_gb || 0)
}

function resolveLogicalUserUsedGb(group: HysteriaLogicalUser): number {
  return group.details.reduce((total, user) => total + resolveUserUsedGb(user), 0)
}

function resolveLogicalUserQuotaPercent(user: HysteriaLogicalUser): number {
  if (user.quota_gb <= 0) return 0
  return Math.min(100, (resolveLogicalUserUsedGb(user) / user.quota_gb) * 100)
}

function resolveUserQuotaPercent(user: HysteriaUser): number {
  if (user.quota_gb <= 0) return 0
  return Math.min(100, (resolveUserUsedGb(user) / user.quota_gb) * 100)
}

function resolveLogicalUserExpiresAt(group: HysteriaLogicalUser): string {
  const timestamps = group.details
    .map((user) => user.expires_at)
    .filter((value): value is string => Boolean(value))
    .map((value) => new Date(value.replace(' ', 'T')).getTime())
    .filter((value) => Number.isFinite(value))
  if (!timestamps.length) return '长期有效'
  const earliest = new Date(Math.min(...timestamps))
  const year = earliest.getFullYear()
  const month = String(earliest.getMonth() + 1).padStart(2, '0')
  const day = String(earliest.getDate()).padStart(2, '0')
  const hours = String(earliest.getHours()).padStart(2, '0')
  const minutes = String(earliest.getMinutes()).padStart(2, '0')
  const seconds = String(earliest.getSeconds()).padStart(2, '0')
  return `${year}-${month}-${day} ${hours}:${minutes}:${seconds}`
}

function resolveLogicalUserSpeedLimit(group: HysteriaLogicalUser): string {
  const values = [...new Set(group.details.map((user) => Number(user.speed_limit_mbps || 0)))]
  const positiveValues = values.filter((value) => value > 0)
  if (!positiveValues.length) return '不限速'
  if (positiveValues.length === 1) return `${positiveValues[0]} Mbps`
  return `${Math.max(...positiveValues)} Mbps`
}

function resolveUserNodeName(user: HysteriaUser): string {
  if (user.node_name) return user.node_name
  return nodeList.value.find((node) => node.id === user.node_id)?.name ?? `节点 #${user.node_id}`
}

function isLogicalUserExpanded(group: HysteriaLogicalUser): boolean {
  return Boolean(expandedLogicalUsers.value[group.username])
}

function toggleLogicalUserDetails(group: HysteriaLogicalUser): void {
  expandedLogicalUsers.value = {
    ...expandedLogicalUsers.value,
    [group.username]: !isLogicalUserExpanded(group),
  }
}

function aggregateLogicalUserRate(group: HysteriaLogicalUser): UserTrafficRate {
  let rxMbps = 0
  let txMbps = 0
  let hasObservedRate = false

  for (const user of group.details) {
    const key = userTrafficKey(user.node_id, user.username)
    if (!userTrafficStatsMap.value[key]) continue
    hasObservedRate = true
    const rate = userTrafficRateMap.value[key]
    rxMbps += rate?.rxMbps ?? 0
    txMbps += rate?.txMbps ?? 0
  }

  return hasObservedRate ? { rxMbps, txMbps } : { rxMbps: null, txMbps: null }
}

function hasVisibleUserTraffic(user: HysteriaUser): boolean {
  if (resolveUserUsedGb(user) > 0) {
    return true
  }
  const stats = userTrafficStatsMap.value[userTrafficKey(user.node_id, user.username)]
  if (stats && (Number(stats.rx || 0) > 0 || Number(stats.tx || 0) > 0)) {
    return true
  }
  const rates = userTrafficRateMap.value[userTrafficKey(user.node_id, user.username)]
  return Boolean((rates?.rxMbps ?? 0) > 0 || (rates?.txMbps ?? 0) > 0)
}

function visibleLogicalUserDetails(group: HysteriaLogicalUser): HysteriaUser[] {
  return group.details.filter((user) => hasVisibleUserTraffic(user))
}

function startAuditLogAutoRefresh() {
  stopAuditLogAutoRefreshTimer()
  if (currentSection.value !== 'logsAudit' || !realtimeLogRefreshEnabled.value) return

  auditLogAutoRefreshTimer = window.setInterval(() => {
    if (document.hidden) return
    if (activeLogTab.value === 'logs' && hasPermission('logs.view') && !logsInFlight) {
      void loadLogs(false)
    }
    if (activeLogTab.value === 'audit' && hasPermission('audit.view') && !auditLogsInFlight) {
      void loadAuditLogs(auditLogPage.value, false)
    }
  }, 1000)
}

function scrollRealtimeLogPanels() {
  if (!realtimeLogRefreshEnabled.value || currentSection.value !== 'logsAudit') {
    return
  }

  void nextTick(() => {
    if (logsOutputRef.value) {
      logsOutputRef.value.scrollTop = logsOutputRef.value.scrollHeight
    }
    if (auditLogListRef.value) {
      auditLogListRef.value.scrollTop = 0
    }
  })
}

function handleAuditLogRefreshModeChange() {
  if (auditLogRefreshMode.value === 'auto') {
    startAuditLogAutoRefresh()
    scrollRealtimeLogPanels()
  } else {
    stopAuditLogAutoRefreshTimer()
  }
}

async function syncNodeStatusesInBackground() {
  if (!session.value || currentSection.value !== 'nodes' || busyAction.value !== '' || refreshingNodeStatuses.value) {
    return
  }

  await refreshNodeRuntimeStatuses()
}

function startNodeStatusSyncTimer() {
  stopNodeStatusSyncTimer()
  if (!session.value || currentSection.value !== 'nodes' || !hasPermission('service.view')) {
    return
  }

  nodeStatusSyncTimer = window.setInterval(() => {
    void syncNodeStatusesInBackground()
  }, NODE_STATUS_SYNC_INTERVAL_MS)
}

async function loadState() {
  const data = await fetchPanelState()
  panel.value = data
  if (isMockPanelEnabled()) {
    nodeRuntimeStatuses.value = getMockNodeRuntimeStatuses()
  }

  await loadNodes(nodePage.value, false)

  if (selectedLogNodeId.value === null) {
    selectedLogNodeId.value = nodes.value[0]?.id ?? null
  } else if (!nodes.value.some((node) => node.id === selectedLogNodeId.value)) {
    selectedLogNodeId.value = nodes.value[0]?.id ?? null
  }
  if (data.node) {
    nodeForm.value = mapNodeToForm(data.node)
  }
  if (!operationOutput.value) {
    operationOutput.value = data.service
  }

  const nodeId = data.node?.id ?? nodes.value[0]?.id ?? null
  if (nodeId && hasPermission('service.view')) {
    try {
      const [online, streams] = await Promise.all([
        fetchOnlineClientPage(nodeId, 1, 1),
        fetchStreamPage(nodeId, 1, 1),
      ])
      onlineClientTotal.value = online.pagination.total
      streamTotal.value = streams.pagination.total
    } catch {
      onlineClientTotal.value = 0
      streamTotal.value = 0
    }
  } else {
    onlineClientTotal.value = 0
    streamTotal.value = 0
  }

  ensureSectionAccess()
}

async function refreshNodeRuntimeStatuses(targetNodeIds?: number[]) {
  const nodeIds = targetNodeIds ?? nodes.value.map((node) => node.id)
  if (refreshingNodeStatuses.value || !nodeIds.length || !hasPermission('service.view')) {
    return
  }

  refreshingNodeStatuses.value = true
  const statusMap: Record<number, ServiceStatus | 'unknown'> = targetNodeIds ? { ...nodeRuntimeStatuses.value } : {}

  try {
    for (const nodeId of nodeIds) {
      try {
        const result = await performServiceAction('status', nodeId)
        statusMap[nodeId] = result.exitCode === 0 ? 'running' : 'stopped'
      } catch {
        statusMap[nodeId] = 'stopped'
      }
    }
  } finally {
    refreshingNodeStatuses.value = false
  }

  nodeRuntimeStatuses.value = statusMap
}

async function refreshTrafficNodeRuntimeStatuses() {
  const nodeIds = [...new Set(trafficNodeSummaries.value.map((item) => item.id))]
  await refreshNodeRuntimeStatuses(nodeIds)
}

async function loadLogs(force = true) {
  if (!selectedLogNodeId.value) {
    logsText.value = '请先配置节点后再查看远端日志。'
    logsLoaded.value = true
    return
  }
  if (!force && logsInFlight) {
    return
  }

  logsRequestController?.abort()
  const controller = new AbortController()
  logsRequestController = controller
  logsInFlight = true
  const source = selectedLogSource.value
  try {
    const result = await fetchLogs(selectedLogNodeId.value, source, controller.signal)
    if (logsRequestController !== controller || source !== selectedLogSource.value) {
      return
    }
    logsText.value = result.output || '暂无日志输出'
    logsLoaded.value = true
    scrollRealtimeLogPanels()
  } catch (error) {
    if (isAbortError(error)) return
    throw error
  } finally {
    if (logsRequestController === controller) {
      logsRequestController = null
      logsInFlight = false
    }
  }
}

async function loadNodes(page = nodePage.value, syncSelectedNode = true) {
  listLoadErrors.value.nodes = false
  const result = await fetchNodes(page, nodePageSize.value).catch(error => {
    listLoadErrors.value.nodes = true
    throw error
  })
  nodes.value = result.items
  nodePagination.value = result.pagination
  nodePage.value = result.pagination.page
  nodesLoaded.value = true

  if (!syncSelectedNode) {
    return
  }

  if (selectedLogNodeId.value === null) {
    selectedLogNodeId.value = nodes.value[0]?.id ?? null
  } else if (!nodes.value.some((node) => node.id === selectedLogNodeId.value) && nodes.value.length) {
    selectedLogNodeId.value = nodes.value[0]?.id ?? null
  }
}

async function loadUsers(page = userPage.value) {
  listLoadErrors.value.users = false
  const result = await fetchLogicalUsers(page, userPageSize.value, userFilterKeyword.value, userViewFilter.value).catch(error => {
    listLoadErrors.value.users = true
    throw error
  })
  logicalUsers.value = result.items
  users.value = result.items.flatMap((item) => item.details)
  userPagination.value = result.pagination
  userPage.value = result.pagination.page
  usersLoaded.value = true
  await loadUserTrafficStats()
  if (currentSection.value === 'users') {
    startUserTrafficStatsAutoRefresh()
  }
}

async function loadAuditLogs(page = auditLogPage.value, force = true) {
  if (!force && auditLogsInFlight) {
    return
  }
  auditLogsRequestController?.abort()
  const controller = new AbortController()
  auditLogsRequestController = controller
  auditLogsInFlight = true
  listLoadErrors.value.audit = false
  try {
    const result = await fetchAuditLogs(null, page, auditLogPageSize.value, controller.signal)
    if (auditLogsRequestController !== controller) return
    auditLogs.value = result.items
    auditLogPagination.value = result.pagination
    auditLogPage.value = result.pagination.page
    auditLogsLoaded.value = true
    scrollRealtimeLogPanels()
  } catch (error) {
    if (isAbortError(error)) return
    listLoadErrors.value.audit = true
    throw error
  } finally {
    if (auditLogsRequestController === controller) {
      auditLogsRequestController = null
      auditLogsInFlight = false
    }
  }
}

async function loadAdmins(page = adminPage.value) {
  listLoadErrors.value.admins = false
  const result = await fetchAdmins(page, adminPageSize.value).catch(error => {
    listLoadErrors.value.admins = true
    throw error
  })
  admins.value = result.items
  adminPagination.value = result.pagination
  adminPage.value = result.pagination.page
  adminsLoaded.value = true
}

async function loadSystemHealth() {
  systemHealth.value = await fetchSystemHealth()
}

async function loadNotificationSettings() {
  notificationSettingsForm.value = await fetchNotificationSettings()
  notificationSettingsLoaded.value = true
}

async function withBusyAction<T>(key: string, task: () => Promise<T>, successMessage: string, reload = true): Promise<T> {
  busyAction.value = key

  try {
    const result = await task()
    if (reload) {
      await loadState()
    }
    showToast(successMessage, 'success')
    return result
  } catch (error) {
    showToast(getErrorMessage(error), 'error')
    throw error
  } finally {
    busyAction.value = ''
  }
}

async function bootstrap() {
  loginBackgroundConfig.value = DEFAULT_LOGIN_BACKGROUND_CONFIG
  backgroundForm.value = { ...DEFAULT_LOGIN_BACKGROUND_CONFIG }
  authNotice.value = ''

  const [setupRes, settingsRes, sessionRes] = await Promise.allSettled([
    fetchSetupStatus(),
    fetchAppSettings(),
    fetchCurrentSession(),
  ])

  if (setupRes.status === 'fulfilled') {
    setupStatus.value = setupRes.value
    if (setupRes.value?.requiresSetup) {
      session.value = null
      return
    }
  } else if (!session.value) {
    loginError.value = getErrorMessage(setupRes.reason)
  }

  if (settingsRes.status === 'fulfilled') {
    applyPublicAppSettings(settingsRes.value)
  } else {
    loginBackgroundConfig.value = DEFAULT_LOGIN_BACKGROUND_CONFIG
    backgroundForm.value = { ...DEFAULT_LOGIN_BACKGROUND_CONFIG }
    applySiteTitle('PrismMX')
  }

  if (sessionRes.status === 'fulfilled') {
    session.value = sessionRes.value
  }

  if (session.value) {
    ensureSectionAccess()
    syncSectionLocation(currentSection.value)
    try {
      await loadState()
      if (hasPermission('panel.view')) {
        void loadSystemHealth()
      }
      if (hasPermission('appearance.manage')) {
        systemSettingsForm.value = await fetchSystemSettings()
        syncMockPanelConfigFromSettings()
        applyPublicAppSettings(systemSettingsForm.value)
      }
      await setSection(currentSection.value)
    } catch (error) {
      showToast(getErrorMessage(error), 'error')
    }
  }

  // 异步检查版本更新，不阻塞任何流程
  void checkForUpdates()
}

async function checkForUpdates(notify = false): Promise<void> {
  if (!session.value || versionChecking.value || versionUpgrading.value) return
  try {
    versionChecking.value = true
    const result = await checkVersion()
    if (!session.value) return
    appVersion.value = result.current
    latestVersion.value = result.hasUpdate ? result.latest : null
    if (notify && !result.hasUpdate) {
      showToast(result.current === 'unknown' ? '暂时无法确认当前版本，请稍后重试' : result.latest ? '当前已是最新版本' : '暂时无法获取最新版本，请稍后重试', 'info')
    }
  } catch {
    latestVersion.value = null
    if (notify) showToast('检查更新失败，请稍后重试', 'error')
  } finally {
    versionChecking.value = false
  }
}

async function handleVersionClick(): Promise<void> {
  if (versionChecking.value || versionUpgrading.value) return
  if (!latestVersion.value) {
    await checkForUpdates(true)
  }
  if (!latestVersion.value) return
  if (hasPermission('system.upgrade')) {
    versionUpgradeError.value = ''
    versionUpgradeComplete.value = false
    upgradeTargetVersion.value = latestVersion.value
  } else {
    showToast(`发现新版本 v${latestVersion.value}，请联系管理员升级`, 'info')
  }
}

function closeVersionDialog(): void {
  if (!versionUpgrading.value) upgradeTargetVersion.value = null
}

async function performUpgrade(): Promise<void> {
  if (versionUpgrading.value || !upgradeTargetVersion.value || !hasPermission('system.upgrade')) return
  try {
    versionUpgrading.value = true
    versionUpgradeError.value = ''
    const result = await upgradeVersion()
    upgradeTargetVersion.value = result.to
    versionUpgradeComplete.value = true
    latestVersion.value = null
    versionReloadTimer = setTimeout(() => {
      window.location.reload()
    }, 2000)
  } catch {
    versionUpgradeError.value = '升级未完成，请稍后重试'
    versionUpgrading.value = false
  }
}

function handleAppVisibilityChange() {
  if (!session.value) return
  if (document.hidden) {
    if (currentSection.value === 'users') {
      stopUserTrafficStatsTimer(false)
    }
    return
  }
  if (currentSection.value === 'logsAudit' && realtimeLogRefreshEnabled.value) {
    if (activeLogTab.value === 'logs' && hasPermission('logs.view') && !logsInFlight) {
      void loadLogs(false)
    }
    if (activeLogTab.value === 'audit' && hasPermission('audit.view') && !auditLogsInFlight) {
      void loadAuditLogs(auditLogPage.value, false)
    }
  } else if (currentSection.value === 'users' && hasPermission('user.view')) {
    startUserTrafficStatsAutoRefresh()
  }
}

function handleHashChange() {
  if (!session.value) return
  const target = parseSectionId(window.location.hash.replace(/^#\/?/, ''))
  if (target && target !== currentSection.value) {
    void setSection(target)
  }
}

watch(currentSection, (id) => {
  if (session.value) {
    syncSectionLocation(id)
  }
})

onMounted(() => {
  window.addEventListener('resize', resizeTrafficChart)
  window.addEventListener('hashchange', handleHashChange)
  document.addEventListener('visibilitychange', handleAppVisibilityChange)
  void bootstrap()
})
onBeforeUnmount(() => {
  if (versionReloadTimer) clearTimeout(versionReloadTimer)
  clearToast()
  stopNodeStatusSyncTimer()
  stopAuditLogAutoRefreshTimer()
  stopUserTrafficStatsTimer()
  window.removeEventListener('resize', resizeTrafficChart)
  window.removeEventListener('hashchange', handleHashChange)
  document.removeEventListener('visibilitychange', handleAppVisibilityChange)
  trafficChart?.dispose()
  trafficChart = null
})

async function setSection(id: SectionId) {
  if (!canAccessSection(id)) {
    showToast('当前账号无权访问该页面', 'error')
    ensureSectionAccess()
    return
  }

  currentSection.value = id
  stopAuditLogAutoRefreshTimer()
  stopNodeStatusSyncTimer()

  if (id === 'logsAudit' && session.value) {
    if (!hasPermission(activeLogTab.value === 'logs' ? 'logs.view' : 'audit.view')) {
      activeLogTab.value = hasPermission('logs.view') ? 'logs' : 'audit'
    }
    if (activeLogTab.value === 'logs' && !nodesLoaded.value) {
      await loadNodes()
    }
    if (activeLogTab.value === 'logs' && hasPermission('logs.view') && !logsLoaded.value) {
      try {
        await loadLogs()
      } catch {
        logsText.value = '日志加载失败'
      }
    }

    if (activeLogTab.value === 'audit' && hasPermission('audit.view') && !auditLogsLoaded.value) {
      try {
        await loadAuditLogs()
      } catch {
        auditLogs.value = []
      }
    }

    if (auditLogRefreshMode.value === 'auto') {
      startAuditLogAutoRefresh()
    }
  }

  if (id === 'permissions' && session.value && !adminsLoaded.value) {
    try {
      await loadAdmins()
    } catch {
      admins.value = []
    }
  }

  if (id === 'notifications' && !notificationSettingsLoaded.value && session.value) {
    try {
      await loadNotificationSettings()
    } catch {
      notificationSettingsLoaded.value = false
    }
  }

  if (id === 'overview' && session.value && hasPermission('panel.view')) {
    await refreshNodeRuntimeStatuses()
    if (!trafficHistoryLoaded.value) {
      await loadTrafficHistory()
    } else {
      await nextTick()
      renderTrafficChart()
    }
  }

  if (id === 'traffic' && session.value && hasPermission('panel.view')) {
    if (!trafficHistoryLoaded.value) {
      await loadTrafficHistory()
    }
    await refreshTrafficNodeRuntimeStatuses()
    if (hasPermission('traffic.sync')) {
      await syncTrafficUsageForTrafficView()
    }
  }

  if (id === 'users' && session.value) {
    if (hasPermission('user.view')) {
      if (!usersLoaded.value) {
        await loadUsers()
      } else {
        await loadUserTrafficStats()
      }
    }
    startUserTrafficStatsAutoRefresh()
  } else {
    stopUserTrafficStatsTimer(false)
  }

  if (id === 'nodes' && session.value) {
    if (!nodesLoaded.value) {
      await loadNodes()
    }
    await refreshNodeRuntimeStatuses()
    startNodeStatusSyncTimer()
  }
}

async function handleLogin() {
  if (insecureRemoteLogin.value) {
    loginForm.value.password = ''
    loginError.value = '当前站点未启用 HTTPS，已禁止登录。请先为面板配置 SSL 证书。'
    return
  }

  loginLoading.value = true
  loginError.value = ''

  try {
    const username = assertAdminUsername(loginForm.value.username)
    loginForm.value.username = username
    session.value = await login(username, loginForm.value.password)
    loginForm.value.password = ''
    operationOutput.value = null
    logsLoaded.value = false
    auditLogsLoaded.value = false
    await loadState()
    if (hasPermission('panel.view')) {
      void loadSystemHealth()
    }
    if (hasPermission('appearance.manage')) {
      systemSettingsForm.value = await fetchSystemSettings()
      syncMockPanelConfigFromSettings()
      applyPublicAppSettings(systemSettingsForm.value)
    }
    await setSection(currentSection.value)
    void checkForUpdates()
  } catch (error) {
    loginError.value = getErrorMessage(error)
  } finally {
    loginLoading.value = false
  }
}

async function handleInitializeSetup() {
  setupSubmitting.value = true
  setupError.value = ''
  loginError.value = ''
  authNotice.value = ''

  try {
    const setupUsername = assertAdminUsername(setupForm.value.admin_username ?? '')
    setupForm.value.admin_username = setupUsername
    setupStatus.value = await initializeSetup({
      ...setupForm.value,
      admin_username: setupUsername,
    })
    loginForm.value.username = setupUsername
    loginForm.value.password = ''
    authNotice.value = `初始化完成，请使用你刚设置的管理员账号 ${setupUsername} 登录`
  } catch (error) {
    setupError.value = getErrorMessage(error)
  } finally {
    setupSubmitting.value = false
  }
}

async function handleLogout() {
  stopNodeStatusSyncTimer()
  stopUserTrafficStatsTimer()
  await logout()
  session.value = null
  latestVersion.value = null
  upgradeTargetVersion.value = null
  panel.value = createEmptyPanelState()
  nodeForm.value = createEmptyNodeForm()
  userForm.value = createEmptyUserForm()
  editingNodeId.value = null
  editingUserId.value = null
  operationOutput.value = null
  logsText.value = ''
  logsLoaded.value = false
  nodes.value = []
  nodesLoaded.value = false
  nodePagination.value = createPaginationMeta(nodePageSize.value)
  users.value = []
  logicalUsers.value = []
  expandedLogicalUsers.value = {}
  usersLoaded.value = false
  userPagination.value = createPaginationMeta(userPageSize.value)
  auditLogs.value = []
  auditLogsLoaded.value = false
  auditLogPagination.value = createPaginationMeta(auditLogPageSize.value)
  onlineClientTotal.value = 0
  streamTotal.value = 0
  trafficHistory.value = []
  trafficNodeSummaries.value = []
  trafficPagination.value = createPaginationMeta(trafficPageSize.value)
  admins.value = []
  adminsLoaded.value = false
  adminPagination.value = createPaginationMeta(adminPageSize.value)
  nodeRuntimeStatuses.value = {}
  selectedLogNodeId.value = null
  clearToast()
  try {
    window.sessionStorage.removeItem(SECTION_STORAGE_KEY)
  } catch {
    // ignore storage errors
  }
  if (window.location.hash) {
    window.history.replaceState(null, '', window.location.pathname + window.location.search)
  }
  currentSection.value = 'overview'
  showNodeModal.value = false
  showUserModal.value = false
  showAdminModal.value = false
  showUserDeleteModal.value = false
  showNodeDeleteModal.value = false
  showAdminDeleteModal.value = false
  showSubscriptionModal.value = false
  subscriptionInfo.value = null
  stopAuditLogAutoRefreshTimer()
}

function handleResetNodeForm() {
  const editingNode = editingNodeId.value ? nodes.value.find((item) => item.id === editingNodeId.value) : null
  nodeForm.value = editingNode ? mapNodeToForm(editingNode) : createEmptyNodeForm()
  syncNodeKeyState(nodeForm.value)
}

function openNodeModal() {
  showNodeAdvancedOptions.value = false
  showNodeModal.value = true
}

function closeNodeModal() {
  if (busyAction.value === 'node-save') return
  clearNodeKeyFileSelection()
  showNodeModal.value = false
}

function handleCreateNode() {
  editingNodeId.value = null
  nodeForm.value = createEmptyNodeForm()
  syncNodeKeyState(nodeForm.value)
  clearToast()
  openNodeModal()
}

function handleEditNode(node: HysteriaNodeConfig) {
  editingNodeId.value = node.id
  nodeForm.value = mapNodeToForm(node)
  syncNodeKeyState(nodeForm.value)
  showToast(`已载入节点 ${node.name}`, 'success')
  openNodeModal()
}

async function handleSaveNode() {
  if (nodeSaveLocked.value || busyAction.value === 'node-save') {
    return
  }

  nodeSaveLocked.value = true
  const isEditing = Boolean(editingNodeId.value)
  const previousProtocolMode = isEditing
    ? (nodes.value.find((item) => item.id === editingNodeId.value)?.protocol_mode ?? 'hysteria2')
    : null
  const protocolChanged = Boolean(isEditing && previousProtocolMode && previousProtocolMode !== nodeForm.value.protocol_mode)
  try {
    const node = await withBusyAction('node-save', async () => {
      if (nodeForm.value.deploy_mode === 'ssh' && nodeForm.value.ssh_auth_type === 'key' && nodePrivateKeyFile.value) {
        nodeKeyUploading.value = true
        try {
          const uploadResult = await uploadNodeSshKey(nodePrivateKeyFile.value)
          applyUploadedNodeKey(uploadResult)
        } finally {
          nodeKeyUploading.value = false
        }
      }

      if (isEditing) {
        const savedNode = await saveNodeConfig(nodeForm.value, editingNodeId.value)
        nodeForm.value = mapNodeToForm(savedNode)
        if (protocolChanged) {
          operationOutput.value = await installHysteria(savedNode.id)
        } else {
          operationOutput.value = await deployHysteriaConfig(savedNode.id)
        }
        return savedNode
      } else {
        const createResult = await createNodeWithInstall(nodeForm.value)
        nodeForm.value = mapNodeToForm(createResult.node)
        operationOutput.value = createResult.install
        return createResult.node
      }
    }, protocolChanged ? '节点协议已切换并完成运行时同步与旧服务清理' : (isEditing ? '节点已保存，配置已加入 Agent 异步同步队列' : '节点已创建并自动执行安装流程'))

    nodeRuntimeStatuses.value[node.id] = 'degraded'
    await refreshNodeRuntimeStatuses()
    editingNodeId.value = null
    showNodeModal.value = false
  } finally {
    nodeSaveLocked.value = false
  }
}

async function handleDeleteNode(node: HysteriaNodeConfig) {
  pendingDeleteNode.value = node
  showNodeDeleteModal.value = true
}

function closeNodeDeleteModal() {
  if (busyAction.value === 'node-delete') {
    return
  }
  showNodeDeleteModal.value = false
  pendingDeleteNode.value = null
}

async function confirmDeleteNode() {
  if (!pendingDeleteNode.value) {
    return
  }

  const node = pendingDeleteNode.value
  await withBusyAction(
    'node-delete',
    async () => {
      if (shouldUninstallBeforeNodeDelete(node)) {
        await uninstallHysteria(node.id)
      }
      await deleteNode(node.id)
    },
    `节点 ${node.name} 已删除`,
  )
  delete nodeRuntimeStatuses.value[node.id]
  if (editingNodeId.value === node.id) {
    editingNodeId.value = null
    showNodeModal.value = false
    nodeForm.value = createEmptyNodeForm()
  }
  closeNodeDeleteModal()
}

function resetUserEditor() {
  editingUserId.value = null
  userForm.value = createEmptyUserForm()
  userForm.value.node_id = resolveDefaultUserNodeId()
}

function openCreateUserModal() {
  resetUserEditor()
  showUserModal.value = true
}

function closeUserModal() {
  if (busyAction.value === 'user-save' || busyAction.value === 'user-create') return
  showUserModal.value = false
}

function handleEditLogicalUser(group: HysteriaLogicalUser) {
  const firstUser = group.details[0]
  if (!firstUser) return
  editingUserId.value = firstUser.id
  userForm.value = mapUserToForm(firstUser)
  currentSection.value = 'users'
  showUserModal.value = true
}

async function handleOpenLogicalUserSubscription(group: HysteriaLogicalUser) {
  const firstUser = group.details[0]
  if (!firstUser) return
  await openSubscriptionModal(firstUser)
}

async function handleSubmitUser() {
  if (userForm.value.node_id <= 0) {
    showToast('请先创建节点', 'error')
    return
  }
  const payload: HysteriaUserPayload = {
    node_id: userForm.value.node_id,
    username: userForm.value.username.trim(),
    auth_password: userForm.value.auth_password.trim(),
    status: userForm.value.status,
    quota_gb: Number(userForm.value.quota_gb),
    used_gb: Number(userForm.value.used_gb),
    speed_limit_mbps: Number(userForm.value.speed_limit_mbps),
    expires_at: normalizeDateTime(userForm.value.expires_at),
  }

  if (editingUserId.value) {
    await withBusyAction('user-save', () => updateUser(editingUserId.value as number, payload), '用户已更新', false)
  } else {
    await withBusyAction('user-create', () => createUser(payload), '用户已创建', false)
  }

  await loadUsers(userPage.value)
  resetUserEditor()
  showUserModal.value = false
}

async function handleDeleteLogicalUser(group: HysteriaLogicalUser) {
  if (!group.details.length) return
  pendingDeleteUser.value = group.details[0]
  showUserDeleteModal.value = true
}

function closeUserDeleteModal() {
  if (busyAction.value === 'user-delete') {
    return
  }
  showUserDeleteModal.value = false
  pendingDeleteUser.value = null
}

async function confirmDeleteUser() {
  if (!pendingDeleteUser.value) {
    return
  }

  const user = pendingDeleteUser.value
  await withBusyAction('user-delete', () => deleteUser(user.id), '用户已删除', false)
  await loadUsers(userPage.value)
  if (editingUserId.value === user.id) {
    resetUserEditor()
  }
  closeUserDeleteModal()
}

async function handleRefreshLogs() {
  if (!selectedLogNodeId.value) {
    logsText.value = '请先选择节点后再查看远端日志。'
    logsLoaded.value = true
    return
  }

  const source = selectedLogSource.value
  const result = await withBusyAction(
    'logs',
    () => fetchLogs(selectedLogNodeId.value, source),
    source === 'agent' ? '已刷新 Agent 日志' : '已刷新服务日志',
    false,
  )
  if (source !== selectedLogSource.value) {
    return
  }
  logsText.value = result.output || '暂无日志输出'
  logsLoaded.value = true
  scrollRealtimeLogPanels()
}

async function handleLogSourceChange(source: NodeLogSource) {
  if (source === selectedLogSource.value || (source === 'agent' && !selectedLogNodeUsesAgent.value)) {
    return
  }
  selectedLogSource.value = source
  logsLoaded.value = false
  try {
    await handleRefreshLogs()
  } catch {
    logsText.value = '日志加载失败'
  }
}

async function handleRefreshAuditLogs() {
  await withBusyAction('audit-logs', loadAuditLogs, '已刷新审计日志', false)
}

async function setLogTab(tab: 'logs' | 'audit') {
  if (activeLogTab.value === tab || !hasPermission(tab === 'logs' ? 'logs.view' : 'audit.view')) return
  activeLogTab.value = tab
  await setSection('logsAudit')
}

async function handleLogNodeChange() {
  logsLoaded.value = false
  stopAuditLogAutoRefreshTimer()
  if (!selectedLogNodeUsesAgent.value) {
    selectedLogSource.value = 'service'
  }

  if (currentSection.value !== 'logsAudit' || !session.value) {
    return
  }

  if (activeLogTab.value === 'logs' && hasPermission('logs.view')) {
    try {
      await loadLogs()
    } catch {
      logsText.value = '日志加载失败'
    }
  }

  if (activeLogTab.value === 'audit' && hasPermission('audit.view')) {
    try {
      await loadAuditLogs()
    } catch {
      auditLogs.value = []
    }
  }

  if (auditLogRefreshMode.value === 'auto') {
    startAuditLogAutoRefresh()
  }
}

function setAuditLogPage(page: number) {
  auditLogPage.value = Math.max(1, Math.min(auditLogTotalPages.value, page))
  void loadAuditLogs(auditLogPage.value)
}

function handleAuditPageSizeChange() {
  auditLogPage.value = 1
  void loadAuditLogs(1)
}

function handleUserFilterInput() {
  if (userFilterTimer !== null) {
    window.clearTimeout(userFilterTimer)
  }
  userFilterTimer = window.setTimeout(() => {
    userFilterKeyword.value = userFilter.value.trim()
    userPage.value = 1
    void loadUsers(1)
  }, 280)
}

function handleUserViewFilterChange() {
  userPage.value = 1
  void loadUsers(1)
}

function setNodePage(page: number) {
  nodePage.value = Math.max(1, Math.min(nodePagination.value.totalPages, page))
  void loadNodes(nodePage.value)
}

function handleNodePageSizeChange() {
  nodePage.value = 1
  void loadNodes(1)
}

function setUserPage(page: number) {
  userPage.value = Math.max(1, Math.min(userPagination.value.totalPages, page))
  void loadUsers(userPage.value)
}

function handleUserPageSizeChange() {
  userPage.value = 1
  void loadUsers(1)
}

function setTrafficPage(page: number) {
  trafficPage.value = Math.max(1, Math.min(trafficPagination.value.totalPages, page))
  void (async () => {
    await loadTrafficHistory(trafficPage.value)
    await refreshTrafficNodeRuntimeStatuses()
  })()
}

function handleTrafficPageSizeChange() {
  trafficPage.value = 1
  void (async () => {
    await loadTrafficHistory(1)
    await refreshTrafficNodeRuntimeStatuses()
  })()
}

function setAdminPage(page: number) {
  adminPage.value = Math.max(1, Math.min(adminPagination.value.totalPages, page))
  void loadAdmins(adminPage.value)
}

function handleAdminPageSizeChange() {
  adminPage.value = 1
  void loadAdmins(1)
}

async function handleStopNode(node: HysteriaNodeConfig) {
  const result = await withBusyAction(
    `node-stop-${node.id}`,
    () => performServiceAction('stop', node.id),
    `节点 ${node.name} 已停止`,
  )
  operationOutput.value = result
  nodeRuntimeStatuses.value[node.id] = result.exitCode === 0 ? 'stopped' : 'degraded'
  currentSection.value = 'nodes'
}

async function handleStartNode(node: HysteriaNodeConfig) {
  const result = await withBusyAction(
    `node-start-${node.id}`,
    () => performServiceAction('start', node.id),
    `节点 ${node.name} 已启动`,
  )
  operationOutput.value = result
  nodeRuntimeStatuses.value[node.id] = result.exitCode === 0 ? 'running' : 'degraded'
  currentSection.value = 'nodes'
}

async function handleRestartNode(node: HysteriaNodeConfig) {
  const result = await withBusyAction(
    `node-restart-${node.id}`,
    () => performServiceAction('restart', node.id),
    `节点 ${node.name} 已重启`,
  )
  operationOutput.value = result
  nodeRuntimeStatuses.value[node.id] = result.exitCode === 0 ? 'running' : 'degraded'
  currentSection.value = 'nodes'
}

function resetAdminEditor() {
  editingAdminId.value = null
  adminForm.value = createEmptyAdminForm()
}

function openCreateAdminModal() {
  resetAdminEditor()
  showAdminModal.value = true
}

function closeAdminModal() {
  if (busyAction.value === 'admin-save' || busyAction.value === 'admin-create') return
  showAdminModal.value = false
}

function handleEditAdmin(item: AdminUser) {
  editingAdminId.value = item.id
  adminForm.value = {
    username: item.username,
    display_name: item.display_name,
    role: item.role,
    status: item.status,
    password: '',
  }
  showAdminModal.value = true
}

async function handleSubmitAdmin() {
  const username = assertAdminUsername(adminForm.value.username)
  adminForm.value.username = username
  const payload: AdminUserPayload = {
    username,
    display_name: adminForm.value.display_name.trim(),
    role: adminForm.value.role,
    status: adminForm.value.status,
    password: adminForm.value.password.trim() || undefined,
  }

  if (editingAdminId.value) {
    await withBusyAction('admin-save', () => updateAdmin(editingAdminId.value as number, payload), '管理员已更新', false)
  } else {
    if (!payload.password) {
      throw new Error('新增管理员时必须设置密码')
    }
    await withBusyAction('admin-create', () => createAdmin(payload), '管理员已创建', false)
  }

  await loadAdmins()
  resetAdminEditor()
  showAdminModal.value = false
}

async function handleDeleteAdmin(item: AdminUser) {
  pendingDeleteAdmin.value = item
  showAdminDeleteModal.value = true
}

function closeAdminDeleteModal() {
  if (busyAction.value === 'admin-delete') {
    return
  }
  showAdminDeleteModal.value = false
  pendingDeleteAdmin.value = null
}

async function confirmDeleteAdmin() {
  if (!pendingDeleteAdmin.value) {
    return
  }

  const item = pendingDeleteAdmin.value
  await withBusyAction('admin-delete', () => deleteAdmin(item.id), '管理员已删除', false)
  await loadAdmins()
  closeAdminDeleteModal()
}

function buildQrCodeUrl(value: string) {
  return `https://quickchart.io/qr?text=${encodeURIComponent(value)}&size=240`
}

async function copyTextValue(value: string | undefined, label: string) {
  const trimmed = (value ?? '').trim()
  if (!trimmed) {
    showToast(`当前没有可复制的${label}`, 'error')
    return
  }
  await navigator.clipboard.writeText(trimmed)
  showToast(`已复制${label}`, 'success')
}

async function copySubscriptionLink() {
  await copyTextValue(qrModalValue.value, '订阅链接')
}

async function openSubscriptionModal(user: HysteriaUser) {
  busyAction.value = 'user-subscription'
  try {
    const info = await fetchUserSubscriptionInfo(user.id)
    subscriptionInfo.value = info
    subscriptionUserId.value = user.id
    qrModalTitle.value = `${info.username} · 订阅信息`
    qrModalValue.value = info.url
    showSubscriptionModal.value = true
  } catch (error) {
    showToast(getErrorMessage(error), 'error')
  } finally {
    busyAction.value = ''
  }
}

function closeSubscriptionModal() {
  showSubscriptionModal.value = false
  subscriptionInfo.value = null
  subscriptionUserId.value = null
  qrModalTitle.value = ''
  qrModalValue.value = ''
}

async function handleRefreshLogicalUserSubscription(group: HysteriaLogicalUser) {
  const firstUser = group.details[0]
  if (!firstUser || busyAction.value !== '') {
    return
  }
  if (!window.confirm('刷新后旧订阅链接将失效，确认刷新？')) {
    return
  }
  const actionKey = `subscription-refresh-${group.username}`
  busyAction.value = actionKey
  try {
    const info = await refreshUserSubscription(firstUser.id)
    if (subscriptionUserId.value === firstUser.id) {
      subscriptionInfo.value = info
      qrModalTitle.value = `${info.username} · 订阅信息`
      qrModalValue.value = info.url
    }
    showToast('订阅链接已刷新', 'success')
  } catch (error) {
    showToast(getErrorMessage(error), 'error')
  } finally {
    busyAction.value = ''
  }
}

function buildSystemSettingsPayload(): SystemSettings {
  return {
    site_title: systemSettingsForm.value.site_title.trim(),
    public_api_base_url: systemSettingsForm.value.public_api_base_url.trim(),
    site_icon_url: systemSettingsForm.value.site_icon_url.trim(),
    login_background_url: backgroundForm.value.customUrl.trim(),
    console_background_url: systemSettingsForm.value.console_background_url.trim(),
    mock_panel_enabled: Boolean(systemSettingsForm.value.mock_panel_enabled),
    mock_node_count: Number(systemSettingsForm.value.mock_node_count) || 6,
    mock_user_count: Number(systemSettingsForm.value.mock_user_count) || 32,
    mock_running_node_count: Number(systemSettingsForm.value.mock_running_node_count) || 0,
    mock_degraded_node_count: Number(systemSettingsForm.value.mock_degraded_node_count) || 0,
    mock_stopped_node_count: Number(systemSettingsForm.value.mock_stopped_node_count) || 0,
    mock_suspended_user_count: Number(systemSettingsForm.value.mock_suspended_user_count) || 0,
    bruteforce_enabled: Boolean(systemSettingsForm.value.bruteforce_enabled),
    bruteforce_max_attempts: Number(systemSettingsForm.value.bruteforce_max_attempts) || 5,
    bruteforce_window_minutes: Number(systemSettingsForm.value.bruteforce_window_minutes) || 15,
    bruteforce_lock_minutes: Number(systemSettingsForm.value.bruteforce_lock_minutes) || 15,
    retention_agent_tasks_days: Number(systemSettingsForm.value.retention_agent_tasks_days) || 7,
    retention_traffic_history_days: Number(systemSettingsForm.value.retention_traffic_history_days) || 90,
    retention_audit_logs_days: Number(systemSettingsForm.value.retention_audit_logs_days) || 180,
  }
}

function syncMockPanelConfigFromSettings() {
  applyMockPanelConfig({
    enabled: systemSettingsForm.value.mock_panel_enabled,
    node_count: systemSettingsForm.value.mock_node_count,
    user_count: systemSettingsForm.value.mock_user_count,
    running_node_count: systemSettingsForm.value.mock_running_node_count,
    degraded_node_count: systemSettingsForm.value.mock_degraded_node_count,
    stopped_node_count: systemSettingsForm.value.mock_stopped_node_count,
    suspended_user_count: systemSettingsForm.value.mock_suspended_user_count,
  })
}

async function handleSaveLoginBackground() {
  systemSettingsForm.value = await withBusyAction(
    'system-settings',
    () => updateSystemSettings(buildSystemSettingsPayload()),
    '背景图配置已保存',
    false,
  )
  syncMockPanelConfigFromSettings()
  applyPublicAppSettings(systemSettingsForm.value)
}

async function handleResetLoginBackground() {
  backgroundForm.value = { ...DEFAULT_LOGIN_BACKGROUND_CONFIG }
  systemSettingsForm.value.console_background_url = ''
  systemSettingsForm.value = await withBusyAction(
    'system-settings',
    () => updateSystemSettings(buildSystemSettingsPayload()),
    '已恢复默认背景图',
    false,
  )
  syncMockPanelConfigFromSettings()
  applyPublicAppSettings(systemSettingsForm.value)
}

async function handleSaveSystemSettings() {
  systemSettingsForm.value = await withBusyAction(
    'system-settings',
    () => updateSystemSettings(buildSystemSettingsPayload()),
    '系统设置已保存',
    false,
  )
  syncMockPanelConfigFromSettings()
  applyPublicAppSettings(systemSettingsForm.value)
  await loadState()
}

async function handleSaveNotificationSettings() {
  const payload: NotificationSettings = {
    ...notificationSettingsForm.value,
    smtp_host: notificationSettingsForm.value.smtp_host.trim(),
    smtp_port: Number(notificationSettingsForm.value.smtp_port) || 587,
    smtp_username: notificationSettingsForm.value.smtp_username.trim(),
    smtp_password: notificationSettingsForm.value.smtp_password,
    smtp_from_email: notificationSettingsForm.value.smtp_from_email.trim(),
    smtp_from_name: notificationSettingsForm.value.smtp_from_name.trim(),
    smtp_notify_email: notificationSettingsForm.value.smtp_notify_email.trim(),
  }

  notificationSettingsForm.value = await withBusyAction(
    'notification-settings',
    () => updateNotificationSettings(payload),
    'SMTP 通知配置已保存',
    false,
  )
}

async function handleSendTestNotification() {
  await withBusyAction(
    'notification-test',
    sendTestNotification,
    '测试邮件已发送，请检查接收邮箱',
    false,
  )
}

</script>

<template>
  <div v-if="setupStatus?.requiresSetup" class="auth-shell anime-auth-shell" :style="loginBackgroundStyle">
    <section class="auth-card auth-setup-card">
      <div class="auth-header setup-header">
        <span class="auth-mark" aria-hidden="true"></span>
        <p class="eyebrow">First Install</p>
        <h1>首次安装</h1>
      </div>

      <form class="setup-form" @submit.prevent="handleInitializeSetup">
        <div class="setup-form-stack">
          <div class="setup-row">
            <label class="setup-field password-field">
              <span>MySQL 主机</span>
              <input v-model="setupForm.host" class="setup-input" type="text" />
            </label>

            <label class="setup-field">
              <span>端口</span>
              <input v-model.number="setupForm.port" class="setup-input" type="number" min="1" max="65535" />
            </label>

            <label class="setup-field">
              <span>数据库名</span>
              <input v-model="setupForm.database" class="setup-input" type="text" />
            </label>
          </div>

          <div class="setup-row">
            <label class="setup-field">
              <span>MySQL 用户名</span>
              <input v-model="setupForm.username" class="setup-input" type="text" autocomplete="username" />
            </label>

            <label class="setup-field password-field">
              <span>MySQL 密码</span>
              <div class="password-control">
                <input
                  v-model="setupForm.password"
                  class="setup-input password-input"
                  :type="isPasswordVisible('setupDb') ? 'text' : 'password'"
                  autocomplete="current-password"
                />
                <button
                  class="password-toggle"
                  :class="{ active: isPasswordVisible('setupDb') }"
                  type="button"
                  :aria-label="isPasswordVisible('setupDb') ? '隐藏密码' : '显示密码'"
                  :title="isPasswordVisible('setupDb') ? '隐藏密码' : '显示密码'"
                  @click="togglePasswordVisibility('setupDb')"
                >
                  <svg v-if="isPasswordVisible('setupDb')" viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                  </svg>
                  <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                    <path d="M5 4L19 20" />
                  </svg>
                </button>
              </div>
            </label>

            <label class="setup-field">
              <span>管理员账号</span>
              <input
                v-model="setupForm.admin_username"
                class="setup-input"
                type="text"
                autocomplete="username"
                placeholder="首次安装时创建"
                inputmode="text"
                pattern="[A-Za-z0-9]+"
                title="用户名仅支持英文和数字"
                @input="handleSetupAdminUsernameInput"
              />
            </label>
          </div>

          <label class="setup-field setup-field-full password-field">
            <span>管理员密码</span>
            <div class="password-control">
              <input
                v-model="setupForm.admin_password"
                class="setup-input password-input"
                :type="isPasswordVisible('setupAdmin') ? 'text' : 'password'"
                autocomplete="new-password"
                placeholder="至少 8 位，首次安装时创建"
              />
              <button
                class="password-toggle"
                :class="{ active: isPasswordVisible('setupAdmin') }"
                type="button"
                :aria-label="isPasswordVisible('setupAdmin') ? '隐藏密码' : '显示密码'"
                :title="isPasswordVisible('setupAdmin') ? '隐藏密码' : '显示密码'"
                @click="togglePasswordVisibility('setupAdmin')"
              >
                <svg v-if="isPasswordVisible('setupAdmin')" viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                </svg>
                <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                  <path d="M5 4L19 20" />
                </svg>
              </button>
            </div>
          </label>
        </div>

        <div class="setup-actions">
          <button class="primary auth-submit" :disabled="setupSubmitting" type="submit">
            {{ setupSubmitting ? '初始化中...' : '初始化数据库' }}
          </button>
        </div>

        <p class="error-text setup-error" :class="{ visible: Boolean(setupError) }" aria-live="polite">
          {{ setupError || ' ' }}
        </p>
      </form>
    </section>
  </div>

  <div v-else-if="!session" class="auth-shell anime-auth-shell" :style="loginBackgroundStyle">
    <section class="auth-card auth-login-card login-card">
      <div class="auth-header login-header">
        <span class="auth-mark" aria-hidden="true"></span>
        <p class="eyebrow">{{ appliedSiteTitle }}</p>
        <h1>登录</h1>
        <p v-if="insecureRemoteLogin" class="auth-note login-note">
          当前页面不是 HTTPS，登录请求已被禁用。请先在宝塔/Nginx 中为站点启用 SSL。
        </p>
      </div>

      <form class="login-form" @submit.prevent="handleLogin">
        <label class="login-field">
          <span>用户名</span>
          <input
            v-model="loginForm.username"
            class="login-input"
            type="text"
            autocomplete="username"
            autocapitalize="none"
            spellcheck="false"
            inputmode="text"
            pattern="[A-Za-z0-9]+"
            title="用户名仅支持英文和数字"
            @input="handleLoginUsernameInput"
          />
        </label>

        <label class="login-field">
          <span>密码</span>
          <div class="password-control">
            <input
              v-model="loginForm.password"
              class="login-input password-input"
              :type="isPasswordVisible('login') ? 'text' : 'password'"
              autocomplete="current-password"
            />
            <button
              class="password-toggle"
              :class="{ active: isPasswordVisible('login') }"
              type="button"
              :aria-label="isPasswordVisible('login') ? '隐藏密码' : '显示密码'"
              :title="isPasswordVisible('login') ? '隐藏密码' : '显示密码'"
              @click="togglePasswordVisibility('login')"
            >
              <svg v-if="isPasswordVisible('login')" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                <circle cx="12" cy="12" r="2.6" />
              </svg>
              <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                <circle cx="12" cy="12" r="2.6" />
                <path d="M5 4L19 20" />
              </svg>
            </button>
          </div>
        </label>

        <div class="login-actions">
          <button class="primary auth-submit login-submit" :disabled="loginLoading" type="submit">
            {{ loginLoading ? '登录中...' : '登录' }}
          </button>
        </div>

        <p class="error-text login-error" :class="{ visible: Boolean(loginError) }" aria-live="polite">
          {{ loginError || ' ' }}
        </p>

        <p v-if="authNotice" class="auth-note auth-note-success login-note">
          {{ authNotice }}
        </p>
      </form>
    </section>
  </div>

  <div v-else class="shell" :class="{ 'has-console-bg': Boolean(appliedConsoleBackgroundUrl) }" :style="consoleShellStyle">
    <Transition name="toast">
      <div v-if="toastMessage" class="toast-wrap" aria-live="polite">
        <div class="toast" :class="toastType === 'error' ? 'toast-error' : 'toast-success'">
          <span>{{ toastMessage }}</span>
          <button class="toast-close" type="button" @click="clearToast">关闭</button>
        </div>
      </div>
    </Transition>

    <aside class="sidebar">
      <div class="sidebar-top">
        <div class="sidebar-brand-card">
          <p class="sidebar-brand-text">{{ appliedSiteTitle }}</p>
        </div>

        <div class="sidebar-version-row">
          <div
            class="sidebar-version"
            :class="{ 'sidebar-version-update': versionUpdateAvailable, 'sidebar-version-upgrading': versionUpgrading }"
            @click="handleVersionClick"
          >
            <span v-if="versionUpgrading">升级中...</span>
            <span v-else-if="versionChecking">检查中...</span>
            <template v-else>
              v{{ appVersion }}
              <span v-if="versionUpdateAvailable" class="version-update-badge">更新 v{{ latestVersion }}</span>
            </template>
          </div>
        </div>
      </div>

      <nav class="nav-list">
        <button
          v-for="item in visibleSections"
          :key="item.id"
          class="nav-item"
          :class="{ active: currentSection === item.id }"
          @click="setSection(item.id)"
        >
          {{ item.label }}
        </button>
      </nav>

      <div class="sidebar-footer">
        <div
          class="sidebar-user"
          :title="`${session.displayName || session.username} (${session.username}) · ${adminRoleLabelMap[session.role]}`"
        >
          <span class="sidebar-user-avatar" aria-hidden="true">
            {{ (session.displayName || session.username || 'A').trim().charAt(0).toUpperCase() }}
          </span>
          <div class="sidebar-user-meta">
            <strong class="sidebar-user-name">{{ session.displayName || session.username }}</strong>
            <span class="sidebar-user-sub">
              <template
                v-if="session.username && session.username.trim().toLowerCase() !== (session.displayName || '').trim().toLowerCase()"
              >
                {{ session.username }} · {{ adminRoleLabelMap[session.role] }}
              </template>
              <template v-else>{{ adminRoleLabelMap[session.role] }}</template>
            </span>
          </div>
        </div>
        <button type="button" class="sidebar-logout-btn" title="退出登录" @click="handleLogout">
          退出
        </button>
      </div>
    </aside>

    <main class="content">
      <section v-if="currentSection === 'overview'" class="content-page">
        <header class="hero-card" :class="{ 'health-alert-card': systemHealth && !systemHealth.ok }">
          <div v-if="systemHealth && !systemHealth.ok" class="health-alert-content">
            <p class="eyebrow">异常公告</p>
            <h2>系统依赖检查发现异常</h2>
            <div class="health-issue-list">
              <article v-for="issue in systemHealth.issues" :key="`${issue.title}-${issue.message}`" class="health-issue-row">
                <strong>{{ issue.title }}</strong>
                <span>{{ issue.message }}</span>
              </article>
            </div>
          </div>
          <div v-else>
            <p class="eyebrow">控制台概览</p>
            <h2>节点、用户与流量状态总览</h2>
          </div>
        </header>

        <section class="metrics-grid">
          <article class="metric-card">
            <p>节点总数</p>
            <strong>{{ totalNodeCount }}</strong>
            <span class="primary">已配置节点</span>
          </article>
          <article class="metric-card">
            <p>节点概览</p>
            <strong>{{ nodeOverviewRatio }}</strong>
            <span :class="nodeOverview.degraded || nodeOverview.stopped ? 'warning' : 'success'">{{ nodeOverviewDetail }}</span>
          </article>
          <article class="metric-card">
            <p>活跃用户</p>
            <strong>{{ activeUserRatio }}</strong>
            <span class="primary">活跃 / 总用户</span>
          </article>
          <article class="metric-card">
            <p>在线用户</p>
            <strong>{{ onlineUserRatio }}</strong>
            <span class="primary">在线 / 总用户 · 连接流 {{ streamTotal }}</span>
          </article>
        </section>

        <section class="two-column">
          <article class="card full-width">
            <div class="section-head section-head-wrap">
              <div>
                <p class="eyebrow">流量总趋势</p>
                <h3>全节点 24 小时汇总趋势</h3>
              </div>
              <button class="secondary" :disabled="busyAction !== ''" @click="handleRefreshTrafficHistory">刷新</button>
            </div>
            <div v-if="trafficHistoryLoaded && trafficHistory.length" class="traffic-chart-container">
              <div ref="trafficChartContainer" class="traffic-chart-canvas"></div>
            </div>
            <div v-else-if="trafficHistoryLoaded && !trafficHistory.length" class="empty-card">
              <p>暂无数据</p>
            </div>
            <div v-else class="empty-card">
              <p>加载中...</p>
            </div>
          </article>
        </section>

      </section>

      <section v-else-if="currentSection === 'traffic'" class="content-page">
        <article class="card">
          <div class="section-head section-head-wrap">
            <div>
              <p class="eyebrow">节点流量</p>
                <h3>各节点近 30 天流量信息</h3>
            </div>
            <div class="hero-actions">
              <button class="secondary" :disabled="busyAction !== ''" @click="handleRefreshTrafficHistory">
                {{ busyAction === 'traffic-refresh' ? '刷新中...' : '刷新' }}
              </button>
            </div>
          </div>

          <div v-if="trafficNodeSummaries.length" class="traffic-node-grid">
            <article v-for="item in trafficNodeSummaries" :key="item.id" class="traffic-node-card">
              <div class="traffic-node-head">
                <div>
                  <strong>{{ item.name }}</strong>
                  <p>{{ item.host }}</p>
                </div>
                <div class="traffic-node-head-meta">
                  <span class="user-status" :class="resolveNodeRuntimeStatus(item.id) === 'unknown' ? 'suspended' : resolveNodeRuntimeStatus(item.id)">
                    {{ nodeRuntimeStatusLabel(item.id) }}
                  </span>
                </div>
              </div>

              <div class="traffic-node-metrics">
                <div class="traffic-node-metric">
                  <span>在线用户</span>
                  <strong>{{ item.onlineCount }}/{{ item.userCount }}</strong>
                </div>
                <div class="traffic-node-metric">
                  <span>30 天下行</span>
                  <strong>{{ formatChartBytes(item.totalRx) }}</strong>
                </div>
                <div class="traffic-node-metric">
                  <span>30 天上行</span>
                  <strong>{{ formatChartBytes(item.totalTx) }}</strong>
                </div>
              </div>

            </article>
          </div>
          <div v-if="trafficPagination.total > 0" class="audit-pagination">
            <div class="audit-page-size">
              <span>每页</span>
              <select v-model.number="trafficPageSize" class="compact-select" @change="handleTrafficPageSizeChange">
                <option v-for="size in trafficPageSizeOptions" :key="size" :value="size">{{ size }}</option>
              </select>
            </div>
            <span class="audit-page-info">{{ (trafficPagination.page - 1) * trafficPagination.pageSize + 1 }}-{{ Math.min(trafficPagination.page * trafficPagination.pageSize, trafficPagination.total) }} / {{ trafficPagination.total }}</span>
            <div class="audit-page-actions">
              <button class="secondary compact-button" :disabled="trafficPage <= 1" @click="setTrafficPage(trafficPage - 1)">上一页</button>
              <span>{{ trafficPage }} / {{ trafficPagination.totalPages }}</span>
              <button class="secondary compact-button" :disabled="trafficPage >= trafficPagination.totalPages" @click="setTrafficPage(trafficPage + 1)">下一页</button>
            </div>
          </div>
          <div v-else class="empty-card">
            <p>{{ trafficHistoryLoaded ? '暂无数据' : '加载中…' }}</p>
          </div>
        </article>

      </section>

      <NodeMonitor v-else-if="currentSection === 'monitor'" :initial-node-id="monitorNodeId" />

      <section v-else-if="currentSection === 'nodes'" class="content-page">
        <article class="card">
          <div class="section-head section-head-wrap">
            <div>
              <p class="eyebrow">节点列表</p>
              <h3>新增、更新、删除与节点控制</h3>
            </div>
            <div class="hero-actions">
              <button v-if="hasPermission('node.manage')" class="primary" :disabled="busyAction !== ''" @click="handleCreateNode">新增节点</button>
            </div>
          </div>

          <div v-if="nodeList.length" class="node-inline-table">
            <div class="node-inline-head">
              <span>节点名称</span>
              <span>运行状态</span>
              <span>服务器地址</span>
              <span>监听端口</span>
              <span>节点信息</span>
              <span>操作</span>
            </div>
            <article v-for="node in nodeList" :key="node.id" class="node-inline-row">
              <span class="node-inline-name">
                <strong>{{ node.name }}</strong>
              </span>
              <span class="node-inline-status">
                <span class="user-status" :class="resolveNodeRuntimeStatus(node.id) === 'unknown' ? 'suspended' : resolveNodeRuntimeStatus(node.id)">
                  {{ nodeRuntimeStatusLabel(node.id) }}
                </span>
              </span>
              <span>{{ node.host }}</span>
              <span>{{ resolveNodePortLabel(node) }}</span>
              <span class="node-inline-info">
                {{ resolveNodeDeployLabel(node) }}
                ·
                {{ resolveNodeManageLabel(node) }}
                ·
                {{ resolveNodeProtocolLabel(node) }}
                ·
                {{ node.protocol_mode === 'vless_reality' ? (node.reality_server_names || '未设置伪装域名') : (node.domain || '未设置域名') }}
                <template v-if="node.protocol_mode !== 'vless_reality'">
                  ·
                  {{ node.tls_mode === 'self_signed' ? '自签证书' : 'ACME' }}
                </template>
                <template v-if="node.manage_mode === 'agent'">
                  ·
                  <span class="user-status" :class="resolveAgentStatusClass(node)">
                    {{ resolveAgentStatusLabel(node) }}
                  </span>
                </template>
              </span>
              <span class="node-inline-actions">
                <button class="secondary compact-button" @click="monitorNodeId = node.id; void setSection('monitor')">监控</button>
                <button v-if="hasPermission('node.manage')" class="secondary compact-button" @click="handleEditNode(node)">编辑</button>
                <button v-if="hasPermission('node.manage') && node.agent_enabled" class="secondary compact-button" @click="cpuProtectionNode = node">CPU保护</button>
                <button
                  v-if="hasPermission('service.manage')"
                  class="secondary compact-button"
                  :disabled="busyAction !== ''"
                  @click="handleStartNode(node)"
                >
                  启动
                </button>
                <button
                  v-if="hasPermission('service.manage')"
                  class="secondary compact-button"
                  :disabled="busyAction !== ''"
                  @click="handleRestartNode(node)"
                >
                  重启
                </button>
                <button
                  v-if="hasPermission('service.manage')"
                  class="secondary compact-button"
                  :disabled="busyAction !== ''"
                  @click="handleStopNode(node)"
                >
                  停止
                </button>
                <button
                  v-if="hasPermission('node.manage') && hasPermission('service.manage')"
                  class="secondary compact-button danger-button"
                  :disabled="busyAction !== ''"
                  @click="handleDeleteNode(node)"
                >
                  删除
                </button>
              </span>
            </article>
          </div>
          <div v-if="nodePagination.total > 0" class="audit-pagination">
            <div class="audit-page-size">
              <span>每页</span>
              <select v-model.number="nodePageSize" class="compact-select" @change="handleNodePageSizeChange">
                <option v-for="size in listPageSizeOptions" :key="size" :value="size">{{ size }}</option>
              </select>
            </div>
            <span class="audit-page-info">{{ (nodePagination.page - 1) * nodePagination.pageSize + 1 }}-{{ Math.min(nodePagination.page * nodePagination.pageSize, nodePagination.total) }} / {{ nodePagination.total }}</span>
            <div class="audit-page-actions">
              <button class="secondary compact-button" :disabled="nodePage <= 1" @click="setNodePage(nodePage - 1)">上一页</button>
              <span>{{ nodePage }} / {{ nodePagination.totalPages }}</span>
              <button class="secondary compact-button" :disabled="nodePage >= nodePagination.totalPages" @click="setNodePage(nodePage + 1)">下一页</button>
            </div>
          </div>
          <div v-else class="empty-card">
            <p>{{ listLoadErrors.nodes ? '加载失败，请重试' : nodesLoaded ? '暂无节点' : '加载中…' }}</p>
          </div>
        </article>
      </section>

      <section v-else-if="currentSection === 'users'" class="content-page">
        <section class="content-stack">
          <article class="card">
            <div class="section-head section-head-wrap">
              <div>
                <p class="eyebrow">用户列表</p>
                <h3>用户管理</h3>
              </div>
              <div class="hero-actions">
                <select v-model="userViewFilter" class="search-input user-view-filter" @change="handleUserViewFilterChange">
                  <option v-for="option in userViewFilterOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
                </select>
                <input v-model="userFilter" class="search-input" type="text" placeholder="搜索用户名" @input="handleUserFilterInput" />
                <button v-if="hasPermission('user.manage')" class="primary" :disabled="busyAction !== ''" @click="openCreateUserModal">新增用户</button>
              </div>
            </div>

            <div v-if="filteredLogicalUsers.length" class="user-list-summary">
              <div class="user-list-stats">
                <span class="user-list-stat">用户 {{ filteredLogicalUsers.length }}/{{ userPagination.total }}</span>
                <span class="user-list-stat">正常 {{ filteredActiveUsers }}/{{ filteredLogicalUsers.length }}</span>
                <span class="user-list-stat">异常 {{ filteredSuspendedUsers }}</span>
                <span class="user-list-stat">流量 {{ formatTrafficGB(filteredQuotaUsedGb) }}/{{ formatTrafficGB(filteredQuotaTotalGb) }} GB</span>
                <span class="user-list-stat">实时 {{ filteredRealtimeUsers }}/{{ filteredLogicalUsers.length }}</span>
              </div>
            </div>

            <div v-if="filteredLogicalUsers.length" class="user-list-table">
              <div class="user-list-head">
                <span>用户名</span>
                <span>到期时间</span>
                <span>流量进度</span>
                <span>限速</span>
                <span>实时速率</span>
                <span>操作</span>
              </div>
              <template v-for="group in filteredLogicalUsers" :key="group.username">
                <article class="user-list-row logical-user-row" @click="toggleLogicalUserDetails(group)">
                  <span class="user-list-cell user-list-name" data-label="用户名">
                    <strong>{{ group.username }}</strong>
                    <small>{{ isLogicalUserExpanded(group) ? '收起节点明细' : '展开节点明细' }}</small>
                  </span>
                  <span class="user-list-cell" data-label="到期时间">{{ resolveLogicalUserExpiresAt(group) }}</span>
                  <span class="user-list-cell user-list-traffic" data-label="流量进度">
                    <div class="user-list-traffic-top">
                        <span class="traffic-text">{{ formatTrafficGB(resolveLogicalUserUsedGb(group)) }} / {{ formatTrafficGB(group.quota_gb) }} GB · {{ resolveLogicalUserQuotaPercent(group).toFixed(0) }}%</span>
                    </div>
                    <div class="traffic-bar-wrap user-list-traffic-bar">
                      <div class="traffic-bar" :style="{ width: resolveLogicalUserQuotaPercent(group) + '%' }"></div>
                    </div>
                  </span>
                  <span class="user-list-cell" data-label="限速">{{ resolveLogicalUserSpeedLimit(group) }}</span>
                  <span class="user-list-cell user-list-realtime" data-label="实时速率">
                    <span class="traffic-realtime-item" title="下行">↓ {{ formatMbps(aggregateLogicalUserRate(group).rxMbps) }}</span>
                    <span class="traffic-realtime-item" title="上行">↑ {{ formatMbps(aggregateLogicalUserRate(group).txMbps) }}</span>
                  </span>
                  <span class="user-list-cell user-list-actions" data-label="操作" @click.stop>
                    <button class="secondary compact-button" :disabled="busyAction === 'user-subscription'" @click="handleOpenLogicalUserSubscription(group)">{{ busyAction === 'user-subscription' ? '加载中...' : '订阅信息' }}</button>
                    <button
                      v-if="hasPermission('user.manage')"
                      class="secondary compact-button"
                      :disabled="busyAction !== ''"
                      @click="handleRefreshLogicalUserSubscription(group)"
                    >
                      {{ busyAction === `subscription-refresh-${group.username}` ? '刷新中...' : '刷新订阅' }}
                    </button>
                    <button v-if="hasPermission('user.manage')" class="secondary compact-button" @click="handleEditLogicalUser(group)">编辑</button>
                    <button v-if="hasPermission('user.manage')" class="secondary compact-button danger-button" @click="handleDeleteLogicalUser(group)">删除</button>
                  </span>
                </article>

                <div v-if="isLogicalUserExpanded(group)" class="user-detail-list">
                  <article v-for="user in visibleLogicalUserDetails(group)" :key="user.id" class="user-detail-row">
                    <span class="user-list-cell user-list-name" data-label="节点">
                      <strong>{{ resolveUserNodeName(user) }}</strong>
                    </span>
                    <span class="user-list-cell user-list-traffic" data-label="流量进度">
                      <div class="user-list-traffic-top">
                        <span class="traffic-text">
                          {{ formatTrafficGB(resolveUserUsedGb(user)) }} / {{ formatTrafficGB(user.quota_gb) }} GB · {{ resolveUserQuotaPercent(user).toFixed(0) }}%
                          · ↓ {{ formatMbps(userTrafficRateMap[userTrafficKey(user.node_id, user.username)]?.rxMbps) }}
                          ↑ {{ formatMbps(userTrafficRateMap[userTrafficKey(user.node_id, user.username)]?.txMbps) }}
                        </span>
                      </div>
                      <div class="traffic-bar-wrap user-list-traffic-bar">
                        <div class="traffic-bar" :style="{ width: resolveUserQuotaPercent(user) + '%' }"></div>
                      </div>
                    </span>
                  </article>
                </div>
              </template>
            </div>
            <div v-if="userPagination.total > 0" class="audit-pagination">
              <div class="audit-page-size">
                <span>每页</span>
                <select v-model.number="userPageSize" class="compact-select" @change="handleUserPageSizeChange">
                  <option v-for="size in listPageSizeOptions" :key="size" :value="size">{{ size }}</option>
                </select>
              </div>
              <span class="audit-page-info">{{ (userPagination.page - 1) * userPagination.pageSize + 1 }}-{{ Math.min(userPagination.page * userPagination.pageSize, userPagination.total) }} / {{ userPagination.total }}</span>
              <div class="audit-page-actions">
                <button class="secondary compact-button" :disabled="userPage <= 1" @click="setUserPage(userPage - 1)">上一页</button>
                <span>{{ userPage }} / {{ userPagination.totalPages }}</span>
                <button class="secondary compact-button" :disabled="userPage >= userPagination.totalPages" @click="setUserPage(userPage + 1)">下一页</button>
              </div>
            </div>
            <div v-else class="empty-card">
              <p>{{ listLoadErrors.users ? '加载失败，请重试' : usersLoaded ? '暂无用户' : '加载中…' }}</p>
            </div>
          </article>
        </section>
      </section>

      <RoutingRulesPanel v-else-if="currentSection === 'routingRules'" :can-manage="hasPermission('config.manage')" @notify="showToast" />

      <section v-else-if="currentSection === 'logsAudit'" class="content-page">
        <section class="content-stack log-page-stack">
          <article class="card logs-filter-card">
            <div class="logs-filter-toolbar">
              <div class="logs-filter-title">
                <div class="log-source-switch log-page-tabs" role="tablist" aria-label="日志类型">
                  <button v-if="hasPermission('logs.view')" id="node-log-tab" type="button" role="tab" :aria-selected="activeLogTab === 'logs'" aria-controls="node-log-panel" :class="{ active: activeLogTab === 'logs' }" @click="setLogTab('logs')">节点日志</button>
                  <button v-if="hasPermission('audit.view')" id="audit-log-tab" type="button" role="tab" :aria-selected="activeLogTab === 'audit'" aria-controls="audit-log-panel" :class="{ active: activeLogTab === 'audit' }" @click="setLogTab('audit')">审计日志</button>
                </div>
              </div>
              <div class="logs-filter-actions">
                <div class="refresh-mode-group">
                  <label class="refresh-mode-label">
                    <input type="radio" v-model="auditLogRefreshMode" value="auto" @change="handleAuditLogRefreshModeChange" />
                    实时
                  </label>
                  <label class="refresh-mode-label">
                    <input type="radio" v-model="auditLogRefreshMode" value="manual" @change="handleAuditLogRefreshModeChange" />
                    手动
                  </label>
                </div>
              </div>
            </div>
          </article>

          <section class="log-page-body">
          <article v-if="activeLogTab === 'logs'" id="node-log-panel" role="tabpanel" aria-labelledby="node-log-tab" class="card logs-panel-card">
            <div class="section-head section-head-wrap">
              <div>
                <p class="eyebrow">节点日志</p>
                <h3>{{ selectedLogHeading }}</h3>
              </div>
              <div v-if="hasPermission('logs.view')" class="logs-panel-actions">
                <select v-model="selectedLogNodeId" class="search-input node-filter-select" @change="handleLogNodeChange">
                  <option :value="null">请选择节点</option>
                  <option v-for="node in nodeList" :key="node.id" :value="node.id">
                    ID #{{ node.id }} · {{ node.name }}
                  </option>
                </select>
                <div class="audit-page-actions">
                  <button class="secondary compact-button" :disabled="nodePage <= 1" @click="setNodePage(nodePage - 1)">上一页</button>
                  <span>{{ nodePage }} / {{ nodePagination.totalPages }}</span>
                  <button class="secondary compact-button" :disabled="nodePage >= nodePagination.totalPages" @click="setNodePage(nodePage + 1)">下一页</button>
                </div>

                <div class="log-source-switch" role="group" aria-label="日志来源">
                  <button
                    type="button"
                    :class="{ active: selectedLogSource === 'service' }"
                    :disabled="busyAction !== ''"
                    @click="handleLogSourceChange('service')"
                  >
                    服务
                  </button>
                  <button
                    type="button"
                    :class="{ active: selectedLogSource === 'agent' }"
                    :disabled="busyAction !== '' || !selectedLogNodeUsesAgent"
                    @click="handleLogSourceChange('agent')"
                  >
                    Agent
                  </button>
                </div>
                <button class="secondary" :disabled="busyAction !== '' || !selectedLogNodeId || realtimeLogRefreshEnabled" @click="handleRefreshLogs">刷新日志</button>
              </div>
            </div>
            <pre ref="logsOutputRef" class="terminal-output large-terminal">{{
              hasPermission('logs.view') ? (displayLogsText || (logsLoaded ? '暂无日志输出' : '加载中…')) : '当前角色无权查看日志'
            }}</pre>
          </article>

          <article v-else id="audit-log-panel" role="tabpanel" aria-labelledby="audit-log-tab" class="card logs-panel-card">
            <div class="section-head section-head-wrap">
              <div>
                <p class="eyebrow">审计日志</p>
                <h3>后台关键操作记录</h3>
              </div>
              <button v-if="hasPermission('audit.view')" class="secondary" :disabled="busyAction !== '' || realtimeLogRefreshEnabled" @click="handleRefreshAuditLogs">刷新审计</button>
            </div>
            <template v-if="hasPermission('audit.view') && auditLogs.length">
              <div class="audit-records-panel">
                <div ref="auditLogListRef" class="audit-preview-list">
                  <article v-for="item in paginatedAuditLogs" :key="item.id" class="audit-preview-row">
                    <strong>{{ formatAuditAction(item.action) }}</strong>
                    <span>{{ item.admin_display_name || item.admin_username || 'system' }}</span>
                    <span>{{ item.created_at }}</span>
                  </article>
                </div>
                <div class="audit-pagination">
                  <div class="audit-page-size">
                    <span>每页</span>
                    <select v-model.number="auditLogPageSize" class="compact-select" @change="handleAuditPageSizeChange">
                      <option v-for="size in listPageSizeOptions" :key="size" :value="size">{{ size }}</option>
                    </select>
                  </div>
                  <span class="audit-page-info">{{ auditLogPageStart }}-{{ auditLogPageEnd }} / {{ auditLogPagination.total }}</span>
                  <div class="audit-page-actions">
                    <button class="secondary compact-button" :disabled="auditLogPage <= 1" @click="setAuditLogPage(auditLogPage - 1)">上一页</button>
                    <span>{{ auditLogPage }} / {{ auditLogTotalPages }}</span>
                    <button class="secondary compact-button" :disabled="auditLogPage >= auditLogTotalPages" @click="setAuditLogPage(auditLogPage + 1)">下一页</button>
                  </div>
                </div>
              </div>
            </template>
            <div v-else class="empty-card">
              <p>{{ hasPermission('audit.view') ? (listLoadErrors.audit ? '加载失败，请重试' : auditLogsLoaded ? '暂无记录' : '加载中…') : '无权查看' }}</p>
            </div>
          </article>
          </section>
        </section>
      </section>

      <section v-else-if="currentSection === 'permissions'" class="content-page">
        <section class="content-stack">
          <article class="card">
            <div class="section-head section-head-wrap">
              <div>
                <p class="eyebrow">权限控制</p>
                <h3>管理员角色与操作范围</h3>
              </div>
              <div class="hero-actions">
                <button class="secondary" :disabled="busyAction !== ''" @click="() => loadAdmins()">刷新列表</button>
                <button class="primary" :disabled="busyAction !== ''" @click="openCreateAdminModal">新增管理员</button>
              </div>
            </div>

            <div v-if="admins.length" class="entity-list">
              <article v-for="item in admins" :key="item.id" class="entity-row entity-row-wide">
                <div class="entity-main">
                  <div class="entity-title-line">
                    <strong>{{ item.display_name }}</strong>
                    <span class="pill">{{ adminRoleLabelMap[item.role] }}</span>
                    <span class="user-status" :class="item.status === 'active' ? 'active' : 'suspended'">
                      {{ adminStatusLabelMap[item.status] }}
                    </span>
                  </div>
                  <p class="entity-copy">{{ item.username }} · 最近登录 {{ item.last_login_at || '暂无' }}</p>
                  <div class="entity-meta-grid">
                    <span>创建时间: {{ item.created_at }}</span>
                    <span>更新时间: {{ item.updated_at }}</span>
                  </div>
                </div>
                <div class="table-actions">
                  <button class="secondary compact-button" @click="handleEditAdmin(item)">编辑</button>
                  <button class="secondary compact-button danger-button" @click="handleDeleteAdmin(item)">删除</button>
                </div>
              </article>
            </div>
            <div v-if="adminPagination.total > 0" class="audit-pagination">
              <div class="audit-page-size">
                <span>每页</span>
                <select v-model.number="adminPageSize" class="compact-select" @change="handleAdminPageSizeChange">
                  <option v-for="size in listPageSizeOptions" :key="size" :value="size">{{ size }}</option>
                </select>
              </div>
              <span class="audit-page-info">{{ (adminPagination.page - 1) * adminPagination.pageSize + 1 }}-{{ Math.min(adminPagination.page * adminPagination.pageSize, adminPagination.total) }} / {{ adminPagination.total }}</span>
              <div class="audit-page-actions">
                <button class="secondary compact-button" :disabled="adminPage <= 1" @click="setAdminPage(adminPage - 1)">上一页</button>
                <span>{{ adminPage }} / {{ adminPagination.totalPages }}</span>
                <button class="secondary compact-button" :disabled="adminPage >= adminPagination.totalPages" @click="setAdminPage(adminPage + 1)">下一页</button>
              </div>
            </div>
            <div v-else class="empty-card">
              <p>{{ listLoadErrors.admins ? '加载失败，请重试' : adminsLoaded ? '暂无管理员' : '加载中…' }}</p>
            </div>
          </article>
        </section>
      </section>

      <section v-else-if="currentSection === 'notifications'" class="content-page">
        <section class="content-stack mail-stack">
          <article class="hero-card mail-hero-card">
            <div class="mail-hero-heading">
              <p class="eyebrow">通知服务</p>
              <div class="mail-hero-title-row">
                <h2>邮件通知</h2>
                <span class="mail-state-badge" :class="{ active: notificationSettingsForm.smtp_enabled }">
                  {{ notificationSettingsForm.smtp_enabled ? 'SMTP 已启用' : 'SMTP 未启用' }}
                </span>
              </div>
            </div>
            <div class="mail-hero-actions">
              <div class="mail-master-switch">
                <span>SMTP 服务</span>
                <ToggleSwitch v-model="notificationSettingsForm.smtp_enabled" label="启用 SMTP 通知" />
              </div>
              <button class="secondary" :disabled="busyAction === 'notification-test'" @click="handleSendTestNotification">发送测试</button>
              <button class="primary" :disabled="busyAction === 'notification-settings'" @click="handleSaveNotificationSettings">保存通知</button>
            </div>
          </article>

          <section class="mail-layout">
            <article class="card mail-config-card">
              <div class="section-head">
                <div>
                  <p class="eyebrow">SMTP</p>
                  <h3>发信通道配置</h3>
                </div>
              </div>
              <div class="mail-form-sections">
                <div class="mail-conn-grid">
                  <label class="config-field">
                    <span class="meta-label">SMTP 服务器</span>
                    <input v-model="notificationSettingsForm.smtp_host" class="background-select" type="text" placeholder="smtp.example.com" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">端口</span>
                    <input v-model.number="notificationSettingsForm.smtp_port" class="background-select" type="number" min="1" max="65535" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">加密方式</span>
                    <select v-model="notificationSettingsForm.smtp_encryption" class="background-select">
                      <option value="tls">STARTTLS</option>
                      <option value="ssl">SSL</option>
                      <option value="none">不加密</option>
                    </select>
                  </label>
                </div>

                <div class="mail-account-grid">
                  <label class="config-field">
                    <span class="meta-label">SMTP 用户名</span>
                    <input v-model="notificationSettingsForm.smtp_username" class="background-select" type="text" autocomplete="off" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">SMTP 密码</span>
                    <input
                      v-model="notificationSettingsForm.smtp_password"
                      class="background-select"
                      type="password"
                      autocomplete="new-password"
                      :placeholder="notificationSettingsForm.smtp_password_configured ? '已保存，留空不修改' : '请输入 SMTP 密码'"
                    />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">发件邮箱</span>
                    <input v-model="notificationSettingsForm.smtp_from_email" class="background-select" type="email" placeholder="noreply@example.com" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">发件名称</span>
                    <input v-model="notificationSettingsForm.smtp_from_name" class="background-select" type="text" placeholder="PrismMX" />
                  </label>
                  <label class="config-field wide-field">
                    <span class="meta-label">接收邮箱</span>
                    <input v-model="notificationSettingsForm.smtp_notify_email" class="background-select" type="email" placeholder="admin@example.com" />
                  </label>
                </div>
              </div>
            </article>

            <article class="card mail-config-card mail-alert-card">
              <div class="section-head">
                <div>
                  <p class="eyebrow">告警策略</p>
                  <h3>节点异常通知</h3>
                </div>
              </div>
              <div class="mail-alert-body">
                <div class="setting-toggle-row">
                  <div class="setting-toggle-copy">
                    <span class="setting-toggle-title">节点采样异常通知</span>
                    <span class="setting-toggle-desc">需先开启 SMTP 服务</span>
                  </div>
                  <ToggleSwitch v-model="notificationSettingsForm.node_alert_enabled" label="节点采样异常通知" />
                </div>

                <label class="config-field">
                  <span class="meta-label">连续无采样告警时间（秒）</span>
                  <input v-model.number="notificationSettingsForm.node_alert_timeout_seconds" class="background-select" type="number" min="30" max="86400" />
                  <small class="mail-field-hint">同次异常仅通知一次，恢复采样后重新计次。</small>
                </label>

                <div class="mail-summary-list">
                  <div class="mail-summary-item">
                    <span>发信通道</span>
                    <strong>{{ notificationSettingsForm.smtp_host ? `${notificationSettingsForm.smtp_host}:${notificationSettingsForm.smtp_port}` : '未配置' }}</strong>
                  </div>
                  <div class="mail-summary-item">
                    <span>告警状态</span>
                    <strong>{{ notificationSettingsForm.smtp_enabled && notificationSettingsForm.node_alert_enabled ? `已生效 · ${notificationSettingsForm.node_alert_timeout_seconds}s` : '未启用' }}</strong>
                  </div>
                </div>
              </div>
            </article>
          </section>
        </section>
      </section>

      <section v-else-if="currentSection === 'appearance'" class="content-page">
        <section class="content-stack appearance-stack">
          <article class="hero-card appearance-hero-card">
            <div>
              <p class="eyebrow">综合配置</p>
              <h2>综合配置</h2>
            </div>
            <div class="appearance-hero-pills">
              <div class="appearance-pill">
                <span>站点标题</span>
                <strong>{{ appearanceSiteTitle }}</strong>
              </div>
              <div class="appearance-pill">
                <span>Mock 面板</span>
                <strong>{{ appearanceMockSummary }}</strong>
              </div>
              <div class="appearance-pill">
                <span>登录保护</span>
                <strong>{{ appearanceSecuritySummary }}</strong>
              </div>
            </div>
          </article>

          <section class="appearance-layout">
            <div class="appearance-main">
              <article class="card appearance-config-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">站点配置</p>
                    <h3>基础信息</h3>
                  </div>
                  <div class="hero-actions">
                    <button class="primary" :disabled="busyAction === 'system-settings'" @click="handleSaveSystemSettings">保存基础配置</button>
                  </div>
                </div>

                <div class="background-config-grid appearance-form-grid">
                  <label class="config-field">
                    <span class="meta-label">面板标题</span>
                    <input
                      v-model="systemSettingsForm.site_title"
                      class="background-select"
                      type="text"
                      placeholder="PrismMX"
                    />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">面板图标</span>
                    <input
                      v-model="systemSettingsForm.site_icon_url"
                      class="background-select"
                      type="text"
                      placeholder="https://example.com/icon.png"
                    />
                  </label>
                  <label class="config-field wide-field">
                    <span class="meta-label">面板公网 API 地址</span>
                    <input
                      v-model="systemSettingsForm.public_api_base_url"
                      class="background-select"
                      type="text"
                      placeholder="https://panel.example.com/api"
                    />
                  </label>
                </div>
              </article>

              <article class="card appearance-config-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">页面背景</p>
                    <h3>视觉配置</h3>
                  </div>
                  <div class="hero-actions">
                    <button class="secondary" :disabled="busyAction === 'system-settings'" @click="handleResetLoginBackground">恢复默认</button>
                    <button class="primary" :disabled="busyAction === 'system-settings'" @click="handleSaveLoginBackground">保存背景</button>
                  </div>
                </div>

                <div class="background-config-grid appearance-form-grid">
                  <label class="config-field wide-field">
                    <span class="meta-label">登录页背景图 URL</span>
                    <input
                      v-model="backgroundForm.customUrl"
                      class="background-select"
                      type="text"
                      placeholder="https://example.com/login-bg.jpg"
                    />
                  </label>
                  <label class="config-field wide-field">
                    <span class="meta-label">管理后台背景图 URL</span>
                    <input
                      v-model="systemSettingsForm.console_background_url"
                      class="background-select"
                      type="text"
                      placeholder="https://example.com/console-bg.jpg"
                    />
                  </label>
                </div>
              </article>

              <article class="card appearance-config-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">Mock 面板</p>
                    <h3>演示数据</h3>
                  </div>
                  <div class="hero-actions">
                    <button class="primary" :disabled="busyAction === 'system-settings'" @click="handleSaveSystemSettings">保存 Mock 配置</button>
                  </div>
                </div>

                <div class="background-config-grid appearance-form-grid">
                  <div class="wide-field setting-toggle-row">
                    <div class="setting-toggle-copy">
                      <span class="setting-toggle-title">启用 Mock 数据面板</span>
                    </div>
                    <ToggleSwitch v-model="systemSettingsForm.mock_panel_enabled" label="启用 Mock 数据面板" />
                  </div>
                  <label class="config-field">
                    <span class="meta-label">Mock 节点数</span>
                    <input v-model.number="systemSettingsForm.mock_node_count" class="background-select" type="number" min="1" max="200" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">Mock 用户数</span>
                    <input v-model.number="systemSettingsForm.mock_user_count" class="background-select" type="number" min="1" max="5000" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">运行中节点数</span>
                    <input v-model.number="systemSettingsForm.mock_running_node_count" class="background-select" type="number" min="0" max="200" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">降级节点数</span>
                    <input v-model.number="systemSettingsForm.mock_degraded_node_count" class="background-select" type="number" min="0" max="200" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">停止节点数</span>
                    <input v-model.number="systemSettingsForm.mock_stopped_node_count" class="background-select" type="number" min="0" max="200" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">停用用户数</span>
                    <input v-model.number="systemSettingsForm.mock_suspended_user_count" class="background-select" type="number" min="0" max="5000" />
                  </label>
                </div>
              </article>

              <article class="card appearance-config-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">登录安全</p>
                    <h3>防暴力破解</h3>
                  </div>
                  <div class="hero-actions">
                    <button class="primary" :disabled="busyAction === 'system-settings'" @click="handleSaveSystemSettings">保存安全配置</button>
                  </div>
                </div>

                <div class="background-config-grid security-config-grid appearance-form-grid">
                  <div class="wide-field setting-toggle-row">
                    <div class="setting-toggle-copy">
                      <span class="setting-toggle-title">启用登录防暴力破解</span>
                    </div>
                    <ToggleSwitch v-model="systemSettingsForm.bruteforce_enabled" label="启用登录防暴力破解" />
                  </div>
                  <label class="config-field">
                    <span class="meta-label">最大失败次数</span>
                    <input v-model.number="systemSettingsForm.bruteforce_max_attempts" class="background-select" type="number" min="1" max="30" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">统计窗口（分钟）</span>
                    <input v-model.number="systemSettingsForm.bruteforce_window_minutes" class="background-select" type="number" min="1" max="1440" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">锁定时长（分钟）</span>
                    <input v-model.number="systemSettingsForm.bruteforce_lock_minutes" class="background-select" type="number" min="1" max="1440" />
                  </label>
                </div>
              </article>

              <article class="card appearance-config-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">数据清理</p>
                    <h3>自动保留策略</h3>
                  </div>
                  <div class="hero-actions">
                    <button class="primary" :disabled="busyAction === 'system-settings'" @click="handleSaveSystemSettings">保存清理配置</button>
                  </div>
                </div>

                <div class="background-config-grid security-config-grid appearance-form-grid">
                  <label class="config-field">
                    <span class="meta-label">任务记录保留（天）</span>
                    <input v-model.number="systemSettingsForm.retention_agent_tasks_days" class="background-select" type="number" min="1" max="365" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">流量历史保留（天）</span>
                    <input v-model.number="systemSettingsForm.retention_traffic_history_days" class="background-select" type="number" min="7" max="3650" />
                  </label>
                  <label class="config-field">
                    <span class="meta-label">审计日志保留（天）</span>
                    <input v-model.number="systemSettingsForm.retention_audit_logs_days" class="background-select" type="number" min="7" max="3650" />
                  </label>
                </div>
              </article>
            </div>

            <aside class="appearance-side">
              <article class="card appearance-preview-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">实时预览</p>
                    <h3>{{ previewTarget === 'console' ? '管理后台效果' : '登录页效果' }}</h3>
                  </div>
                  <div class="preview-target-tabs">
                    <button type="button" class="preview-target-btn" :class="{ active: previewTarget === 'console' }" @click="previewTarget = 'console'">后台</button>
                    <button type="button" class="preview-target-btn" :class="{ active: previewTarget === 'login' }" @click="previewTarget = 'login'">登录页</button>
                  </div>
                </div>

                <div v-if="previewTarget === 'console'" class="console-background-preview appearance-login-preview" :style="consolePreviewStyle">
                  <div class="console-preview-sidebar">
                    <span class="console-preview-brand">{{ appearanceSiteTitle }}</span>
                    <i class="console-preview-nav active"></i>
                    <i class="console-preview-nav"></i>
                    <i class="console-preview-nav"></i>
                  </div>
                  <div class="console-preview-main">
                    <div class="console-preview-bar"></div>
                    <div class="console-preview-metrics">
                      <div></div>
                      <div></div>
                      <div></div>
                    </div>
                    <div class="console-preview-panel"></div>
                  </div>
                </div>

                <div v-else class="login-background-preview appearance-login-preview" :style="backgroundPreviewStyle">
                  <div class="preview-login-card appearance-preview-login-card">
                    <div class="appearance-preview-brand">
                      <img
                        v-if="systemSettingsForm.site_icon_url.trim()"
                        class="appearance-brand-icon"
                        :src="systemSettingsForm.site_icon_url.trim()"
                        alt="站点图标预览"
                      />
                      <span v-else class="preview-mark"></span>
                      <div>
                        <strong>{{ appearanceSiteTitle }}</strong>
                        <p>{{ appearanceApiBaseUrl }}</p>
                      </div>
                    </div>
                  </div>
                </div>
              </article>

              <article class="card appearance-summary-card">
                <div class="section-head section-head-wrap">
                  <div>
                    <p class="eyebrow">当前摘要</p>
                    <h3>生效状态</h3>
                  </div>
                </div>

                <div class="appearance-status-grid">
                  <div class="appearance-status-item">
                    <span class="meta-label">站点标题</span>
                    <strong>{{ appearanceSiteTitle }}</strong>
                    <small>{{ systemSettingsForm.site_icon_url.trim() ? '已配置自定义图标' : '使用默认图标' }}</small>
                  </div>
                  <div class="appearance-status-item">
                    <span class="meta-label">公网 API</span>
                    <strong>{{ appearanceApiBaseUrl }}</strong>
                    <small>节点回调与安装流程依赖该地址</small>
                  </div>
                  <div class="appearance-status-item">
                    <span class="meta-label">Mock 状态</span>
                    <strong>{{ systemSettingsForm.mock_panel_enabled ? '已启用' : '未启用' }}</strong>
                    <small>{{ appearanceMockSummary }}</small>
                  </div>
                  <div class="appearance-status-item">
                    <span class="meta-label">登录保护</span>
                    <strong>{{ systemSettingsForm.bruteforce_enabled ? '已启用' : '未启用' }}</strong>
                    <small>{{ appearanceSecuritySummary }}</small>
                  </div>
                </div>
              </article>
            </aside>
          </section>
        </section>
      </section>
    </main>

    <CPUProtectionDialog v-if="cpuProtectionNode" :node-id="cpuProtectionNode.id" :node-name="cpuProtectionNode.name" @close="cpuProtectionNode = null" />
    <div v-if="showNodeModal" class="modal-overlay">
      <section class="modal-card node-editor">
        <div class="section-head section-head-wrap">
          <div>
            <p class="eyebrow">节点编辑</p>
            <h3>{{ nodeModalTitle }}</h3>
          </div>
          <div class="hero-actions">
            <button class="secondary" :disabled="busyAction === 'node-save'" @click="handleResetNodeForm">重置表单</button>
            <button class="secondary" :disabled="busyAction === 'node-save'" @click="closeNodeModal">关闭</button>
            <button class="primary" :disabled="busyAction === 'node-save'" @click="handleSaveNode">{{ nodeSubmitLabel }}</button>
          </div>
        </div>

        <div class="form-grid two-up-grid modal-form-grid">
          <label class="form-field">
            <span>节点名称</span>
            <input v-model="nodeForm.name" type="text" placeholder="default-node" />
          </label>
          <div class="form-field">
            <span>部署位置</span>
            <NodeRadioGroup v-model="nodeForm.deploy_mode" label="部署位置" :options="[{value: 'ssh', label: '远程部署'}, {value: 'local', label: '本地部署'}]" />
          </div>
          <div class="form-field">
            <span>协议模式</span>
            <NodeRadioGroup v-model="nodeForm.protocol_mode" label="协议模式" :options="[{value: 'hysteria2', label: 'Hysteria2'}, {value: 'vless_reality', label: 'VLESS+REALITY'}, {value: 'dual', label: '双协议'}]" />
          </div>
          <label v-if="nodeForm.deploy_mode === 'ssh'" class="form-field">
            <span>服务器地址</span>
            <input v-model="nodeForm.host" type="text" placeholder="1.2.3.4 或 server.example.com" />
          </label>
          <label v-else-if="protocolHasVless" class="form-field">
            <span>公网连接地址</span>
            <input v-model="nodeForm.host" type="text" placeholder="公网 IP 或域名（用于生成 VLESS 订阅）" />
          </label>
          <label v-if="nodeForm.deploy_mode === 'ssh'" class="form-field">
            <span>SSH 端口</span>
            <input v-model.number="nodeForm.ssh_port" type="number" min="1" />
          </label>
          <label v-if="nodeForm.deploy_mode === 'ssh'" class="form-field">
            <span>SSH 用户</span>
            <input v-model="nodeForm.ssh_username" type="text" placeholder="root" />
          </label>
          <div v-if="nodeForm.deploy_mode === 'ssh'" class="form-field">
            <span>认证方式</span>
            <NodeRadioGroup v-model="nodeForm.ssh_auth_type" label="认证方式" :options="[{value: 'password', label: '密码'}, {value: 'key', label: '私钥'}]" />
          </div>
          <label class="form-field password-field" v-if="nodeForm.deploy_mode === 'ssh' && nodeForm.ssh_auth_type === 'password'">
            <span>SSH 密码</span>
            <div class="password-control">
              <input :placeholder="nodeSecretSaved('ssh_password') ? '••••••••' : ''" v-model="nodeForm.ssh_password" class="password-input" :type="isPasswordVisible('nodeSsh') ? 'text' : 'password'" />
              <button
                class="password-toggle"
                :class="{ active: isPasswordVisible('nodeSsh') }"
                type="button"
                :aria-label="isPasswordVisible('nodeSsh') ? '隐藏密码' : '显示密码'"
                :title="isPasswordVisible('nodeSsh') ? '隐藏密码' : '显示密码'"
                @click="togglePasswordVisibility('nodeSsh')"
              >
                <svg v-if="isPasswordVisible('nodeSsh')" viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                </svg>
                <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                  <path d="M5 4L19 20" />
                </svg>
              </button>
            </div>
          </label>
          <div v-if="nodeForm.deploy_mode === 'ssh' && nodeForm.ssh_auth_type === 'key'" class="form-field key-upload-field">
            <span>SSH 私钥</span>
            <div class="key-upload-panel">
              <input ref="nodePrivateKeyInput" class="key-upload-native" type="file" accept=".pem,.key,.rsa" @change="handleNodePrivateKeyFileChange" />
              <div class="key-upload-summary" :class="{ 'key-upload-summary-ready': nodeForm.ssh_private_key_uploaded || Boolean(nodePrivateKeyFile) }">
                <p class="key-upload-name">{{ nodePrivateKeyFile ? nodePrivateKeyFile.name : (nodeForm.ssh_private_key_name || '未选择任何文件') }}</p>
                <button
                  class="secondary key-upload-trigger"
                  :disabled="nodeKeyUploading || busyAction === 'node-save'"
                  type="button"
                  @click="openNodePrivateKeyPicker"
                >
                  点击上传
                </button>
              </div>
            </div>
          </div>
          <label v-if="nodeForm.deploy_mode === 'ssh'" class="form-field password-field">
            <span>Sudo 密码</span>
            <div class="password-control">
              <input
                v-model="nodeForm.sudo_password"
                class="password-input"
                :type="isPasswordVisible('nodeSudo') ? 'text' : 'password'"
                :placeholder="nodeSecretSaved('sudo_password') ? '••••••••' : '如与 SSH 密码一致可重复填写'"
              />
              <button
                class="password-toggle"
                :class="{ active: isPasswordVisible('nodeSudo') }"
                type="button"
                :aria-label="isPasswordVisible('nodeSudo') ? '隐藏密码' : '显示密码'"
                :title="isPasswordVisible('nodeSudo') ? '隐藏密码' : '显示密码'"
                @click="togglePasswordVisibility('nodeSudo')"
              >
                <svg v-if="isPasswordVisible('nodeSudo')" viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                </svg>
                <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                  <path d="M5 4L19 20" />
                </svg>
              </button>
            </div>
          </label>
          <label v-if="protocolHasHysteria" class="form-field">
            <span>监听端口</span>
            <input v-model.number="nodeForm.listen_port" type="number" min="1" />
          </label>
          <div v-if="protocolHasHysteria" class="form-field">
            <span>证书模式</span>
            <NodeRadioGroup v-model="nodeForm.tls_mode" label="证书模式" :options="[{value: 'self_signed', label: '自签证书'}, {value: 'acme', label: 'ACME'}]" />
          </div>
          <div class="form-field">
            <span>运维模式</span>
            <NodeRadioGroup v-model="nodeForm.manage_mode" label="运维模式" :options="[{value: 'agent', label: 'Agent'}, {value: 'ssh', label: 'SSH'}]" />
          </div>
          <div class="form-field"><span>Agent 状态</span><div class="node-agent-switch"><strong>启用 Agent</strong><ToggleSwitch v-model="nodeForm.agent_enabled" label="启用 Agent" :disabled="nodeForm.manage_mode !== 'agent'" /></div></div>
          <label v-if="protocolHasHysteria" class="form-field">
            <span>域名</span>
            <input v-model="nodeForm.domain" type="text" placeholder="hy2.example.com" />
          </label>
          <label class="form-field" v-if="protocolHasHysteria && nodeForm.tls_mode === 'acme'">
            <span>ACME 邮箱</span>
            <input v-model="nodeForm.acme_email" type="email" placeholder="admin@example.com" />
          </label>
        </div>

        <div v-if="protocolHasVless" class="advanced-panel">
          <div class="section-head">
            <div>
              <p class="eyebrow">VLESS + REALITY</p>
              <h3>REALITY 参数</h3>
            </div>
          </div>
          <div class="form-grid two-up-grid modal-form-grid">
            <label class="form-field">
              <span>VLESS 监听端口</span>
              <input v-model.number="nodeForm.vless_listen_port" type="number" min="1" />
            </label>
            <label class="form-field">
              <span>Xray 服务名</span>
              <input v-model="nodeForm.vless_service_name" type="text" placeholder="xray" />
            </label>
            <label class="form-field">
              <span>Xray 配置路径</span>
              <input v-model="nodeForm.vless_config_path" type="text" />
            </label>
            <label class="form-field">
              <span>Xray API 监听</span>
              <input v-model="nodeForm.vless_api_listen" type="text" placeholder="127.0.0.1:10085" />
            </label>
            <label class="form-field">
              <span>回落目标 dest</span>
              <input v-model="nodeForm.reality_dest" type="text" placeholder="www.microsoft.com:443" />
            </label>
            <label class="form-field">
              <span>伪装域名 serverNames</span>
              <input v-model="nodeForm.reality_server_names" type="text" placeholder="www.microsoft.com" />
            </label>
            <label class="form-field">
              <span>ShortID（留空自动生成）</span>
              <input v-model="nodeForm.reality_short_ids" type="text" placeholder="自动生成" />
            </label>
            <label class="form-field">
              <span>客户端指纹</span>
              <input v-model="nodeForm.reality_fingerprint" type="text" placeholder="chrome" />
            </label>
            <label class="form-field">
              <span>Flow</span>
              <input v-model="nodeForm.reality_flow" type="text" placeholder="xtls-rprx-vision" />
            </label>
            <label class="form-field">
              <span>xver</span>
              <input v-model.number="nodeForm.reality_xver" type="number" min="0" max="2" />
            </label>
            <label class="form-field password-field">
              <span>REALITY 私钥</span>
              <div class="password-control">
                <input
                  v-model="nodeForm.reality_private_key"
                  class="password-input"
                  :type="isPasswordVisible('nodeRealityPrivateKey') ? 'text' : 'password'"
                  :placeholder="nodeSecretSaved('reality_private_key') ? '••••••••' : '留空则自动生成'"
                />
                <button
                  class="password-toggle"
                  :class="{ active: isPasswordVisible('nodeRealityPrivateKey') }"
                  type="button"
                  :aria-label="isPasswordVisible('nodeRealityPrivateKey') ? '隐藏私钥' : '显示私钥'"
                  :title="isPasswordVisible('nodeRealityPrivateKey') ? '隐藏私钥' : '显示私钥'"
                  @click="togglePasswordVisibility('nodeRealityPrivateKey')"
                >
                  <svg v-if="isPasswordVisible('nodeRealityPrivateKey')" viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                  </svg>
                  <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                    <path d="M5 4L19 20" />
                  </svg>
                </button>
              </div>
            </label>
            <label class="form-field">
              <span>公钥（保存后自动推导）</span>
              <input :value="nodeForm.reality_public_key" readonly placeholder="保存后自动生成" />
            </label>
            <div class="form-field">
              <span>密钥与目标探测</span>
              <div class="hero-actions">
                <button class="secondary" type="button" :disabled="realityKeyBusy" @click="handleGenerateRealityKeyPair">
                  {{ realityKeyBusy ? '生成中…' : '一键生成密钥' }}
                </button>
                <button class="secondary" type="button" :disabled="realityProbeBusy" @click="handleProbeReality">
                  {{ realityProbeBusy ? '探测中…' : '探测 TLS1.3 + H2' }}
                </button>
              </div>
              <small v-if="realityProbeResult" class="form-hint">
                {{ realityProbeResult.message }}（{{ realityProbeResult.tls_version }} / {{ realityProbeResult.rtt_ms }}ms）
              </small>
            </div>
          </div>
        </div>

        <div v-if="protocolHasHysteria" class="node-feature-switches">
          <NodeObfsSettings v-model:enabled="nodeForm.obfs_enabled" v-model:password="nodeForm.obfs_password" :saved="nodeSecretSaved('obfs_password')" @reveal="revealNodeObfs" />
          <NodeLossCompensation v-model="nodeForm.disable_loss_compensation" />
          <NodePortHopSettings
            v-model:enabled="nodeForm.port_hop_enabled"
            v-model:port-range="nodeForm.port_hop_range"
            v-model:interval-seconds="nodeForm.port_hop_interval_seconds"
          />
        </div>

        <div class="advanced-toggle-wrap">
          <button class="secondary advanced-toggle-button" :disabled="busyAction === 'node-save'" @click="showNodeAdvancedOptions = !showNodeAdvancedOptions">
            {{ showNodeAdvancedOptions ? '收起高级选项' : '展开高级选项' }}
          </button>
        </div>

        <div v-if="showNodeAdvancedOptions" class="advanced-panel">
          <div class="section-head">
            <div>
              <p class="eyebrow">高级选项</p>
              <h3>完整节点配置</h3>
            </div>
          </div>

          <div class="form-grid two-up-grid modal-form-grid advanced-form-grid">
            <template v-if="protocolHasHysteria">
            <label class="form-field">
              <span>服务名称</span>
              <input v-model="nodeForm.service_name" type="text" placeholder="hysteria-server" />
            </label>
            <label class="form-field">
              <span>配置路径</span>
              <input v-model="nodeForm.config_path" type="text" placeholder="/etc/hysteria/config.yaml" />
            </label>
            <label class="form-field wide-field">
              <span>安装脚本</span>
              <input v-model="nodeForm.install_script" type="text" />
            </label>
            <label class="form-field">
              <span>统计监听</span>
              <input v-model="nodeForm.traffic_stats_listen" type="text" placeholder="127.0.0.1:9999" />
            </label>
            <label class="form-field password-field">
              <span>统计密钥</span>
              <div class="password-control">
                <input
                  v-model="nodeForm.traffic_stats_secret"
                  class="password-input"
                  :type="isPasswordVisible('nodeTrafficSecret') ? 'text' : 'password'"
                  :placeholder="nodeSecretSaved('traffic_stats_secret') ? '••••••••' : '留空则沿用旧值'"
                />
                <button
                  class="password-toggle"
                  :class="{ active: isPasswordVisible('nodeTrafficSecret') }"
                  type="button"
                  :aria-label="isPasswordVisible('nodeTrafficSecret') ? '隐藏密码' : '显示密码'"
                  :title="isPasswordVisible('nodeTrafficSecret') ? '隐藏密码' : '显示密码'"
                  @click="togglePasswordVisibility('nodeTrafficSecret')"
                >
                  <svg v-if="isPasswordVisible('nodeTrafficSecret')" viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                  </svg>
                  <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                    <circle cx="12" cy="12" r="2.6" />
                    <path d="M5 4L19 20" />
                  </svg>
                </button>
              </div>
            </label>
            <label class="form-field" v-if="nodeForm.tls_mode === 'self_signed'">
              <span>证书路径</span>
              <input v-model="nodeForm.tls_cert_path" type="text" placeholder="/etc/hysteria/server.crt" />
            </label>
            <label class="form-field" v-if="nodeForm.tls_mode === 'self_signed'">
              <span>TLS 私钥路径</span>
              <input v-model="nodeForm.tls_key_path" type="text" placeholder="/etc/hysteria/server.key" />
            </label>
            <label class="form-field">
              <span>伪装模式</span>
              <select v-model="nodeForm.masquerade_type">
                <option value="proxy">反向代理（proxy）</option>
                <option value="string">静态响应（string，零回源）</option>
              </select>
            </label>
            <label v-if="nodeForm.masquerade_type !== 'string'" class="form-field">
              <span>Masquerade URL</span>
              <input v-model="nodeForm.masquerade_url" type="text" placeholder="https://www.cloudflare.com" />
            </label>
            <label class="form-field">
              <span>上行带宽 Mbps</span>
              <input v-model.number="nodeForm.bandwidth_up_mbps" type="number" min="1" />
            </label>
            <label class="form-field">
              <span>下行带宽 Mbps</span>
              <input v-model.number="nodeForm.bandwidth_down_mbps" type="number" min="1" />
            </label>
            </template>
            <template v-if="nodeForm.manage_mode === 'agent'">
              <label class="form-field">
                <span>上报频率秒</span>
                <input v-model.number="nodeForm.agent_report_interval_seconds" type="number" min="1" />
              </label>
              <label class="form-field">
                <span>拉任务频率秒</span>
                <input v-model.number="nodeForm.agent_task_poll_interval_seconds" type="number" min="1" />
              </label>
              <label class="form-field">
                <span>进程守护轮询秒</span>
                <input v-model.number="nodeForm.watchdog_interval_seconds" type="number" min="5" max="3600" />
              </label>
            </template>
            <label v-if="protocolHasHysteria" class="form-field">
              <span>UDP 缓冲区</span>
              <select v-model.number="nodeForm.udp_buffer_mb">
                <option :value="0">系统默认</option>
                <option :value="8">8 MB（≤256MB 内存）</option>
                <option :value="16">16 MB（512MB+ 内存）</option>
                <option :value="32">32 MB（≥2GB 内存）</option>
                <option :value="64">64 MB（≥4GB 内存）</option>
              </select>
            </label>
            <template v-if="nodeForm.manage_mode === 'agent'">
              <label class="form-field wide-field">
                <span>Agent 二进制路径</span>
                <input v-model="nodeForm.agent_install_path" type="text" placeholder="/usr/local/bin/prismmx-agent" />
              </label>
              <label class="form-field wide-field">
                <span>Agent 配置路径</span>
                <input v-model="nodeForm.agent_config_path" type="text" placeholder="/etc/prismmx-agent.json" />
              </label>
              <label class="form-field">
                <span>Agent 服务名</span>
                <input v-model="nodeForm.agent_service_name" type="text" placeholder="prismmx-agent" />
              </label>
            </template>
          </div>
        </div>
      </section>
    </div>

    <div v-if="showUserModal" class="modal-overlay">
      <section class="modal-card">
        <div class="section-head section-head-wrap">
          <div>
            <p class="eyebrow">用户编辑</p>
            <h3>{{ userModalTitle }}</h3>
          </div>
          <div class="hero-actions">
            <button class="secondary" :disabled="busyAction === 'user-save' || busyAction === 'user-create'" @click="resetUserEditor">清空表单</button>
            <button class="secondary" :disabled="busyAction === 'user-save' || busyAction === 'user-create'" @click="closeUserModal">关闭</button>
            <button class="primary" :disabled="busyAction === 'user-save' || busyAction === 'user-create'" @click="handleSubmitUser">
              {{ editingUserId ? '保存修改' : '创建用户' }}
            </button>
          </div>
        </div>

        <div class="form-grid two-up-grid modal-form-grid">
          <label class="form-field">
            <span>用户名</span>
            <input v-model="userForm.username" type="text" placeholder="client-001" />
          </label>
          <label class="form-field">
            <span>认证密码</span>
            <input v-model="userForm.auth_password" type="text" placeholder="分发给客户端的密码" />
          </label>
          <label class="form-field">
            <span>状态</span>
            <select v-model="userForm.status">
              <option value="active">正常</option>
              <option value="suspended">停用</option>
            </select>
          </label>
          <label class="form-field">
            <span>限速 Mbps</span>
            <input v-model.number="userForm.speed_limit_mbps" type="number" min="0" />
          </label>
          <label class="form-field">
            <span>总配额 GB</span>
            <input v-model.number="userForm.quota_gb" type="number" min="0" />
          </label>
          <label class="form-field">
            <span>已用流量 GB</span>
            <input v-model.number="userForm.used_gb" type="number" min="0" step="0.01" />
          </label>
          <label class="form-field wide-field">
            <span>到期时间</span>
            <input v-model="userForm.expires_at" type="datetime-local" />
          </label>
        </div>
      </section>
    </div>

    <div v-if="showAdminModal" class="modal-overlay">
      <section class="modal-card">
        <div class="section-head section-head-wrap">
          <div>
            <p class="eyebrow">管理员编辑</p>
            <h3>{{ adminModalTitle }}</h3>
          </div>
          <div class="hero-actions">
            <button class="secondary" :disabled="busyAction === 'admin-save' || busyAction === 'admin-create'" @click="closeAdminModal">关闭</button>
            <button class="primary" :disabled="busyAction === 'admin-save' || busyAction === 'admin-create'" @click="handleSubmitAdmin">
              {{ editingAdminId ? '保存管理员' : '创建管理员' }}
            </button>
          </div>
        </div>

        <div class="form-grid two-up-grid modal-form-grid">
          <label class="form-field">
            <span>用户名</span>
            <input
              v-model="adminForm.username"
              type="text"
              inputmode="text"
              pattern="[A-Za-z0-9]+"
              title="用户名仅支持英文和数字"
              @input="handleAdminUsernameInput"
            />
          </label>
          <label class="form-field">
            <span>显示名称</span>
            <input v-model="adminForm.display_name" type="text" />
          </label>
          <label class="form-field">
            <span>角色</span>
            <select v-model="adminForm.role">
              <option value="super_admin">超级管理员</option>
              <option value="operator">运维管理员</option>
              <option value="auditor">审计员</option>
              <option value="viewer">只读成员</option>
            </select>
          </label>
          <label class="form-field">
            <span>状态</span>
            <select v-model="adminForm.status">
              <option value="active">启用</option>
              <option value="disabled">停用</option>
            </select>
          </label>
          <label class="form-field wide-field password-field">
            <span>{{ editingAdminId ? '新密码（留空则不修改）' : '登录密码' }}</span>
            <div class="password-control">
              <input v-model="adminForm.password" class="password-input" :type="isPasswordVisible('admin') ? 'text' : 'password'" />
              <button
                class="password-toggle"
                :class="{ active: isPasswordVisible('admin') }"
                type="button"
                :aria-label="isPasswordVisible('admin') ? '隐藏密码' : '显示密码'"
                :title="isPasswordVisible('admin') ? '隐藏密码' : '显示密码'"
                @click="togglePasswordVisibility('admin')"
              >
                <svg v-if="isPasswordVisible('admin')" viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                </svg>
                <svg v-else viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M2 12C4.8 7.8 8.2 5.7 12 5.7C15.8 5.7 19.2 7.8 22 12C19.2 16.2 15.8 18.3 12 18.3C8.2 18.3 4.8 16.2 2 12Z" />
                  <circle cx="12" cy="12" r="2.6" />
                  <path d="M5 4L19 20" />
                </svg>
              </button>
            </div>
          </label>
        </div>
      </section>
    </div>

    <VersionUpdateDialog
      v-if="upgradeTargetVersion"
      :current-version="appVersion"
      :latest-version="upgradeTargetVersion"
      :upgrading="versionUpgrading"
      :complete="versionUpgradeComplete"
      :error="versionUpgradeError"
      @close="closeVersionDialog"
      @upgrade="performUpgrade"
    />

    <div v-if="showUserDeleteModal" class="modal-overlay">
      <section class="modal-card confirm-modal-card">
        <div class="confirm-modal-body">
          <p class="entity-copy">是否删除用户：{{ pendingDeleteUser?.username || '-' }}</p>
        </div>

        <div class="card-actions confirm-modal-actions">
          <button class="secondary" :disabled="busyAction === 'user-delete'" @click="closeUserDeleteModal">取消</button>
          <button class="secondary danger-button" :disabled="busyAction === 'user-delete'" @click="confirmDeleteUser">{{ busyAction === 'user-delete' ? '确认中...' : '确认' }}</button>
        </div>
      </section>
    </div>

    <div v-if="showNodeDeleteModal" class="modal-overlay">
      <section class="modal-card confirm-modal-card">
        <div class="confirm-modal-body">
          <p class="entity-copy">{{ pendingDeleteNodeMessage }}</p>
        </div>

        <div class="card-actions confirm-modal-actions">
          <button class="secondary" :disabled="busyAction === 'node-delete'" @click="closeNodeDeleteModal">取消</button>
          <button class="secondary danger-button" :disabled="busyAction === 'node-delete'" @click="confirmDeleteNode">{{ busyAction === 'node-delete' ? '确认中...' : '确认' }}</button>
        </div>
      </section>
    </div>

    <div v-if="showAdminDeleteModal" class="modal-overlay">
      <section class="modal-card confirm-modal-card">
        <div class="confirm-modal-body">
          <p class="entity-copy">是否删除管理员：{{ pendingDeleteAdmin?.username || '-' }}</p>
        </div>

        <div class="card-actions confirm-modal-actions">
          <button class="secondary" :disabled="busyAction === 'admin-delete'" @click="closeAdminDeleteModal">取消</button>
          <button class="secondary danger-button" :disabled="busyAction === 'admin-delete'" @click="confirmDeleteAdmin">{{ busyAction === 'admin-delete' ? '确认中...' : '确认' }}</button>
        </div>
      </section>
    </div>

    <div v-if="showSubscriptionModal" class="modal-overlay">
      <section class="modal-card qr-modal-card">
        <div class="section-head section-head-wrap">
          <div>
            <p class="eyebrow">订阅信息</p>
            <h3>{{ qrModalTitle }}</h3>
          </div>
          <div class="hero-actions">
            <button class="secondary" @click="copySubscriptionLink">复制链接</button>
            <button class="secondary" @click="closeSubscriptionModal">关闭</button>
          </div>
        </div>

        <div class="qr-modal-body">
          <img class="qr-image" :src="buildQrCodeUrl(qrModalValue)" alt="订阅二维码" />
          <textarea class="config-editor qr-link-box" :value="qrModalValue" readonly spellcheck="false"></textarea>
          <div v-if="subscriptionInfo" class="hero-actions" style="flex-wrap: wrap; justify-content: flex-start; width: 100%;">
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.clash_url, 'Clash 完整订阅')">Clash 完整订阅</button>
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.clash_minimal_url, 'Clash 纯节点订阅')">Clash 纯节点</button>
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.rule_providers?.proxy, '代理规则集')">规则集: 代理</button>
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.rule_providers?.direct, '直连规则集')">规则集: 直连</button>
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.rule_providers?.reject, '拦截规则集')">规则集: 拦截</button>
            <button class="secondary compact-button" @click="copyTextValue(subscriptionInfo.rule_provider_snippet, '规则集配置片段')">复制规则集片段</button>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.node-feature-switches{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));align-items:start;gap:12px;margin:18px 0}.node-feature-switches :deep(.obfs-settings){padding:12px 14px}.node-feature-switches :deep(.obfs-settings-head){gap:10px}.node-feature-switches :deep(.obfs-settings-icon){width:34px;height:34px}.node-feature-switches :deep(.obfs-settings-copy){min-width:0}.node-feature-switches :deep(.obfs-password-row){margin:12px 0 0}@media(max-width:720px){.node-feature-switches{grid-template-columns:1fr}}@media(max-width:480px){.node-feature-switches{gap:8px}.node-feature-switches :deep(.obfs-settings){padding:12px 10px}.node-feature-switches :deep(.obfs-settings-icon){display:none}.node-feature-switches :deep(.obfs-settings-copy strong){font-size:12px}}
.node-editor{width:min(860px,100%);background:#101a2b}.node-editor .form-field input,.node-editor .form-field select{height:44px;border-radius:11px}.node-agent-switch{height:44px;display:flex;align-items:center;justify-content:space-between;padding:0 14px;border:1px solid var(--panel-border);border-radius:11px;background:var(--panel-bg-soft)}.node-agent-switch strong{font-size:13px;font-weight:500}.node-editor .modal-form-grid{gap:18px 22px}.node-editor .advanced-toggle-button{border-radius:11px}.node-editor .node-feature-switches{margin:20px 0}

.node-editor .form-field>span{font-size:12px;font-weight:500;color:var(--text-muted)}.node-editor .form-field input:not([type=radio]),.node-editor .form-field select{height:44px;box-sizing:border-box;padding:0 14px;border:1px solid var(--panel-border);border-radius:11px;background:var(--panel-bg-soft);color:var(--text-main);font-size:13px;transition:border-color .15s,box-shadow .15s}.node-editor .form-field input::placeholder{color:var(--text-muted);opacity:.65}.node-editor .form-field input:focus{outline:none;border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}.node-editor .password-control{border:0;background:transparent}.node-editor .password-control .password-input{padding-right:44px}.node-editor .password-toggle{right:10px}.node-editor .node-feature-switches :deep(.obfs-settings){border-radius:11px;background:var(--panel-bg-soft)}.node-editor .node-feature-switches :deep(.obfs-settings-icon){border-radius:9px}.node-agent-switch{background:var(--panel-bg-soft)}

.node-editor{scrollbar-width:none}.node-editor::-webkit-scrollbar{display:none}

.node-editor .key-upload-panel{background:transparent;border:0;padding:0}.node-editor .key-upload-summary,.node-editor .key-upload-summary-ready{min-height:44px;box-sizing:border-box;background:var(--panel-bg-soft);border:1px solid var(--panel-border);border-radius:11px;padding:6px 10px;box-shadow:none}.node-editor .key-upload-name{font-size:13px;color:var(--text-main);margin:0}.node-editor .key-upload-trigger{background:transparent;border:1px solid var(--panel-border);border-radius:8px;font-size:12px;padding:5px 10px}
</style>
