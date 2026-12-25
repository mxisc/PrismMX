package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"prismmx/internal/nodemonitor"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const agentVersion = "0.1.16"
const logDir = "/var/log/prismmx-agent"
const agentLogPath = logDir + "/agent.log"
const hysteriaLogPath = logDir + "/hysteria.log"
const hysteriaLogrotatePath = "/etc/logrotate.d/prismmx-agent"
const agentGzipMinBytes = 512
const defaultReportIntervalSeconds = 10
const taskLongPollWaitSeconds = 20

var agentLogWriter io.Writer = os.Stderr
const logSourceAgent = "agent"
const logSourceService = "service"
const logSourceXray = "xray"
const heartbeatFailureGraceMultiplier = 3
const defaultLocalAuthListen = "127.0.0.1:18081"
const defaultLocalAuthStatePath = "/var/lib/prismmx-agent/local-auth.json"

var errNodeDeleted = errors.New("node deleted by panel")

type config struct {
	WatchdogIntervalSeconds int                 `json:"watchdog_interval_seconds"`
	UDPBufferMB             int                 `json:"udp_buffer_mb"`
	PortHop                 portHopConfig       `json:"port_hop"`
	CPUProtection           cpuProtectionConfig `json:"cpu_protection"`
	NodeID                  int                 `json:"node_id"`
	AgentID                 string              `json:"agent_id"`
	AgentSecret             string              `json:"agent_secret"`
	PanelAPIBaseURL         string              `json:"panel_api_base_url"`
	ServiceName             string              `json:"service_name"`
	ConfigPath              string              `json:"config_path"`
	TrafficStatsListen      string              `json:"traffic_stats_listen"`
	TrafficStatsSecret      string              `json:"traffic_stats_secret"`
	LocalAuthListen         string              `json:"local_auth_listen"`
	LocalAuthStatePath      string              `json:"local_auth_state_path"`
	ReportIntervalSeconds   int                 `json:"report_interval_seconds"`
	TaskPollIntervalSeconds int                 `json:"task_poll_interval_seconds"`
	AgentServiceName        string              `json:"agent_service_name"`
	AgentConfigPath         string              `json:"-"`
	AgentInstallPath        string              `json:"-"`
	ProtocolMode            string              `json:"protocol_mode"`
	XrayServiceName         string              `json:"vless_service_name"`
	XrayConfigPath          string              `json:"vless_config_path"`
	XrayAPIListen           string              `json:"vless_api_listen"`
	XrayListenPort          int                 `json:"vless_listen_port"`
}

type localAuthUser struct {
	Username     string `json:"username"`
	Credential   string `json:"credential"`
	Status       string `json:"status"`
	QuotaGB      int64  `json:"quota_gb"`
	UsedGB       int64  `json:"used_gb"`
	ExpiresAt    string `json:"expires_at"`
	Subscribable bool   `json:"subscribable"`
}

type localAuthState struct {
	Users []localAuthUser `json:"users"`
}

type apiEnvelope[T any] struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type registerPayload struct {
	NodeID       int      `json:"node_id"`
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities"`
}

type heartbeatPayload struct {
	SystemMetrics               *nodemonitor.Metrics      `json:"system_metrics,omitempty"`
	MetricsBatch                []nodemonitor.Metrics     `json:"metrics_batch,omitempty"`
	CPUProtection               cpuProtectionConfig       `json:"cpu_protection"`
	NodeID                      int                       `json:"node_id"`
	Version                     string                    `json:"version"`
	Target                      string                    `json:"target"`
	ServiceStatus               string                    `json:"service_status"`
	ServiceMessageBase64        string                    `json:"service_message_base64,omitempty"`
	ServiceMessageUnchanged     bool                      `json:"service_message_unchanged,omitempty"`
	XRayServiceStatus           string                    `json:"xray_service_status,omitempty"`
	XRayServiceMessageBase64    string                    `json:"xray_service_message_base64,omitempty"`
	XRayServiceMessageUnchanged bool                      `json:"xray_service_message_unchanged,omitempty"`
	TotalRX                     uint64                    `json:"total_rx"`
	TotalTX                     uint64                    `json:"total_tx"`
	UserCount                   int                       `json:"user_count"`
	OnlineCount                 int                       `json:"online_count"`
	UserTraffic                 map[string]trafficCounter `json:"user_traffic"`
	ConfigVersion               string                    `json:"config_version,omitempty"`
}

type runtimeSyncConfig struct {
	ProtocolMode     string `json:"protocol_mode"`
	VlessListenPort  int    `json:"vless_listen_port"`
	VlessServiceName string `json:"vless_service_name"`
	VlessConfigPath  string `json:"vless_config_path"`
	VlessAPIListen   string `json:"vless_api_listen"`
}

type heartbeatResponse struct {
	CPUProtection             *cpuProtectionConfig `json:"cpu_protection,omitempty"`
	ReportIntervalSeconds     *int                 `json:"report_interval_seconds,omitempty"`
	FastReportIntervalSeconds int                  `json:"fast_report_interval_seconds,omitempty"`
	FastReportDurationSeconds int                  `json:"fast_report_duration_seconds,omitempty"`
	WatchdogIntervalSeconds   *int                 `json:"watchdog_interval_seconds,omitempty"`
	UDPBufferMB               *int                 `json:"udp_buffer_mb,omitempty"`
	PortHop                   *portHopConfig       `json:"port_hop,omitempty"`
	Runtime                   *runtimeSyncConfig   `json:"runtime,omitempty"`
	ConfigVersion             string               `json:"config_version,omitempty"`
	Ok                        bool                 `json:"ok"`
	PanelAPIBaseURL           string               `json:"panel_api_base_url,omitempty"`
	Upgrade                   *agentUpgradeInfo    `json:"upgrade"`
}

type agentUpgradeInfo struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
}

type pullTaskResponse struct {
	Task                      *task `json:"task"`
	FastReportIntervalSeconds int   `json:"fast_report_interval_seconds,omitempty"`
	FastReportDurationSeconds int   `json:"fast_report_duration_seconds,omitempty"`
}

type task struct {
	ID      int                    `json:"id"`
	Opcode  int                    `json:"opcode"`
	Payload map[string]interface{} `json:"payload"`
}

func (t *task) UnmarshalJSON(data []byte) error {
	type rawTask struct {
		ID      int             `json:"id"`
		Opcode  int             `json:"opcode"`
		Payload json.RawMessage `json:"payload"`
	}

	var raw rawTask
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	t.ID = raw.ID
	t.Opcode = raw.Opcode
	t.Payload = map[string]interface{}{}

	trimmed := strings.TrimSpace(string(raw.Payload))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil
	}

	return json.Unmarshal(raw.Payload, &t.Payload)
}

type taskCompletePayload struct {
	Status             string `json:"status"`
	ExitCode           int    `json:"exit_code"`
	OutputBase64       string `json:"output_base64"`
	ResultBase64       string `json:"result_base64"`
	ErrorMessageBase64 string `json:"error_message_base64"`
}

type agent struct {
	diagnostics      diagnosticState
	serviceMu        sync.Mutex
	watchdogMu       sync.Mutex
	networkMu        sync.Mutex
	watchdogNotifyCh          chan struct{}
	heartbeatIntervalNotifyCh chan struct{}
	heartbeatWakeCh           chan struct{}
	monitorMu                 sync.RWMutex
	latestMetrics             *nodemonitor.Metrics
	pendingMetrics            []nodemonitor.Metrics
	cpuGuardCancel            context.CancelFunc
	cpuGuardDone              chan struct{}
	cfg                       config
	client                    *http.Client

	mu                        sync.Mutex
	registered                bool
	lastHeartbeatSuccess      time.Time
	heartbeatGuardActive      bool
	selfUninstalling          bool
	selfUpgrading             bool
	lastConfigVersion         string
	lastServiceMsgHash        string
	lastXrayMsgHash           string
	fastReportIntervalSeconds int
	fastReportUntil           time.Time

	authMu                 sync.RWMutex
	localAuthUsers         map[string]localAuthUser
	localAuthListenerAlive bool

	xrayStatsMu       sync.Mutex
	xrayStatsCache    map[string]interface{}
	xrayStatsCachedAt time.Time

	statusCacheMu      sync.Mutex
	serviceStatusCache map[string]cachedServiceStatus
	systemctlRunner    func(timeout time.Duration, name string, args ...string) (string, error)
}

const serviceStatusDetailTTL = 10 * time.Second

type cachedServiceStatus struct {
	activeState string
	hasErr      bool
	status      string
	message     string
	detailAt    time.Time
}

type heartbeatSummary struct {
	ServiceStatus      string
	ServiceMessage     string
	XRayServiceStatus  string
	XRayServiceMessage string
	TotalRX            uint64
	TotalTX            uint64
	UserCount          int
	OnlineCount        int
	UserTraffic        map[string]trafficCounter
}

type trafficCounter struct {
	RX int64 `json:"rx"`
	TX int64 `json:"tx"`
}

type commandResult struct {
	ExitCode int
	Output   string
	Data     interface{}
}

func main() {
	configPath := flag.String("config", "/etc/prismmx-agent.json", "agent config path")
	flag.Parse()

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fatal(err)
	}
	if err := setupFileLogging(); err != nil {
		fatal(err)
	}
	writeLog("info", "agent starting: version=%s", agentVersion)
	maybeMigrateLegacyAgentService(*configPath)

	a := &agent{
		cfg: cfg,
		client: &http.Client{
			Timeout: 15 * time.Second,
		},
		localAuthUsers: map[string]localAuthUser{},
	}

	if err := a.loadLocalAuthState(); err != nil {
		fatal(err)
	}
	if err := a.startLocalAuthServer(); err != nil {
		fatal(err)
	}
	if err := a.startCPUProtection(); err != nil {
		fatal(err)
	}
	if err := a.applyUDPBuffer(a.cfg.UDPBufferMB); err != nil {
		writeLog("warn", "initial UDP buffer apply skipped: %v", err)
	}
	if err := a.applyPortHop(a.cfg.PortHop); err != nil {
		writeLog("warn", "initial port hopping apply skipped: %v", err)
	}
	if err := a.run(); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	writeLog("error", "prismmx-agent: %v", err)
	os.Exit(1)
}

func maybeMigrateLegacyAgentService(configPath string) {
	if runtime.GOOS != "linux" {
		return
	}
	if strings.TrimSpace(configPath) != "/etc/mxinhy-agent.json" {
		return
	}
	execPath, err := os.Executable()
	if err != nil {
		return
	}
	resolvedExec := execPath
	if eval, err := filepath.EvalSymlinks(execPath); err == nil {
		resolvedExec = eval
	}
	if resolvedExec != "/usr/local/bin/mxinhy-agent" && execPath != "/usr/local/bin/mxinhy-agent" {
		return
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: systemd-run not found")
		return
	}

	const (
		newBinPath     = "/usr/local/bin/prismmx-agent"
		newConfigPath  = "/etc/prismmx-agent.json"
		newUnitPath    = "/etc/systemd/system/prismmx-agent.service"
		oldStatePath   = "/var/lib/mxinhy-agent/local-auth.json"
		newStatePath   = "/var/lib/prismmx-agent/local-auth.json"
		legacyLogDir   = "/var/log/mxinhy-agent"
	)

	binData, err := os.ReadFile(resolvedExec)
	if err != nil || len(binData) == 0 {
		writeLog("warn", "legacy agent auto-migration skipped: read binary failed: %v", err)
		return
	}
	if err := writeFileAtomic(newBinPath, binData, 0o755); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: write binary failed: %v", err)
		return
	}

	rawCfg, err := os.ReadFile(configPath)
	if err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: read config failed: %v", err)
		return
	}
	var cfgMap map[string]any
	if err := json.Unmarshal(rawCfg, &cfgMap); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: parse config failed: %v", err)
		return
	}
	cfgMap["agent_service_name"] = "prismmx-agent"
	cfgMap["agent_install_path"] = newBinPath
	cfgMap["agent_config_path"] = newConfigPath
	if curState, _ := cfgMap["local_auth_state_path"].(string); strings.TrimSpace(curState) == "" || strings.TrimSpace(curState) == oldStatePath {
		cfgMap["local_auth_state_path"] = newStatePath
	}
	updatedCfg, err := json.MarshalIndent(cfgMap, "", "  ")
	if err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: marshal config failed: %v", err)
		return
	}
	if err := writeFileAtomic(newConfigPath, updatedCfg, 0o600); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: write config failed: %v", err)
		return
	}

	if _, err := os.Stat(newStatePath); os.IsNotExist(err) {
		if stateData, readErr := os.ReadFile(oldStatePath); readErr == nil && len(stateData) > 0 {
			if mkErr := os.MkdirAll(filepath.Dir(newStatePath), 0o700); mkErr == nil {
				_ = writeFileAtomic(newStatePath, stateData, 0o600)
			}
		}
	}

	if err := os.MkdirAll(logDir, 0o755); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: create log dir failed: %v", err)
		return
	}

	unitContent := "[Unit]\n" +
		"Description=PrismMX Node Agent\n" +
		"After=network-online.target\n" +
		"Wants=network-online.target\n\n" +
		"[Service]\n" +
		"Type=simple\n" +
		"ExecStart=/bin/sh -c 'exec " + newBinPath + " -config " + newConfigPath + " >>" + agentLogPath + " 2>&1'\n" +
		"Restart=always\n" +
		"RestartSec=2\n" +
		"User=root\n" +
		"WorkingDirectory=/\n" +
		"LogsDirectory=prismmx-agent\n\n" +
		"[Install]\n" +
		"WantedBy=multi-user.target\n"
	if err := writeFileAtomic(newUnitPath, []byte(unitContent), 0o644); err != nil {
		writeLog("warn", "legacy agent auto-migration skipped: write unit failed: %v", err)
		return
	}

	for _, target := range []string{newBinPath, newConfigPath, newUnitPath} {
		info, statErr := os.Stat(target)
		if statErr != nil || info.Size() == 0 {
			writeLog("warn", "legacy agent auto-migration skipped: target invalid: %s", target)
			return
		}
	}

	_ = os.MkdirAll(legacyLogDir, 0o755)
	migrateScript := "sleep 1; systemctl daemon-reload; " +
		"systemctl disable --now mxinhy-agent 2>/dev/null || true; " +
		"if systemctl enable --now prismmx-agent && systemctl is-active --quiet prismmx-agent; then " +
		"rm -f /etc/systemd/system/mxinhy-agent.service /usr/local/bin/mxinhy-agent /etc/mxinhy-agent.json; " +
		"systemctl daemon-reload; " +
		"else systemctl enable --now mxinhy-agent 2>/dev/null || true; fi"
	cmd := exec.Command("systemd-run", "--unit=prismmx-agent-migrate", "--no-block", "/bin/sh", "-c", migrateScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		writeLog("warn", "legacy agent auto-migration launch failed: %v (%s)", err, strings.TrimSpace(string(out)))
		return
	}
	writeLog("info", "legacy agent auto-migration scheduled via prismmx-agent-migrate.service")
	time.Sleep(10 * time.Second)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmpPath := path + ".migrate.tmp"
	if err := os.WriteFile(tmpPath, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

func writeLog(level string, format string, args ...interface{}) {
	timestamp := time.Now().Format("2006-01-02 15:04:05")
	message := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s][%s] %s\n", timestamp, strings.ToLower(strings.TrimSpace(level)), message)
	_, _ = io.WriteString(agentLogWriter, line)
}

func setupFileLogging() error {
	writer, err := newRotatingLogFile(agentLogPath, agentLogMaxBytes)
	if err != nil {
		return err
	}
	agentLogWriter = writer
	return nil
}

func loadConfig(path string) (config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return config{}, err
	}

	var cfg config
	if err := json.Unmarshal(content, &cfg); err != nil {
		return config{}, err
	}

	if cfg.NodeID < 1 || cfg.AgentID == "" || cfg.AgentSecret == "" || cfg.PanelAPIBaseURL == "" {
		return config{}, errors.New("agent config is incomplete")
	}
	if cfg.ReportIntervalSeconds < 1 {
		cfg.ReportIntervalSeconds = defaultReportIntervalSeconds
	}
	if cfg.TaskPollIntervalSeconds < 1 {
		cfg.TaskPollIntervalSeconds = 1
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "hysteria-server"
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = "/etc/hysteria/config.yaml"
	}
	if cfg.AgentServiceName == "" {
		cfg.AgentServiceName = "prismmx-agent"
	}
	if cfg.LocalAuthListen == "" {
		cfg.LocalAuthListen = defaultLocalAuthListen
	}
	if cfg.LocalAuthStatePath == "" {
		cfg.LocalAuthStatePath = defaultLocalAuthStatePath
	}
	cfg.AgentConfigPath, err = filepath.Abs(path)
	if err != nil {
		return config{}, err
	}
	if executablePath, err := os.Executable(); err == nil {
		cfg.AgentInstallPath = executablePath
	}

	return cfg, nil
}

func (a *agent) heartbeatIntervalSignalChan() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.heartbeatIntervalNotifyCh == nil {
		a.heartbeatIntervalNotifyCh = make(chan struct{}, 1)
	}
	return a.heartbeatIntervalNotifyCh
}

func (a *agent) heartbeatWakeSignalChan() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.heartbeatWakeCh == nil {
		a.heartbeatWakeCh = make(chan struct{}, 1)
	}
	return a.heartbeatWakeCh
}

func (a *agent) getReportInterval() time.Duration {
	a.mu.Lock()
	seconds := a.cfg.ReportIntervalSeconds
	a.mu.Unlock()
	if seconds < 2 {
		seconds = defaultReportIntervalSeconds
	}
	return time.Duration(seconds) * time.Second
}

func (a *agent) effectiveReportInterval() time.Duration {
	a.mu.Lock()
	base := a.cfg.ReportIntervalSeconds
	fastSec := a.fastReportIntervalSeconds
	fastUntil := a.fastReportUntil
	a.mu.Unlock()
	if base < 2 {
		base = defaultReportIntervalSeconds
	}
	if fastSec >= 2 && fastSec < base && time.Now().Before(fastUntil) {
		return time.Duration(fastSec) * time.Second
	}
	return time.Duration(base) * time.Second
}

// applyFastReportLease adjusts the in-memory heartbeat cadence temporarily while an admin
// watches realtime user traffic, without modifying persisted config or offline grace windows.
func (a *agent) applyFastReportLease(intervalSeconds int, durationSeconds int, wakeImmediate bool) {
	now := time.Now()
	a.mu.Lock()
	wasFast := a.fastReportIntervalSeconds >= 2 && now.Before(a.fastReportUntil)
	prevInterval := a.fastReportIntervalSeconds
	var changed bool
	if intervalSeconds < 2 {
		if a.fastReportIntervalSeconds != 0 || !a.fastReportUntil.IsZero() {
			a.fastReportIntervalSeconds = 0
			a.fastReportUntil = time.Time{}
			changed = true
		}
	} else {
		if durationSeconds < 5 {
			durationSeconds = 30
		}
		if durationSeconds > 120 {
			durationSeconds = 120
		}
		a.fastReportIntervalSeconds = intervalSeconds
		a.fastReportUntil = now.Add(time.Duration(durationSeconds) * time.Second)
		if !wasFast || prevInterval != intervalSeconds {
			changed = true
		}
	}
	intervalCh := a.heartbeatIntervalNotifyCh
	wakeCh := a.heartbeatWakeCh
	a.mu.Unlock()

	if changed && intervalCh != nil {
		select {
		case intervalCh <- struct{}{}:
		default:
		}
	}
	if wakeImmediate && !wasFast && intervalSeconds >= 2 && wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
}

func (a *agent) updateReportInterval(nextSeconds int) error {
	if nextSeconds < 2 || nextSeconds > 3600 {
		return nil
	}
	a.mu.Lock()
	current := a.cfg.ReportIntervalSeconds
	a.mu.Unlock()
	if current == nextSeconds {
		return nil
	}
	if err := persistAgentConfigField(a.cfg.AgentConfigPath, "report_interval_seconds", nextSeconds); err != nil {
		return err
	}
	a.mu.Lock()
	a.cfg.ReportIntervalSeconds = nextSeconds
	ch := a.heartbeatIntervalNotifyCh
	a.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	writeLog("info", "heartbeat report interval synchronized from panel: %ds", nextSeconds)
	return nil
}

func (a *agent) run() error {
	monitorContext, stopMonitoring := context.WithCancel(context.Background())
	defer stopMonitoring()
	a.startMonitoring(monitorContext)
	go a.runServiceWatchdog(monitorContext)
	a.setLastHeartbeatSuccess(time.Now())
	if err := a.register(); err != nil {
		if errors.Is(err, errNodeDeleted) {
			a.scheduleSelfUninstall("panel marked node deleted")
			return nil
		}
		writeLog("warn", "initial register failed: %v", err)
	} else {
		a.markRegistered()
		writeLog("info", "agent registered: node_id=%d service=%s", a.cfg.NodeID, a.cfg.ServiceName)
	}
	if err := a.sendHeartbeat(); err != nil {
		if errors.Is(err, errNodeDeleted) {
			a.scheduleSelfUninstall("panel marked node deleted")
			return nil
		}
		writeLog("warn", "initial heartbeat failed: %v", err)
		a.handleHeartbeatFailure()
	} else {
		a.noteHeartbeatSuccess()
		writeLog("info", "initial heartbeat sent")
	}

	taskExitCh := make(chan struct{})
	go func() {
		defer close(taskExitCh)
		a.runTaskLoop(monitorContext)
	}()

	intervalNotifyCh := a.heartbeatIntervalSignalChan()
	wakeCh := a.heartbeatWakeSignalChan()
	activeInterval := a.effectiveReportInterval()
	heartbeatTicker := time.NewTicker(activeInterval)
	defer heartbeatTicker.Stop()

	runHeartbeatCycle := func() bool {
		if !a.isRegistered() {
			if err := a.register(); err != nil {
				if errors.Is(err, errNodeDeleted) {
					a.scheduleSelfUninstall("panel marked node deleted")
					return true
				}
				writeLog("warn", "register retry failed: %v", err)
			} else {
				a.markRegistered()
				writeLog("info", "agent register retry succeeded")
			}
		}
		if err := a.sendHeartbeat(); err != nil {
			if errors.Is(err, errNodeDeleted) {
				a.scheduleSelfUninstall("panel marked node deleted")
				return true
			}
			writeLog("warn", "heartbeat failed: %v", err)
			a.handleHeartbeatFailure()
		} else {
			a.noteHeartbeatSuccess()
		}
		return false
	}

	for {
		select {
		case <-taskExitCh:
			return nil
		case <-intervalNotifyCh:
			if next := a.effectiveReportInterval(); next != activeInterval {
				heartbeatTicker.Reset(next)
				activeInterval = next
			}
		case <-wakeCh:
			if runHeartbeatCycle() {
				return nil
			}
			next := a.effectiveReportInterval()
			heartbeatTicker.Reset(next)
			activeInterval = next
		case <-heartbeatTicker.C:
			if runHeartbeatCycle() {
				return nil
			}
			if next := a.effectiveReportInterval(); next != activeInterval {
				heartbeatTicker.Reset(next)
				activeInterval = next
			}
		}
	}
}

func (a *agent) runTaskLoop(ctx context.Context) {
	taskClient := &http.Client{
		Transport: a.client.Transport,
		Timeout:   (taskLongPollWaitSeconds + 15) * time.Second,
	}
	for {
		if ctx.Err() != nil {
			return
		}
		hadTask, err := a.processNextTaskLongPoll(ctx, taskClient)
		if err != nil {
			if errors.Is(err, errNodeDeleted) {
				a.scheduleSelfUninstall("panel marked node deleted")
				return
			}
			writeLog("error", "task processing failed: %v", err)
			backoff := a.cfg.TaskPollIntervalSeconds
			if backoff < 2 {
				backoff = 2
			}
			timer := time.NewTimer(time.Duration(backoff) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if !hadTask {
			timer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

func (a *agent) isRegistered() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.registered
}

func (a *agent) markRegistered() {
	a.mu.Lock()
	a.registered = true
	a.mu.Unlock()
}

func (a *agent) setLastHeartbeatSuccess(value time.Time) {
	a.mu.Lock()
	a.lastHeartbeatSuccess = value
	a.mu.Unlock()
}

func (a *agent) heartbeatDisableAfter() time.Duration {
	reportInterval := a.cfg.ReportIntervalSeconds
	if reportInterval < 1 {
		reportInterval = 2
	}
	return time.Duration(reportInterval*heartbeatFailureGraceMultiplier) * time.Second
}

func (a *agent) noteHeartbeatSuccess() {
	var shouldLog bool

	a.mu.Lock()
	a.lastHeartbeatSuccess = time.Now()
	shouldLog = a.heartbeatGuardActive
	a.heartbeatGuardActive = false
	a.mu.Unlock()

	if !shouldLog {
		return
	}
	writeLog("info", "heartbeat guard cleared; new connections are accepted again")
}

func (a *agent) handleHeartbeatFailure() {
	var shouldEngage bool
	now := time.Now()

	a.mu.Lock()
	if a.lastHeartbeatSuccess.IsZero() {
		a.lastHeartbeatSuccess = now
	}
	if !a.heartbeatGuardActive && now.Sub(a.lastHeartbeatSuccess) >= a.heartbeatDisableAfter() {
		a.heartbeatGuardActive = true
		shouldEngage = true
	}
	a.mu.Unlock()

	if !shouldEngage {
		return
	}
	writeLog("warn", "heartbeat guard engaged: new connections are rejected after %s without successful heartbeats", a.heartbeatDisableAfter().Round(time.Second))
}

func (a *agent) scheduleSelfUninstall(reason string) {
	a.mu.Lock()
	if a.selfUninstalling {
		a.mu.Unlock()
		return
	}
	a.selfUninstalling = true
	a.heartbeatGuardActive = true
	a.mu.Unlock()

	a.setLocalAuthState(localAuthState{Users: []localAuthUser{}})
	_ = os.Remove(a.cfg.LocalAuthStatePath)
	writeLog("warn", "self uninstall scheduled: %s", reason)

	command := fmt.Sprintf(
		`mkdir -p /var/log/prismmx-agent; (sleep 1; %s; rm -f %s; rm -f %s; systemctl stop %s 2>/dev/null || true; systemctl disable %s 2>/dev/null || true; rm -f %s; rm -rf %s; rm -f %s; systemctl daemon-reload 2>/dev/null || true; systemctl stop %s 2>/dev/null || true; systemctl disable %s 2>/dev/null || true; rm -f %s; rm -rf %s; rm -f %s; rm -f %s; systemctl daemon-reload 2>/dev/null || true) >/var/log/prismmx-agent/self-uninstall.log 2>&1 &`,
		buildPortHopCleanupScript(),
		shellQuote(udpBufferSysctlPath),
		shellQuote(hysteriaLogrotatePath),
		shellQuote(a.cfg.ServiceName),
		shellQuote(a.cfg.ServiceName),
		shellQuote(a.cfg.ConfigPath),
		shellQuote("/etc/systemd/system/"+a.cfg.ServiceName+".service.d"),
		shellQuote(a.cfg.LocalAuthStatePath),
		shellQuote(a.cfg.AgentServiceName),
		shellQuote(a.cfg.AgentServiceName),
		shellQuote("/etc/systemd/system/"+a.cfg.AgentServiceName+".service"),
		shellQuote("/etc/systemd/system/"+a.cfg.AgentServiceName+".service.d"),
		shellQuote(a.cfg.AgentConfigPath),
		shellQuote(a.cfg.AgentInstallPath),
	)
	_, _ = runCommand(command)
}

func (a *agent) applySelfUpgrade(upgrade agentUpgradeInfo) error {
	version := strings.TrimSpace(upgrade.Version)
	if version == "" || version == agentVersion {
		return nil
	}
	writeLog("info", "agent upgrade download started: current=%s target=%s", agentVersion, version)
	executablePath := strings.TrimSpace(a.cfg.AgentInstallPath)
	if executablePath == "" {
		return errors.New("agent executable path is empty")
	}
	// Binary downloads can take much longer than a control-plane request.
	downloadClient := &http.Client{Transport: a.client.Transport, Timeout: 5 * time.Minute}
	response, err := downloadClient.Get(strings.TrimSpace(upgrade.DownloadURL))
	if err != nil {
		return errors.New("upgrade download request failed")
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return fmt.Errorf("upgrade download returned HTTP %d", response.StatusCode)
	}
	tmpPath := executablePath + ".upgrade.tmp"
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, response.Body); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, executablePath); err != nil {
		return err
	}
	writeLog("info", "agent upgraded to %s; service restart scheduled", version)
	go func() {
		time.Sleep(500 * time.Millisecond)
		writeLog("info", "agent service restart started after upgrade to %s", version)
		if _, err := runCommand("systemctl restart " + shellQuote(a.cfg.AgentServiceName)); err != nil {
			writeLog("error", "agent service restart failed after upgrade to %s; the panel will retry", version)
			a.mu.Lock()
			a.selfUpgrading = false
			a.mu.Unlock()
		}
	}()
	return nil
}

func (a *agent) register() error {
	payload := registerPayload{
		NodeID:       a.cfg.NodeID,
		Version:      agentVersion,
		Capabilities: []string{"service", "logs", "traffic", "streams", "config", "kick_clients", "local_auth", "system_monitor", "xray"},
	}

	return a.postJSON("/agent/register", payload, nil)
}

func hashShortString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func (a *agent) sendHeartbeat() error {
	summary := a.collectHeartbeatSummary()
	batch := a.drainPendingMetrics()
	var singleMetrics *nodemonitor.Metrics
	if len(batch) == 0 {
		singleMetrics = a.monitoringSnapshot()
	}

	serviceMsgHash := hashShortString(summary.ServiceMessage)
	xrayMsgHash := hashShortString(summary.XRayServiceMessage)
	a.mu.Lock()
	serviceUnchanged := a.lastServiceMsgHash != "" && serviceMsgHash == a.lastServiceMsgHash
	xrayUnchanged := a.protocolHasVless() && a.lastXrayMsgHash != "" && xrayMsgHash == a.lastXrayMsgHash
	configVersion := a.lastConfigVersion
	a.mu.Unlock()

	payload := heartbeatPayload{
		SystemMetrics:               singleMetrics,
		MetricsBatch:                batch,
		CPUProtection:               a.cfg.CPUProtection,
		NodeID:                      a.cfg.NodeID,
		Version:                     agentVersion,
		Target:                      agentBinaryTarget(),
		ServiceStatus:               summary.ServiceStatus,
		ServiceMessageUnchanged:     serviceUnchanged,
		XRayServiceStatus:           summary.XRayServiceStatus,
		XRayServiceMessageUnchanged: xrayUnchanged,
		TotalRX:                     summary.TotalRX,
		TotalTX:                     summary.TotalTX,
		UserCount:                   summary.UserCount,
		OnlineCount:                 summary.OnlineCount,
		UserTraffic:                 summary.UserTraffic,
		ConfigVersion:               configVersion,
	}
	if !serviceUnchanged {
		payload.ServiceMessageBase64 = base64.StdEncoding.EncodeToString([]byte(summary.ServiceMessage))
	}
	if !xrayUnchanged && summary.XRayServiceMessage != "" {
		payload.XRayServiceMessageBase64 = base64.StdEncoding.EncodeToString([]byte(summary.XRayServiceMessage))
	}

	var response heartbeatResponse
	if err := a.postJSON("/agent/heartbeat", payload, &response); err != nil {
		a.requeuePendingMetrics(batch)
		return err
	}
	a.mu.Lock()
	a.lastServiceMsgHash = serviceMsgHash
	if a.protocolHasVless() && summary.XRayServiceMessage != "" {
		a.lastXrayMsgHash = xrayMsgHash
	}
	a.mu.Unlock()

	a.applyFastReportLease(response.FastReportIntervalSeconds, response.FastReportDurationSeconds, false)

	allSynced := true
	if response.PanelAPIBaseURL != "" {
		if err := a.updatePanelAPIBaseURL(response.PanelAPIBaseURL); err != nil {
			allSynced = false
			writeLog("warn", "panel API address synchronization skipped: %v", err)
		}
	}
	if response.Upgrade != nil && strings.TrimSpace(response.Upgrade.DownloadURL) != "" {
		a.scheduleSelfUpgrade(*response.Upgrade)
	}
	if response.ReportIntervalSeconds != nil {
		if err := a.updateReportInterval(*response.ReportIntervalSeconds); err != nil {
			allSynced = false
			writeLog("warn", "report interval synchronization skipped: %v", err)
		}
	}
	if response.WatchdogIntervalSeconds != nil {
		if err := a.updateWatchdogInterval(*response.WatchdogIntervalSeconds); err != nil {
			allSynced = false
			writeLog("warn", "watchdog interval synchronization skipped: %v", err)
		}
	}
	if response.UDPBufferMB != nil {
		if err := a.updateUDPBuffer(*response.UDPBufferMB); err != nil {
			allSynced = false
			writeLog("warn", "UDP buffer synchronization skipped: %v", err)
		}
	}
	if response.PortHop != nil {
		hopTarget := *response.PortHop
		if !a.protocolHasHysteria() {
			hopTarget.Enabled = false
			hopTarget.PortRange = ""
		}
		if err := a.updatePortHop(hopTarget); err != nil {
			allSynced = false
			writeLog("warn", "port hopping synchronization skipped: %v", err)
		}
	}
	if response.Runtime != nil {
		if err := a.updateRuntimeConfig(*response.Runtime); err != nil {
			allSynced = false
			writeLog("warn", "runtime configuration synchronization skipped: %v", err)
		}
	}
	if response.CPUProtection != nil {
		if err := a.updateCPUProtection(*response.CPUProtection); err != nil {
			return err
		}
	}
	if allSynced && response.ConfigVersion != "" {
		a.mu.Lock()
		a.lastConfigVersion = response.ConfigVersion
		a.mu.Unlock()
	}
	return nil
}

func (a *agent) updateRuntimeConfig(next runtimeSyncConfig) error {
	mode := strings.ToLower(strings.TrimSpace(next.ProtocolMode))
	if mode != "vless_reality" && mode != "dual" {
		mode = "hysteria2"
	}
	vlessService := defaultStringValue(next.VlessServiceName, defaultXrayServiceName)
	vlessConfig := defaultStringValue(next.VlessConfigPath, defaultXrayConfigPath)
	vlessAPI := defaultStringValue(next.VlessAPIListen, defaultXrayAPIListen)
	vlessPort := next.VlessListenPort
	if vlessPort < 1 || vlessPort > 65535 {
		vlessPort = 443
	}

	if strings.ToLower(strings.TrimSpace(a.cfg.ProtocolMode)) == mode &&
		a.xrayServiceName() == vlessService &&
		a.xrayConfigPath() == vlessConfig &&
		defaultStringValue(a.cfg.XrayAPIListen, defaultXrayAPIListen) == vlessAPI &&
		a.cfg.XrayListenPort == vlessPort {
		return nil
	}

	path := a.cfg.AgentConfigPath
	if filepath.IsAbs(path) {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		fields := map[string]any{
			"protocol_mode":      mode,
			"vless_listen_port":  vlessPort,
			"vless_service_name": vlessService,
			"vless_config_path":  vlessConfig,
			"vless_api_listen":   vlessAPI,
		}
		for k, v := range fields {
			encoded, err := json.Marshal(v)
			if err != nil {
				return err
			}
			payload[k] = encoded
		}
		updated, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		tmpPath := path + ".runtime.tmp"
		defer func() { _ = os.Remove(tmpPath) }()
		if err := os.WriteFile(tmpPath, updated, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			return err
		}
	}

	prevUnits := strings.Join(a.serviceUnits(), ",")
	a.cfg.ProtocolMode = mode
	a.cfg.XrayListenPort = vlessPort
	a.cfg.XrayServiceName = vlessService
	a.cfg.XrayConfigPath = vlessConfig
	a.cfg.XrayAPIListen = vlessAPI
	a.xrayStatsMu.Lock()
	a.xrayStatsCache = nil
	a.xrayStatsCachedAt = time.Time{}
	a.xrayStatsMu.Unlock()

	if prevUnits != strings.Join(a.serviceUnits(), ",") {
		if err := a.restartCPUProtection(); err != nil {
			writeLog("warn", "CPU protection reload after protocol change failed: %v", err)
		}
	}
	writeLog("info", "runtime configuration synchronized from panel: protocol=%s", mode)
	return nil
}

func (a *agent) scheduleSelfUpgrade(upgrade agentUpgradeInfo) {
	upgrade.Version = strings.TrimSpace(upgrade.Version)
	if upgrade.Version == "" || upgrade.Version == agentVersion {
		return
	}
	a.mu.Lock()
	if a.selfUpgrading || a.selfUninstalling {
		a.mu.Unlock()
		return
	}
	a.selfUpgrading = true
	a.mu.Unlock()
	writeLog("info", "agent upgrade requested: current=%s target=%s", agentVersion, upgrade.Version)
	go func() {
		if err := a.applySelfUpgrade(upgrade); err != nil {
			writeLog("warn", "agent upgrade to %s failed: %v; heartbeat and configuration synchronization continue", upgrade.Version, err)
			a.mu.Lock()
			a.selfUpgrading = false
			a.mu.Unlock()
		}
		// Successful replacement leaves this flag set until the scheduled restart.
	}()
}

func agentBinaryTarget() string {
	switch runtime.GOARCH {
	case "amd64":
		return "linux-amd64"
	case "arm64":
		return "linux-arm64"
	default:
		return ""
	}
}

func (a *agent) processNextTaskLongPoll(ctx context.Context, client *http.Client) (bool, error) {
	var response pullTaskResponse
	reqPayload := map[string]int{
		"node_id":      a.cfg.NodeID,
		"wait_seconds": taskLongPollWaitSeconds,
	}
	if err := a.postJSONWithClient(ctx, client, "/agent/tasks/pull", reqPayload, &response); err != nil {
		return false, err
	}
	if response.FastReportIntervalSeconds > 0 {
		a.applyFastReportLease(response.FastReportIntervalSeconds, response.FastReportDurationSeconds, true)
	}

	if response.Task == nil || response.Task.ID < 1 {
		return false, nil
	}

	result := a.executeTask(*response.Task)
	status := "done"
	errorMessage := ""
	if result.ExitCode != 0 {
		status = "error"
		errorMessage = result.Output
	}

	resultJSON, _ := json.Marshal(result.Data)
	completePayload := taskCompletePayload{
		Status:             status,
		ExitCode:           result.ExitCode,
		OutputBase64:       base64.StdEncoding.EncodeToString([]byte(result.Output)),
		ResultBase64:       base64.StdEncoding.EncodeToString(resultJSON),
		ErrorMessageBase64: base64.StdEncoding.EncodeToString([]byte(errorMessage)),
	}

	if err := a.postJSON(fmt.Sprintf("/agent/tasks/%d/complete", response.Task.ID), completePayload, nil); err != nil {
		return true, err
	}

	if response.Task.Opcode == 11 && result.ExitCode == 0 {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			_, _ = runCommand("systemctl restart " + shellQuote(a.cfg.AgentServiceName))
		}()
	}

	return true, nil
}

func (a *agent) executeTask(task task) commandResult {
	switch task.Opcode {
	case 1:
		return a.serviceAction("restart", true)
	case 2:
		return a.serviceAction("stop", false)
	case 3:
		return a.serviceAction("start", false)
	case 4:
		return a.serviceAction("status", false)
	case 5:
		lines := intFromPayload(task.Payload, "lines", 200)
		return a.fetchLogs(lines, stringFromPayload(task.Payload, "source", logSourceService))
	case 6:
		return a.fetchOnline()
	case 7:
		return a.fetchStreams()
	case 8:
		return a.fetchUserTraffic(task.Payload)
	case 9:
		return a.syncTrafficUsage(boolFromPayload(task.Payload, "clear", true))
	case 10:
		return a.writeConfig(task.Payload)
	case 11:
		return commandResult{ExitCode: 0, Output: "agent restart scheduled", Data: map[string]string{"message": "agent restart scheduled"}}
	case 12:
		return a.kickClients(task.Payload)
	case 13:
		return a.syncLocalAuth(task.Payload)
	case 15:
		return a.applyXrayConfig(task.Payload)
	case 16:
		return a.fetchXrayStats(task.Payload)
	case 17:
		return a.runScriptTask(task.Payload, "uninstall")
	default:
		return commandResult{ExitCode: 1, Output: "unsupported opcode", Data: map[string]string{"error": "unsupported opcode"}}
	}
}

func (a *agent) runScriptTask(payload map[string]interface{}, kind string) commandResult {
	script := strings.TrimSpace(stringFromPayload(payload, "script", ""))
	label := strings.TrimSpace(stringFromPayload(payload, "label", ""))
	if label == "" {
		label = "runtime"
	}
	if script == "" {
		return commandResult{ExitCode: 1, Output: "脚本内容为空，请回到面板重新下发任务", Data: map[string]string{"error": "empty script"}}
	}
	output, err := runCommandWithTimeout(script, 240*time.Second)
	exitCode := 0
	if err != nil {
		exitCode = exitCodeFromErr(err)
		if strings.TrimSpace(output) == "" {
			output = err.Error()
		}
	}
	writeLog("info", "runtime %s task finished: label=%s exit=%d", kind, label, exitCode)
	return commandResult{ExitCode: exitCode, Output: trimOutput(output), Data: map[string]interface{}{"label": label}}
}

func (a *agent) collectHeartbeatSummary() heartbeatSummary {
	var summary heartbeatSummary
	if a.protocolHasHysteria() {
		summary.ServiceStatus, summary.ServiceMessage = a.currentServiceStatus()
	}
	if a.protocolHasVless() {
		summary.XRayServiceStatus, summary.XRayServiceMessage = a.currentXrayStatus()
		if !a.protocolHasHysteria() {
			summary.ServiceStatus = summary.XRayServiceStatus
			summary.ServiceMessage = summary.XRayServiceMessage
		} else if summary.ServiceStatus == "running" && summary.XRayServiceStatus != "running" {
			summary.ServiceStatus = "degraded"
		}
	}

	trafficData, err := a.fetchTrafficPayload(false)
	if err != nil {
		return summary
	}

	var totalRX uint64
	var totalTX uint64
	userTraffic := make(map[string]trafficCounter, len(trafficData))
	for username, item := range trafficData {
		if stats, ok := item.(map[string]interface{}); ok {
			rx := numberFromAny(stats["rx"])
			tx := numberFromAny(stats["tx"])
			totalRX += uint64(rx)
			totalTX += uint64(tx)
			userTraffic[username] = trafficCounter{RX: rx, TX: tx}
		}
	}
	summary.TotalRX = totalRX
	summary.TotalTX = totalTX
	summary.UserCount = len(userTraffic)
	summary.UserTraffic = userTraffic

	if onlinePayload, onlineErr := a.fetchOnlinePayload(); onlineErr == nil {
		summary.OnlineCount = len(onlinePayload)
	}
	return summary
}

func (a *agent) runSystemctl(timeout time.Duration, args ...string) (string, error) {
	if a != nil && a.systemctlRunner != nil {
		return a.systemctlRunner(timeout, "systemctl", args...)
	}
	return runDirectCommandWithTimeout(timeout, "systemctl", args...)
}

func (a *agent) invalidateServiceStatusCache(units ...string) {
	if a == nil {
		return
	}
	a.statusCacheMu.Lock()
	defer a.statusCacheMu.Unlock()
	if a.serviceStatusCache == nil {
		return
	}
	if len(units) == 0 {
		clear(a.serviceStatusCache)
		return
	}
	for _, unit := range units {
		delete(a.serviceStatusCache, unit)
	}
}

func (a *agent) querySystemdStatus(unit string, forceRefresh bool) (string, string) {
	if !forceRefresh {
		a.statusCacheMu.Lock()
		cached, ok := a.serviceStatusCache[unit]
		a.statusCacheMu.Unlock()
		if ok && time.Since(cached.detailAt) < serviceStatusDetailTTL {
			return cached.status, cached.message
		}
	}

	statusOutput, err := a.runSystemctl(5*time.Second, "is-active", unit)
	hasErr := err != nil
	activeState := strings.TrimSpace(statusOutput)

	if !forceRefresh {
		a.statusCacheMu.Lock()
		cached, ok := a.serviceStatusCache[unit]
		a.statusCacheMu.Unlock()
		if ok && cached.hasErr == hasErr && cached.activeState == activeState && time.Since(cached.detailAt) < serviceStatusDetailTTL {
			return cached.status, cached.message
		}
	}

	var status, detail string
	if hasErr {
		detail, _ = a.runSystemctl(5*time.Second, "status", unit, "--no-pager", "--lines=20")
		status = "degraded"
	} else {
		detail, _ = a.runSystemctl(5*time.Second, "status", unit, "--no-pager", "--lines=10")
		switch activeState {
		case "active":
			status = "running"
		case "inactive", "failed":
			status = "stopped"
		default:
			status = "degraded"
		}
	}
	message := trimOutput(detail)

	a.statusCacheMu.Lock()
	if a.serviceStatusCache == nil {
		a.serviceStatusCache = make(map[string]cachedServiceStatus)
	}
	a.serviceStatusCache[unit] = cachedServiceStatus{
		activeState: activeState,
		hasErr:      hasErr,
		status:      status,
		message:     message,
		detailAt:    time.Now(),
	}
	a.statusCacheMu.Unlock()

	return status, message
}

func (a *agent) currentServiceStatus() (string, string) {
	status, message := a.querySystemdStatus(a.cfg.ServiceName, false)
	if a.isHeartbeatGuardActive() {
		message += "\n[local-auth-guard] panel heartbeat unavailable; new connections are temporarily rejected"
	}
	return status, message
}

func (a *agent) serviceAction(action string, refreshSummary bool) commandResult {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	// Persist operator intent before stopping; a failed stop must not enable recovery.
	if action == "stop" || action == "start" || action == "restart" {
		if err := a.setServiceStopped(action == "stop"); err != nil {
			return commandResult{ExitCode: 1, Output: "无法保存服务运行设置，请重试"}
		}
	}
	if a.protocolHasHysteria() {
		if err := a.ensureServiceFileLogging(); err != nil {
			return commandResult{ExitCode: 1, Output: err.Error()}
		}
	}

	allowed := map[string]bool{
		"start":   true,
		"stop":    true,
		"restart": true,
		"status":  true,
	}
	if !allowed[action] {
		return commandResult{ExitCode: 1, Output: "unsupported service action"}
	}

	exitCode := 0
	outputs := make([]string, 0, 2)
	for _, unit := range a.serviceUnits() {
		command := "systemctl " + action + " " + shellQuote(unit)
		if action == "status" {
			command = "systemctl status " + shellQuote(unit) + " --no-pager --lines=20"
		}
		output, err := runCommand(command)
		if err != nil {
			if exitCode == 0 {
				exitCode = exitCodeFromErr(err)
			}
			if strings.TrimSpace(output) == "" {
				output = err.Error()
			}
		}
		if trimmed := strings.TrimSpace(output); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}

	a.invalidateServiceStatusCache(a.serviceUnits()...)

	data := map[string]interface{}{}
	if refreshSummary {
		serviceStatus, serviceMessage := a.currentServiceStatus()
		data["service_status"] = serviceStatus
		data["service_message"] = serviceMessage
		if a.protocolHasVless() {
			xrayStatus, xrayMessage := a.currentXrayStatus()
			data["xray_service_status"] = xrayStatus
			data["xray_service_message"] = xrayMessage
		}
	}

	return commandResult{
		ExitCode: exitCode,
		Output:   trimOutput(strings.Join(outputs, "\n")),
		Data:     data,
	}
}

// serviceUnits lists the systemd units this node runs according to its protocol mode.
func (a *agent) serviceUnits() []string {
	units := make([]string, 0, 2)
	if a.protocolHasHysteria() {
		units = append(units, a.cfg.ServiceName)
	}
	if a.protocolHasVless() {
		units = append(units, a.xrayServiceName())
	}
	if len(units) == 0 {
		units = append(units, a.cfg.ServiceName)
	}
	return units
}

func (a *agent) fetchLogs(lines int, source string) commandResult {
	if lines < 10 {
		lines = 10
	}
	if lines > 500 {
		lines = 500
	}

	source = normalizeLogSource(source)
	if source == logSourceXray {
		return a.fetchXrayLogs(lines, source)
	}
	if source == logSourceService {
		if !a.protocolHasHysteria() && a.protocolHasVless() {
			return a.fetchXrayLogs(lines, source)
		}
		if a.protocolHasHysteria() && a.protocolHasVless() {
			return a.fetchDualServiceLogs(lines)
		}
	}
	logPath := agentLogPath
	if source == logSourceService {
		if err := a.ensureServiceFileLogging(); err != nil {
			return commandResult{ExitCode: 1, Output: err.Error()}
		}
		logPath = hysteriaLogPath
	}

	output, err := runCommand(fmt.Sprintf("tail -n %d %s", lines, shellQuote(logPath)))
	exitCode := 0
	if err != nil {
		exitCode = exitCodeFromErr(err)
		output = strings.TrimSpace(output)
		if output == "" {
			output = err.Error()
		}
	}

	return commandResult{
		ExitCode: exitCode,
		Output:   trimRecentOutput(output),
		Data: map[string]interface{}{
			"logs":   trimRecentOutput(output),
			"source": source,
		},
	}
}

func filterXrayJournalOutput(raw string, maxLines int) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	filtered := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.Contains(trimmed, "[api -> api]") {
			continue
		}
		filtered = append(filtered, line)
	}
	if maxLines > 0 && len(filtered) > maxLines {
		filtered = filtered[len(filtered)-maxLines:]
	}
	return strings.Join(filtered, "\n")
}

func (a *agent) fetchXrayLogs(lines int, source string) commandResult {
	fetchLines := lines * 10
	if fetchLines < 200 {
		fetchLines = 200
	}
	if fetchLines > 3000 {
		fetchLines = 3000
	}
	output, err := runCommand(fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>/dev/null", shellQuote(a.xrayServiceName()), fetchLines))
	exitCode := 0
	if err != nil {
		exitCode = exitCodeFromErr(err)
		if strings.TrimSpace(output) == "" {
			output = "无法读取 Xray 日志，请确认 xray 服务已安装并运行"
		}
	} else {
		output = filterXrayJournalOutput(output, lines)
		if strings.TrimSpace(output) == "" {
			output = "暂无代理运行日志（已自动过滤内部统计 API 轮询日志）"
		}
	}
	return commandResult{
		ExitCode: exitCode,
		Output:   trimRecentOutput(output),
		Data: map[string]interface{}{
			"logs":   trimRecentOutput(output),
			"source": source,
		},
	}
}

func (a *agent) fetchDualServiceLogs(lines int) commandResult {
	half := lines / 2
	if half < 10 {
		half = 10
	}
	xrayFetchLines := half * 10
	if xrayFetchLines < 200 {
		xrayFetchLines = 200
	}
	if xrayFetchLines > 2000 {
		xrayFetchLines = 2000
	}
	_ = a.ensureServiceFileLogging()
	hyOut, _ := runCommand(fmt.Sprintf("tail -n %d %s 2>/dev/null || echo 'Hysteria2 日志尚未生成'", half, shellQuote(hysteriaLogPath)))
	xrayOut, xrayErr := runCommand(fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>/dev/null", shellQuote(a.xrayServiceName()), xrayFetchLines))
	if xrayErr != nil {
		if strings.TrimSpace(xrayOut) == "" {
			xrayOut = "Xray 日志不可用"
		}
	} else {
		xrayOut = filterXrayJournalOutput(xrayOut, half)
		if strings.TrimSpace(xrayOut) == "" {
			xrayOut = "暂无代理运行日志（已自动过滤内部统计 API 轮询日志）"
		}
	}
	combined := "[Hysteria2]\n" + strings.TrimSpace(hyOut) + "\n\n[Xray / VLESS]\n" + strings.TrimSpace(xrayOut)
	return commandResult{
		ExitCode: 0,
		Output:   trimRecentOutput(combined),
		Data: map[string]interface{}{
			"logs":   trimRecentOutput(combined),
			"source": logSourceService,
		},
	}
}

func (a *agent) panelAPIBaseURL() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.TrimRight(a.cfg.PanelAPIBaseURL, "/")
}

func (a *agent) updatePanelAPIBaseURL(raw string) error {
	next, err := normalizePanelAPIBaseURL(raw)
	if err != nil {
		return err
	}
	if next == a.panelAPIBaseURL() {
		return nil
	}

	req, err := http.NewRequest(http.MethodGet, next+"/healthz", nil)
	if err != nil {
		return errors.New("new address is invalid")
	}
	probeClient := &http.Client{Transport: a.client.Transport, Timeout: 15 * time.Second}
	response, err := probeClient.Do(req)
	if err != nil {
		return errors.New("new address is unreachable")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("new address health check returned HTTP %d", response.StatusCode)
	}

	data, err := os.ReadFile(a.cfg.AgentConfigPath)
	if err != nil {
		return errors.New("agent configuration could not be read")
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(data, &payload); err != nil {
		return errors.New("agent configuration is invalid")
	}
	payload["panel_api_base_url"], err = json.Marshal(next)
	if err != nil {
		return errors.New("agent configuration could not be encoded")
	}
	updated, err := json.Marshal(payload)
	if err != nil {
		return errors.New("agent configuration could not be encoded")
	}
	tempPath := a.cfg.AgentConfigPath + ".url-tmp"
	defer func() {
		_ = os.Remove(tempPath)
	}()
	if err := os.WriteFile(tempPath, updated, 0o600); err != nil {
		return errors.New("agent configuration could not be written")
	}
	if err := os.Rename(tempPath, a.cfg.AgentConfigPath); err != nil {
		return errors.New("agent configuration could not be replaced")
	}

	a.mu.Lock()
	a.cfg.PanelAPIBaseURL = next
	a.mu.Unlock()
	writeLog("info", "panel API address synchronized from panel")
	return nil
}

func normalizePanelAPIBaseURL(raw string) (string, error) {
	value := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("new address is invalid")
	}
	return value, nil
}

func normalizeLogSource(source string) string {
	trimmed := strings.ToLower(strings.TrimSpace(source))
	if trimmed == logSourceAgent {
		return logSourceAgent
	}
	if trimmed == logSourceXray {
		return logSourceXray
	}
	return logSourceService
}

func (a *agent) fetchOnline() commandResult {
	payload, err := a.fetchOnlinePayload()
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error(), Data: map[string]interface{}{"items": []map[string]interface{}{}}}
	}

	items := make([]map[string]interface{}, 0, len(payload))
	for clientID, rawConnections := range payload {
		items = append(items, map[string]interface{}{
			"id":          clientID,
			"connections": rawConnections,
		})
	}

	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("fetched %d online clients", len(items)),
		Data: map[string]interface{}{
			"items": items,
		},
	}
}

func (a *agent) fetchStreams() commandResult {
	payload, err := a.fetchStatsJSON("/dump/streams")
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error(), Data: map[string]interface{}{"items": []map[string]interface{}{}}}
	}

	streams, _ := payload["streams"].([]interface{})
	items := make([]interface{}, 0, len(streams))
	for _, item := range streams {
		items = append(items, item)
	}

	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("fetched %d streams", len(items)),
		Data: map[string]interface{}{
			"items": items,
		},
	}
}

func (a *agent) fetchUserTraffic(taskPayload map[string]interface{}) commandResult {
	trafficPayload, err := a.fetchTrafficPayload(false)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error(), Data: map[string]interface{}{"items": []map[string]interface{}{}}}
	}

	var allowed map[string]bool
	if raw, ok := taskPayload["usernames"].([]interface{}); ok && len(raw) > 0 {
		allowed = make(map[string]bool, len(raw))
		for _, item := range raw {
			value := strings.TrimSpace(fmt.Sprintf("%v", item))
			if value != "" {
				allowed[value] = true
			}
		}
	}

	items := make([]map[string]interface{}, 0, len(trafficPayload))
	for username, rawStats := range trafficPayload {
		if allowed != nil && !allowed[username] {
			continue
		}
		stats, ok := rawStats.(map[string]interface{})
		if !ok {
			continue
		}
		rx := numberFromAny(stats["rx"])
		tx := numberFromAny(stats["tx"])
		items = append(items, map[string]interface{}{
			"username":    username,
			"rx":          rx,
			"tx":          tx,
			"rx_human":    humanBytes(rx),
			"tx_human":    humanBytes(tx),
			"total_human": humanBytes(rx + tx),
		})
	}

	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("fetched %d user traffic entries", len(items)),
		Data: map[string]interface{}{
			"items": items,
		},
	}
}

func (a *agent) syncTrafficUsage(clear bool) commandResult {
	payload, err := a.fetchTrafficPayload(clear)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error(), Data: map[string]interface{}{}}
	}

	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("synced %d traffic records", len(payload)),
		Data: map[string]interface{}{
			"traffic": payload,
		},
	}
}

func (a *agent) kickClients(taskPayload map[string]interface{}) commandResult {
	rawClients, ok := taskPayload["clients"].([]interface{})
	if !ok || len(rawClients) == 0 {
		return commandResult{ExitCode: 0, Output: "no clients to kick", Data: map[string]interface{}{"clients": []string{}}}
	}

	clients := make([]string, 0, len(rawClients))
	for _, item := range rawClients {
		value := strings.TrimSpace(fmt.Sprintf("%v", item))
		if value != "" {
			clients = append(clients, value)
		}
	}
	if len(clients) == 0 {
		return commandResult{ExitCode: 0, Output: "no clients to kick", Data: map[string]interface{}{"clients": []string{}}}
	}

	body, err := json.Marshal(clients)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}

	baseURL := normalizeStatsURL(a.cfg.TrafficStatsListen)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/kick", bytes.NewReader(body))
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	req.Header.Set("Authorization", a.cfg.TrafficStatsSecret)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	if resp.StatusCode >= 400 {
		return commandResult{ExitCode: 1, Output: strings.TrimSpace(string(respBody))}
	}

	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("kicked %d clients", len(clients)),
		Data: map[string]interface{}{
			"clients": clients,
			"result":  strings.TrimSpace(string(respBody)),
		},
	}
}

func (a *agent) writeConfig(taskPayload map[string]interface{}) commandResult {
	outputs := make([]string, 0, 2)
	if a.protocolHasHysteria() {
		result := a.writeHysteriaConfig(taskPayload)
		if result.ExitCode != 0 {
			return result
		}
		outputs = append(outputs, result.Output)
	}
	if a.protocolHasVless() {
		result := a.applyXrayConfig(taskPayload)
		if result.ExitCode != 0 {
			return result
		}
		outputs = append(outputs, result.Output)
	}
	if len(outputs) == 0 {
		return commandResult{ExitCode: 0, Output: "no runtime configured for this node"}
	}
	return commandResult{
		ExitCode: 0,
		Output:   strings.Join(outputs, "; "),
		Data: map[string]interface{}{
			"protocol_mode": strings.TrimSpace(a.cfg.ProtocolMode),
		},
	}
}

func (a *agent) writeHysteriaConfig(taskPayload map[string]interface{}) commandResult {
	if err := a.ensureServiceFileLogging(); err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	if localAuthPayload, ok := taskPayload["local_auth"].(map[string]interface{}); ok {
		if result := a.syncLocalAuth(localAuthPayload); result.ExitCode != 0 {
			return result
		}
	}

	configBase64 := strings.TrimSpace(fmt.Sprintf("%v", taskPayload["config_base64"]))
	if configBase64 == "" {
		return commandResult{ExitCode: 1, Output: "config_base64 is required"}
	}

	decoded, err := base64.StdEncoding.DecodeString(configBase64)
	if err != nil {
		return commandResult{ExitCode: 1, Output: "invalid config_base64"}
	}

	if err := os.MkdirAll(filepath.Dir(a.cfg.ConfigPath), 0o755); err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	existing, err := os.ReadFile(a.cfg.ConfigPath)
	configChanged := err != nil || !bytes.Equal(existing, decoded)
	if configChanged {
		if err := os.WriteFile(a.cfg.ConfigPath, decoded, 0o600); err != nil {
			return commandResult{ExitCode: 1, Output: err.Error()}
		}
	}

	chownCmd := fmt.Sprintf("chown hysteria:hysteria %s 2>/dev/null || true", shellQuote(a.cfg.ConfigPath))
	_, _ = runCommand(chownCmd)
	if !configChanged {
		return commandResult{
			ExitCode: 0,
			Output:   "config unchanged; local auth state updated",
			Data: map[string]interface{}{
				"config_path": a.cfg.ConfigPath,
			},
		}
	}

	restartResult := a.serviceAction("restart", true)
	if restartResult.ExitCode != 0 {
		return restartResult
	}

	return commandResult{
		ExitCode: 0,
		Output:   "config written and service restarted",
		Data: map[string]interface{}{
			"config_path": a.cfg.ConfigPath,
		},
	}
}

func (a *agent) ensureServiceFileLogging() error {
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}

	dropInDir := filepath.Join("/etc/systemd/system", a.cfg.ServiceName+".service.d")
	if err := os.MkdirAll(dropInDir, 0o755); err != nil {
		return err
	}

	dropInPath := filepath.Join(dropInDir, "prismmx-logging.conf")
	content := "[Service]\n" +
		"StandardOutput=append:" + hysteriaLogPath + "\n" +
		"StandardError=append:" + hysteriaLogPath + "\n"
	existing, _ := os.ReadFile(dropInPath)
	needReload := string(existing) != content
	if needReload {
		if err := os.WriteFile(dropInPath, []byte(content), 0o644); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(dropInDir, "mxinhy-logging.conf")); err == nil {
		needReload = true
	}

	a.ensureHysteriaLogrotate()

	if !needReload {
		return nil
	}
	_, err := runCommand("systemctl daemon-reload")
	return err
}

func (a *agent) ensureHysteriaLogrotate() {
	if runtime.GOOS != "linux" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(hysteriaLogrotatePath), 0o755); err != nil {
		return
	}
	content := hysteriaLogPath + " {\n" +
		"    size 20M\n" +
		"    rotate 3\n" +
		"    missingok\n" +
		"    notifempty\n" +
		"    copytruncate\n" +
		"    compress\n" +
		"    delaycompress\n" +
		"}\n"
	_ = os.Remove("/etc/logrotate.d/mxinhy-agent")
	existing, _ := os.ReadFile(hysteriaLogrotatePath)
	if string(existing) == content {
		return
	}
	_ = os.WriteFile(hysteriaLogrotatePath, []byte(content), 0o644)
}

func (a *agent) syncLocalAuth(taskPayload map[string]interface{}) commandResult {
	state, err := parseLocalAuthState(taskPayload)
	if err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	if err := a.storeLocalAuthState(state); err != nil {
		return commandResult{ExitCode: 1, Output: err.Error()}
	}
	return commandResult{
		ExitCode: 0,
		Output:   fmt.Sprintf("synced %d local auth users", len(state.Users)),
		Data: map[string]interface{}{
			"user_count": len(state.Users),
		},
	}
}

func (a *agent) isHeartbeatGuardActive() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.heartbeatGuardActive
}

func (a *agent) loadLocalAuthState() error {
	content, err := os.ReadFile(a.cfg.LocalAuthStatePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.setLocalAuthState(localAuthState{Users: []localAuthUser{}})
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(content)) == 0 {
		a.setLocalAuthState(localAuthState{Users: []localAuthUser{}})
		return nil
	}
	var state localAuthState
	if err := json.Unmarshal(content, &state); err != nil {
		return err
	}
	a.setLocalAuthState(state)
	return nil
}

func (a *agent) storeLocalAuthState(state localAuthState) error {
	if err := os.MkdirAll(filepath.Dir(a.cfg.LocalAuthStatePath), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.cfg.LocalAuthStatePath, body, 0o600); err != nil {
		return err
	}
	a.setLocalAuthState(state)
	return nil
}

func (a *agent) setLocalAuthState(state localAuthState) {
	users := make(map[string]localAuthUser, len(state.Users))
	for _, user := range state.Users {
		credential := strings.TrimSpace(user.Credential)
		if credential == "" {
			continue
		}
		users[credential] = user
	}
	a.authMu.Lock()
	a.localAuthUsers = users
	a.authMu.Unlock()
}

func (a *agent) startLocalAuthServer() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth", a.handleLocalAuth)
	mux.HandleFunc("/healthz", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(writer).Encode(map[string]any{"ok": true})
	})
	listener, err := net.Listen("tcp", a.cfg.LocalAuthListen)
	if err != nil {
		return err
	}
	a.authMu.Lock()
	a.localAuthListenerAlive = true
	a.authMu.Unlock()
	go func() {
		server := &http.Server{Handler: mux}
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			writeLog("error", "local auth server stopped: %v", err)
		}
	}()
	writeLog("info", "local auth server listening on %s", a.cfg.LocalAuthListen)
	return nil
}

func (a *agent) handleLocalAuth(writer http.ResponseWriter, request *http.Request) {
	payload := map[string]any{}
	rawBody, _ := io.ReadAll(request.Body)
	contentType := strings.ToLower(request.Header.Get("Content-Type"))
	if len(rawBody) > 0 {
		if strings.Contains(contentType, "application/json") {
			_ = json.Unmarshal(rawBody, &payload)
		} else if strings.Contains(contentType, "application/x-www-form-urlencoded") {
			_ = request.ParseForm()
			for key := range request.PostForm {
				payload[key] = request.PostForm.Get(key)
			}
		}
	}
	credential := strings.TrimSpace(fmt.Sprintf("%v", payload["auth"]))
	if credential == "" || credential == "<nil>" {
		credential = strings.TrimSpace(request.URL.Query().Get("auth"))
	}
	if credential == "" {
		credential = strings.TrimSpace(request.Header.Get("Hysteria-Auth"))
	}
	if credential == "" {
		credential = strings.TrimSpace(string(rawBody))
	}
	clientID, err := a.authorizeLocalCredential(credential)
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	if err != nil {
		_ = json.NewEncoder(writer).Encode(map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{"ok": true, "id": clientID})
}

func (a *agent) authorizeLocalCredential(credential string) (string, error) {
	if a.isHeartbeatGuardActive() {
		return "", errors.New("控制面不可用，当前节点已暂停接收新连接")
	}
	credential = strings.TrimSpace(credential)
	if credential == "" {
		return "", errors.New("认证失败")
	}
	a.authMu.RLock()
	user, ok := a.localAuthUsers[credential]
	a.authMu.RUnlock()
	if !ok {
		return "", errors.New("认证失败")
	}
	if strings.TrimSpace(strings.ToLower(user.Status)) != "active" {
		return "", errors.New("账号已停用")
	}
	if expiresAt, ok := parseLocalAuthTime(user.ExpiresAt); ok && !expiresAt.After(time.Now()) {
		return "", errors.New("账号已过期")
	}
	if user.QuotaGB > 0 && user.UsedGB >= user.QuotaGB {
		return "", errors.New("流量已用尽")
	}
	return user.Username, nil
}

func parseLocalAuthState(payload map[string]interface{}) (localAuthState, error) {
	rawUsers, ok := payload["users"].([]interface{})
	if !ok {
		return localAuthState{}, errors.New("local auth users are required")
	}
	state := localAuthState{Users: make([]localAuthUser, 0, len(rawUsers))}
	for _, raw := range rawUsers {
		item, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		state.Users = append(state.Users, localAuthUser{
			Username:     strings.TrimSpace(fmt.Sprintf("%v", item["username"])),
			Credential:   strings.TrimSpace(fmt.Sprintf("%v", item["credential"])),
			Status:       strings.TrimSpace(strings.ToLower(fmt.Sprintf("%v", item["status"]))),
			QuotaGB:      int64(numberFromAny(item["quota_gb"])),
			UsedGB:       int64(numberFromAny(item["used_gb"])),
			ExpiresAt:    strings.TrimSpace(fmt.Sprintf("%v", item["expires_at"])),
			Subscribable: boolFromPayload(item, "subscribable", true),
		})
	}
	return state, nil
}

func parseLocalAuthTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	layouts := []string{time.RFC3339, "2006-01-02 15:04:05"}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func (a *agent) fetchOnlinePayload() (map[string]int, error) {
	if !a.protocolHasHysteria() {
		return map[string]int{}, nil
	}
	payload, err := a.fetchStatsJSON("/online")
	if err != nil {
		return nil, err
	}

	result := make(map[string]int, len(payload))
	for key, value := range payload {
		result[key] = int(numberFromAny(value))
	}

	return result, nil
}

func (a *agent) fetchTrafficPayload(clear bool) (map[string]interface{}, error) {
	result := map[string]interface{}{}
	hasAny := false
	var hysteriaErr error
	if a.protocolHasHysteria() {
		path := "/traffic"
		if clear {
			path = "/traffic?clear=1"
		}
		payload, err := a.fetchStatsJSON(path)
		if err != nil {
			hysteriaErr = err
		} else {
			result = payload
			hasAny = true
		}
	}
	if a.protocolHasVless() {
		xrayTraffic, err := a.xrayTrafficMap(clear)
		if err != nil {
			if !hasAny && hysteriaErr == nil {
				return nil, err
			}
		} else {
			for username, raw := range xrayTraffic {
				counters, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				if existing, exists := result[username].(map[string]interface{}); exists {
					existing["rx"] = numberFromAny(existing["rx"]) + numberFromAny(counters["rx"])
					existing["tx"] = numberFromAny(existing["tx"]) + numberFromAny(counters["tx"])
					result[username] = existing
					continue
				}
				result[username] = counters
			}
			hasAny = true
		}
	}
	if !hasAny {
		if hysteriaErr != nil {
			return nil, hysteriaErr
		}
		return nil, errors.New("no traffic source available for this node")
	}
	return result, nil
}

func (a *agent) fetchStatsJSON(path string) (map[string]interface{}, error) {
	baseURL := normalizeStatsURL(a.cfg.TrafficStatsListen)
	if baseURL == "" {
		return nil, errors.New("traffic stats listen is empty")
	}

	req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", a.cfg.TrafficStatsSecret)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("traffic stats request failed: %s", strings.TrimSpace(string(body)))
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return map[string]interface{}{}, nil
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, err
	}

	return payload, nil
}

func (a *agent) postJSON(path string, payload interface{}, target interface{}) error {
	return a.postJSONWithClient(context.Background(), a.client, path, payload, target)
}

func (a *agent) postJSONWithClient(ctx context.Context, client *http.Client, path string, payload interface{}, target interface{}) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	requestBody := body
	useGzip := false
	if len(body) >= agentGzipMinBytes {
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		if _, wErr := gz.Write(body); wErr == nil && gz.Close() == nil && compressed.Len() < len(body) {
			requestBody = compressed.Bytes()
			useGzip = true
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.panelAPIBaseURL()+path, bytes.NewReader(requestBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if useGzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	addAgentAuthHeaders(req, a.cfg.AgentID, a.cfg.AgentSecret, body)

	finishDiagnostic := func(int, error) {}
	if path == "/agent/heartbeat" {
		finishDiagnostic = a.diagnoseRequest(req, "heartbeat")
	}
	resp, err := client.Do(req)
	if err != nil {
		finishDiagnostic(0, err)
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	finishDiagnostic(resp.StatusCode, err)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusGone {
		return errNodeDeleted
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("panel request failed: %s", strings.TrimSpace(string(respBody)))
	}

	if target == nil {
		return nil
	}

	switch out := target.(type) {
	case *pullTaskResponse:
		var envelope apiEnvelope[pullTaskResponse]
		if err := json.Unmarshal(respBody, &envelope); err != nil {
			return err
		}
		if !envelope.Success {
			return errors.New(envelope.Message)
		}
		*out = envelope.Data
	case *heartbeatResponse:
		var envelope apiEnvelope[heartbeatResponse]
		if err := json.Unmarshal(respBody, &envelope); err != nil {
			return err
		}
		if !envelope.Success {
			return errors.New(envelope.Message)
		}
		*out = envelope.Data
	default:
		return nil
	}

	return nil
}

func addAgentAuthHeaders(req *http.Request, agentID, secret string, body []byte) {
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	nonce := randomHex(16)
	signature := signRequest(secret, timestamp, nonce, body)
	req.Header.Set("X-Agent-Id", agentID)
	req.Header.Set("X-Agent-Timestamp", timestamp)
	req.Header.Set("X-Agent-Nonce", nonce)
	req.Header.Set("X-Agent-Signature", signature)
}

func signRequest(secret, timestamp, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(nonce))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func randomHex(size int) string {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		now := time.Now().UnixNano()
		return fmt.Sprintf("%x", now)
	}
	return hex.EncodeToString(buf)
}

func normalizeStatsURL(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return "http://127.0.0.1:9999"
	}
	if strings.HasPrefix(listen, "http://") || strings.HasPrefix(listen, "https://") {
		return strings.TrimRight(listen, "/")
	}
	if strings.HasPrefix(listen, ":") {
		return "http://127.0.0.1" + listen
	}
	return "http://" + strings.TrimRight(listen, "/")
}

func runCommand(command string) (string, error) {
	return runCommandWithTimeout(command, 15*time.Second)
}

func runCommandWithTimeout(command string, timeout time.Duration) (string, error) {
	return runDirectCommandWithTimeout(timeout, "bash", "-lc", command)
}

func runDirectCommandWithTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	output := strings.TrimSpace(stdout.String())
	errText := strings.TrimSpace(stderr.String())
	if err != nil {
		if errText != "" {
			if output != "" {
				output += "\n"
			}
			output += errText
		}
		return output, err
	}

	if output == "" {
		output = errText
	}

	return strings.TrimSpace(output), nil
}

func exitCodeFromErr(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if waitStatus, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			return waitStatus.ExitStatus()
		}
		return exitErr.ExitCode()
	}
	return 1
}

func intFromPayload(payload map[string]interface{}, key string, fallback int) int {
	raw, ok := payload[key]
	if !ok {
		return fallback
	}
	return int(numberFromAny(raw))
}

func stringFromPayload(payload map[string]interface{}, key string, fallback string) string {
	raw, ok := payload[key]
	if !ok {
		return fallback
	}
	value := strings.TrimSpace(fmt.Sprintf("%v", raw))
	if value == "" {
		return fallback
	}
	return value
}

func boolFromPayload(payload map[string]interface{}, key string, fallback bool) bool {
	raw, ok := payload[key]
	if !ok {
		return fallback
	}

	switch v := raw.(type) {
	case bool:
		return v
	case string:
		value := strings.TrimSpace(strings.ToLower(v))
		if value == "1" || value == "true" || value == "yes" || value == "on" {
			return true
		}
		if value == "0" || value == "false" || value == "no" || value == "off" {
			return false
		}
	case float64:
		return v != 0
	case int:
		return v != 0
	}

	return fallback
}

func numberFromAny(value interface{}) int64 {
	switch v := value.(type) {
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case int32:
		return int64(v)
	case uint64:
		return int64(v)
	case uint32:
		return int64(v)
	case json.Number:
		i, _ := v.Int64()
		return i
	case string:
		var num json.Number = json.Number(v)
		i, _ := num.Int64()
		return i
	default:
		return 0
	}
}

func trimOutput(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 8000 {
		return value
	}
	return value[:8000]
}

func trimRecentOutput(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 8000 {
		return value
	}
	value = value[len(value)-8000:]
	if newline := strings.IndexByte(value, '\n'); newline >= 0 {
		value = value[newline+1:]
	}
	return strings.TrimSpace(value)
}

func humanBytes(value int64) string {
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	if value < 1024*1024 {
		return fmt.Sprintf("%.2f KB", float64(value)/1024)
	}
	if value < 1024*1024*1024 {
		return fmt.Sprintf("%.2f MB", float64(value)/1024/1024)
	}
	return fmt.Sprintf("%.2f GB", float64(value)/1024/1024/1024)
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

var _ sync.Locker
