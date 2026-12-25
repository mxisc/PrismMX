package panel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"prismmx/internal/cpuprotection"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	agentStatusPending  = "pending"
	agentStatusOnline   = "online"
	agentStatusOffline  = "offline"
	agentStatusError    = "error"
	currentAgentVersion = "0.1.16"

	taskStatusPending = "pending"
	taskStatusRunning = "running"
	taskStatusDone    = "done"
	taskStatusError   = "error"

	opcodeRestartHY2       = 1
	opcodeStopHY2          = 2
	opcodeStartHY2         = 3
	opcodeStatusHY2        = 4
	opcodeFetchLogs        = 5
	opcodeFetchOnline      = 6
	opcodeFetchStreams     = 7
	opcodeFetchUserTraffic = 8
	opcodeSyncTrafficClear = 9
	opcodeWriteConfig      = 10
	opcodeRestartAgent     = 11
	opcodeKickClients      = 12
	opcodeSyncLocalAuth    = 13
	opcodeApplyXrayConfig  = 15
	opcodeFetchXrayStats   = 16
	opcodeUninstallRuntime = 17

	agentRequestToleranceSeconds = 300
	agentOfflineGraceMultiplier  = 3
	agentDownloadTokenMaxTTL     = 900
	agentAuthCacheTTL            = 60 * time.Second
	agentCPUProtectionCacheTTL   = 60 * time.Second
)

type cachedAgentAuth struct {
	id           int64
	nodeID       int64
	agentID      string
	sharedSecret string
	version      string
	nodeDeleted  bool
	expiresAt    time.Time
}

type cachedCPUProtection struct {
	cfg       *cpuprotection.Config
	expiresAt time.Time
}

type pollWaiterEntry struct {
	nodeID int64
	ch     chan struct{}
}

type agentService struct {
	db          *sql.DB
	cfg         *Config
	waiterMu    sync.Mutex
	taskWaiters map[int64][]chan struct{}

	pollMu        sync.Mutex
	pollWaiters   map[string][]pollWaiterEntry
	fastWakeNodes map[int64]bool

	authCacheMu sync.RWMutex
	authCache   map[string]cachedAgentAuth

	cpuProtMu    sync.RWMutex
	cpuProtCache map[int64]cachedCPUProtection

	lastXrayMsgMu sync.RWMutex
	lastXrayMsg   map[int64]string

	lastSysMetricsMu sync.RWMutex
	lastSysMetrics   map[int64]any
}

func newAgentService(db *sql.DB, cfg *Config) *agentService {
	return &agentService{
		db:             db,
		cfg:            cfg,
		taskWaiters:    make(map[int64][]chan struct{}),
		pollWaiters:    make(map[string][]pollWaiterEntry),
		fastWakeNodes:  make(map[int64]bool),
		authCache:      make(map[string]cachedAgentAuth),
		cpuProtCache:   make(map[int64]cachedCPUProtection),
		lastXrayMsg:    make(map[int64]string),
		lastSysMetrics: make(map[int64]any),
	}
}

func (s *agentService) registerPollWaiter(agentID string, nodeID int64) (chan struct{}, func()) {
	ch := make(chan struct{})
	s.pollMu.Lock()
	if s.pollWaiters == nil {
		s.pollWaiters = make(map[string][]pollWaiterEntry)
	}
	s.pollWaiters[agentID] = append(s.pollWaiters[agentID], pollWaiterEntry{nodeID: nodeID, ch: ch})
	s.pollMu.Unlock()

	cleanup := func() {
		s.pollMu.Lock()
		waiters := s.pollWaiters[agentID]
		for i, w := range waiters {
			if w.ch == ch {
				waiters = append(waiters[:i], waiters[i+1:]...)
				break
			}
		}
		if len(waiters) == 0 {
			delete(s.pollWaiters, agentID)
		} else {
			s.pollWaiters[agentID] = waiters
		}
		s.pollMu.Unlock()
	}
	return ch, cleanup
}

func (s *agentService) notifyPollWaiters(agentID string) {
	if s == nil || agentID == "" {
		return
	}
	s.pollMu.Lock()
	waiters := s.pollWaiters[agentID]
	delete(s.pollWaiters, agentID)
	s.pollMu.Unlock()
	for _, w := range waiters {
		close(w.ch)
	}
}

// notifyFastHeartbeatWake wakes sleeping task long-poll requests for the target nodes
// (or all currently waiting agents when nodeIDs is empty) so they immediately pick up
// a temporary fast-heartbeat lease without waiting for the 10s heartbeat cycle.
func (s *agentService) notifyFastHeartbeatWake(nodeIDs []int64) {
	if s == nil {
		return
	}
	filter := make(map[int64]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		if id > 0 {
			filter[id] = true
		}
	}

	var toClose []chan struct{}
	s.pollMu.Lock()
	if s.fastWakeNodes == nil {
		s.fastWakeNodes = make(map[int64]bool)
	}
	for agentID, waiters := range s.pollWaiters {
		var kept []pollWaiterEntry
		for _, w := range waiters {
			if len(filter) == 0 || filter[w.nodeID] {
				s.fastWakeNodes[w.nodeID] = true
				toClose = append(toClose, w.ch)
			} else {
				kept = append(kept, w)
			}
		}
		if len(kept) == 0 {
			delete(s.pollWaiters, agentID)
		} else {
			s.pollWaiters[agentID] = kept
		}
	}
	s.pollMu.Unlock()

	for _, ch := range toClose {
		close(ch)
	}
}

func (s *agentService) consumeFastHeartbeatWake(nodeID int64) bool {
	if s == nil || nodeID < 1 {
		return false
	}
	s.pollMu.Lock()
	woke := s.fastWakeNodes[nodeID]
	if woke {
		delete(s.fastWakeNodes, nodeID)
	}
	s.pollMu.Unlock()
	return woke
}

func (s *agentService) invalidateAuthCacheByAgentID(agentID string) {
	if s == nil || agentID == "" {
		return
	}
	s.authCacheMu.Lock()
	delete(s.authCache, agentID)
	s.authCacheMu.Unlock()
}

func (s *agentService) invalidateAuthCacheByNodeID(nodeID int64) {
	if s == nil || nodeID < 1 {
		return
	}
	s.authCacheMu.Lock()
	for key, entry := range s.authCache {
		if entry.nodeID == nodeID {
			delete(s.authCache, key)
		}
	}
	s.authCacheMu.Unlock()
}

func (s *agentService) invalidateCPUProtectionCache(nodeID int64) {
	if s == nil || nodeID < 1 {
		return
	}
	s.cpuProtMu.Lock()
	delete(s.cpuProtCache, nodeID)
	s.cpuProtMu.Unlock()
}

func (s *agentService) registerTaskWaiter(taskID int64) (chan struct{}, func()) {
	ch := make(chan struct{})
	s.waiterMu.Lock()
	if s.taskWaiters == nil {
		s.taskWaiters = make(map[int64][]chan struct{})
	}
	s.taskWaiters[taskID] = append(s.taskWaiters[taskID], ch)
	s.waiterMu.Unlock()

	cleanup := func() {
		s.waiterMu.Lock()
		waiters := s.taskWaiters[taskID]
		for i, w := range waiters {
			if w == ch {
				waiters = append(waiters[:i], waiters[i+1:]...)
				break
			}
		}
		if len(waiters) == 0 {
			delete(s.taskWaiters, taskID)
		} else {
			s.taskWaiters[taskID] = waiters
		}
		s.waiterMu.Unlock()
	}
	return ch, cleanup
}

func (s *agentService) notifyTaskWaiters(taskID int64) {
	if s == nil {
		return
	}
	s.waiterMu.Lock()
	waiters := s.taskWaiters[taskID]
	delete(s.taskWaiters, taskID)
	s.waiterMu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

func (s *agentService) ensureAgentRecordForNode(ctx context.Context, node nodeRecord) (map[string]any, error) {
	existing, err := s.getAgentRecordByNodeID(ctx, node.ID)
	if err != nil {
		return nil, err
	}

	reportInterval := maxInt(node.AgentReportIntervalSeconds, 2)
	taskPollInterval := maxInt(node.AgentTaskPollIntervalSeconds, 1)
	if existing != nil {
		_, err = s.db.ExecContext(ctx, `
			UPDATE node_agents
			SET report_interval_seconds = ?, task_poll_interval_seconds = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ?`, reportInterval, taskPollInterval, existing["id"])
		if err != nil {
			return nil, err
		}
		return s.getAgentRecordByNodeID(ctx, node.ID)
	}

	agentID, err := randomHex(8)
	if err != nil {
		return nil, errors.New("Agent 记录创建失败")
	}
	secret, err := randomHex(32)
	if err != nil {
		return nil, errors.New("Agent 记录创建失败")
	}
	encryptedSecret, err := EncryptValue(secret, *s.cfg)
	if err != nil {
		return nil, errors.New("Agent 凭据保存失败")
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO node_agents (node_id, agent_id, shared_secret, status, report_interval_seconds, task_poll_interval_seconds)
		VALUES (?, ?, ?, ?, ?, ?)`,
		node.ID, "agent_"+agentID, encryptedSecret, agentStatusPending, reportInterval, taskPollInterval)
	if err != nil {
		return nil, err
	}
	return s.getAgentRecordByNodeID(ctx, node.ID)
}

func (s *agentService) getAgentRecordByNodeID(ctx context.Context, nodeID int64) (map[string]any, error) {
	if nodeID < 1 {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `SELECT * FROM node_agents WHERE node_id = ? LIMIT 1`, nodeID)
	record, err := s.scanAgentRecord(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return record, nil
}

func (s *agentService) getAgentRecordByAgentID(ctx context.Context, agentID string) (map[string]any, error) {
	row := s.db.QueryRowContext(ctx, `SELECT * FROM node_agents WHERE agent_id = ? LIMIT 1`, agentID)
	record, err := s.scanAgentRecord(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return record, nil
}

func (s *agentService) effectiveStatus(record map[string]any) string {
	if record == nil {
		return agentStatusOffline
	}
	status := toString(record["status"])
	lastSeenText := toString(record["last_seen_at"])
	reportInterval := maxInt(intValue(record["report_interval_seconds"]), 2)
	if lastSeenText != "" {
		if lastSeen, err := time.Parse("2006-01-02 15:04:05", lastSeenText); err == nil {
			if lastSeen.Before(time.Now().Add(-time.Duration(reportInterval*agentOfflineGraceMultiplier) * time.Second)) {
				status = agentStatusOffline
			}
		}
	} else if status == agentStatusOnline {
		status = agentStatusOffline
	}
	return status
}

func (s *agentService) isRecordOnline(record map[string]any) bool {
	return s.effectiveStatus(record) == agentStatusOnline
}

func (s *agentService) presentAgent(record map[string]any) map[string]any {
	if record == nil {
		return nil
	}
	payload := mapValue(record["last_payload_json"])
	return map[string]any{
		"system_metrics":             payload["system_metrics"],
		"agent_id":                   record["agent_id"],
		"status":                     s.effectiveStatus(record),
		"version":                    record["version"],
		"report_interval_seconds":    record["report_interval_seconds"],
		"task_poll_interval_seconds": record["task_poll_interval_seconds"],
		"installed_at":               record["installed_at"],
		"last_seen_at":               record["last_seen_at"],
		"last_ip":                    record["last_ip"],
		"last_error":                 record["last_error"],
		"last_service_status":        record["last_service_status"],
		"last_service_message":       record["last_service_message"],
		"xray_service_status":        payload["xray_service_status"],
		"xray_service_message":       decodeBase64Field(toString(payload["xray_service_message_base64"])),
		"last_total_rx":              record["last_total_rx"],
		"last_total_tx":              record["last_total_tx"],
		"last_user_count":            record["last_user_count"],
		"last_online_count":          record["last_online_count"],
	}
}

func (s *agentService) buildBootstrapConfig(ctx context.Context, node nodeRecord, panelAPIBaseURL string) (map[string]any, error) {
	protection, err := s.cpuProtection(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	record, err := s.ensureAgentRecordForNode(ctx, node)
	if err != nil {
		return nil, err
	}
	trafficSecret := strings.TrimSpace(node.TrafficStatsSecret)
	if trafficSecret == "" {
		trafficSecret = node.ObfsPassword
	}
	return map[string]any{
		"cpu_protection":             protection,
		"watchdog_interval_seconds":  normalizeWatchdogIntervalSeconds(node.WatchdogIntervalSeconds),
		"udp_buffer_mb":              normalizeUDPBufferMB(node.UDPBufferMB),
		"port_hop":                   buildNodePortHopSyncConfig(node),
		"agent_id":                   record["agent_id"],
		"agent_secret":               record["shared_secret"],
		"report_interval_seconds":    record["report_interval_seconds"],
		"task_poll_interval_seconds": record["task_poll_interval_seconds"],
		"panel_api_base_url":         strings.TrimRight(panelAPIBaseURL, "/"),
		"service_name":               defaultString(node.ServiceName, "hysteria-server"),
		"config_path":                defaultString(node.ConfigPath, "/etc/hysteria/config.yaml"),
		"traffic_stats_listen":       defaultString(node.TrafficStatsListen, "127.0.0.1:9999"),
		"traffic_stats_secret":       trafficSecret,
		"local_auth_listen":          "127.0.0.1:18081",
		"local_auth_state_path":      "/var/lib/prismmx-agent/local-auth.json",
		"agent_install_path":         defaultString(node.AgentInstallPath, "/usr/local/bin/prismmx-agent"),
		"agent_config_path":          defaultString(node.AgentConfigPath, "/etc/prismmx-agent.json"),
		"agent_service_name":         defaultString(node.AgentServiceName, "prismmx-agent"),
	}, nil
}

func (s *agentService) authenticateRequest(ctx context.Context, request *http.Request, rawBody string) (map[string]any, error) {
	agentID := strings.TrimSpace(request.Header.Get("X-Agent-Id"))
	timestamp := strings.TrimSpace(request.Header.Get("X-Agent-Timestamp"))
	nonce := strings.TrimSpace(request.Header.Get("X-Agent-Nonce"))
	signature := strings.TrimSpace(request.Header.Get("X-Agent-Signature"))
	if agentID == "" || timestamp == "" || nonce == "" || signature == "" {
		return nil, errors.New("Agent 鉴权头缺失")
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || ts < 1 || absInt64(time.Now().Unix()-ts) > agentRequestToleranceSeconds {
		return nil, errors.New("Agent 请求已过期")
	}

	now := time.Now()
	s.authCacheMu.RLock()
	cached, cacheHit := s.authCache[agentID]
	s.authCacheMu.RUnlock()
	if cacheHit && now.Before(cached.expiresAt) {
		expected := s.signAgentRequest(cached.sharedSecret, timestamp, nonce, rawBody)
		if !hmac.Equal([]byte(expected), []byte(signature)) {
			return nil, errors.New("Agent 鉴权失败")
		}
		return map[string]any{
			"id":            cached.id,
			"node_id":       cached.nodeID,
			"agent_id":      cached.agentID,
			"shared_secret": cached.sharedSecret,
			"version":       cached.version,
			"node_deleted":  cached.nodeDeleted,
		}, nil
	}

	var (
		id           int64
		nodeID       int64
		sharedSecret string
		version      string
	)
	err = s.db.QueryRowContext(ctx, `SELECT id, node_id, shared_secret, version FROM node_agents WHERE agent_id = ? LIMIT 1`, agentID).Scan(&id, &nodeID, &sharedSecret, &version)
	if err != nil {
		return nil, errors.New("Agent 不存在")
	}
	decryptedSecret, err := DecryptValue(sharedSecret, *s.cfg)
	if err != nil {
		return nil, errors.New("Agent 鉴权失败")
	}
	expected := s.signAgentRequest(decryptedSecret, timestamp, nonce, rawBody)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return nil, errors.New("Agent 鉴权失败")
	}
	deleted, err := s.isNodeDeleted(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	s.authCacheMu.Lock()
	if s.authCache == nil {
		s.authCache = make(map[string]cachedAgentAuth)
	}
	s.authCache[agentID] = cachedAgentAuth{
		id:           id,
		nodeID:       nodeID,
		agentID:      agentID,
		sharedSecret: decryptedSecret,
		version:      version,
		nodeDeleted:  deleted,
		expiresAt:    now.Add(agentAuthCacheTTL),
	}
	s.authCacheMu.Unlock()
	return map[string]any{
		"id":            id,
		"node_id":       nodeID,
		"agent_id":      agentID,
		"shared_secret": decryptedSecret,
		"version":       version,
		"node_deleted":  deleted,
	}, nil
}

func (s *agentService) isNodeDeleted(ctx context.Context, nodeID int64) (bool, error) {
	if nodeID < 1 {
		return true, nil
	}
	var deletedAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT deleted_at FROM server_nodes WHERE id = ? LIMIT 1`, nodeID).Scan(&deletedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	return deletedAt.Valid, nil
}

func (s *agentService) revokeAgentSecret(ctx context.Context, record map[string]any, reason string) error {
	if record == nil {
		return nil
	}
	id := int64Value(record["id"])
	if id < 1 {
		return nil
	}
	secret, err := randomHex(32)
	if err != nil {
		return err
	}
	encryptedSecret, err := EncryptValue("revoked_"+secret, *s.cfg)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE node_agents
		SET shared_secret = ?, status = ?, last_error = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		encryptedSecret, agentStatusOffline, strings.TrimSpace(reason), id)
	s.invalidateAuthCacheByAgentID(toString(record["agent_id"]))
	return err
}

func (s *agentService) signAgentRequest(secret, timestamp, nonce, rawBody string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(nonce))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(rawBody))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *agentService) buildDownloadSignature(target, agentID string, expiresAt int64, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(target + "." + agentID + "." + strconv.FormatInt(expiresAt, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *agentService) authorizeDownload(ctx context.Context, target, agentID string, expiresAt int64, signature string) error {
	if target != "linux-amd64" && target != "linux-arm64" {
		return errors.New("Agent 下载目标无效")
	}
	if agentID == "" || expiresAt < 1 || signature == "" {
		return errors.New("Agent 下载凭证无效")
	}
	now := time.Now().Unix()
	if expiresAt < now || expiresAt > now+agentDownloadTokenMaxTTL {
		return errors.New("Agent 下载凭证已过期")
	}
	record, err := s.getAgentRecordByAgentID(ctx, agentID)
	if err != nil || record == nil {
		return errors.New("Agent 不存在")
	}
	expected := s.buildDownloadSignature(target, agentID, expiresAt, toString(record["shared_secret"]))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return errors.New("Agent 下载凭证无效")
	}
	return nil
}

func (s *agentService) register(ctx context.Context, record map[string]any, payload map[string]any, ip string) (map[string]any, error) {
	capabilities, _ := json.Marshal(payload["capabilities"])
	_, err := s.db.ExecContext(ctx, `
		UPDATE node_agents
		SET status=?, version=?, capabilities_json=?, installed_at=COALESCE(installed_at, NOW()), last_seen_at=NOW(),
		    last_ip=?, last_error=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		agentStatusOnline, defaultString(toTrimmedString(payload["version"]), "0.1.0"), string(capabilities), ip, record["id"])
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *agentService) heartbeat(ctx context.Context, record map[string]any, payload map[string]any, ip string) (map[string]any, error) {
	nodeID := int64Value(record["node_id"])
	storedPayload := cloneMap(payload)
	if rawSingle, hasSingle := storedPayload["system_metrics"]; !hasSingle || rawSingle == nil {
		if rawBatch, ok := storedPayload["metrics_batch"].([]any); ok && len(rawBatch) > 0 {
			storedPayload["system_metrics"] = rawBatch[len(rawBatch)-1]
		}
	}
	if curMetrics, hasMetrics := storedPayload["system_metrics"]; hasMetrics && curMetrics != nil {
		s.lastSysMetricsMu.Lock()
		if s.lastSysMetrics == nil {
			s.lastSysMetrics = make(map[int64]any)
		}
		s.lastSysMetrics[nodeID] = curMetrics
		s.lastSysMetricsMu.Unlock()
	} else {
		s.lastSysMetricsMu.RLock()
		prevMetrics := s.lastSysMetrics[nodeID]
		s.lastSysMetricsMu.RUnlock()
		if prevMetrics != nil {
			storedPayload["system_metrics"] = prevMetrics
		}
	}
	delete(storedPayload, "metrics_batch")

	if boolValue(payload["xray_service_message_unchanged"], false) {
		s.lastXrayMsgMu.RLock()
		prev := s.lastXrayMsg[nodeID]
		s.lastXrayMsgMu.RUnlock()
		if prev != "" {
			storedPayload["xray_service_message_base64"] = prev
		}
	} else if rawXrayMsg := toString(payload["xray_service_message_base64"]); rawXrayMsg != "" {
		s.lastXrayMsgMu.Lock()
		if s.lastXrayMsg == nil {
			s.lastXrayMsg = make(map[int64]string)
		}
		s.lastXrayMsg[nodeID] = rawXrayMsg
		s.lastXrayMsgMu.Unlock()
	}

	lastPayload, _ := json.Marshal(storedPayload)
	version := defaultString(toTrimmedString(payload["version"]), defaultString(toString(record["version"]), "0.1.0"))
	serviceStatus := defaultString(toTrimmedString(payload["service_status"]), "unknown")
	totalRX := maxInt64(int64Value(payload["total_rx"]), 0)
	totalTX := maxInt64(int64Value(payload["total_tx"]), 0)
	userCount := maxInt(intValue(payload["user_count"]), 0)
	onlineCount := maxInt(intValue(payload["online_count"]), 0)

	var err error
	if boolValue(payload["service_message_unchanged"], false) {
		_, err = s.db.ExecContext(ctx, `
			UPDATE node_agents
			SET status=?, version=?, last_seen_at=NOW(), last_ip=?, last_error=NULL, last_service_status=?,
			    last_total_rx=?, last_total_tx=?, last_user_count=?, last_online_count=?, last_payload_json=?, updated_at=CURRENT_TIMESTAMP
			WHERE id=?`,
			agentStatusOnline, version, ip, serviceStatus, totalRX, totalTX, userCount, onlineCount, string(lastPayload), record["id"])
	} else {
		serviceMessage := decodeBase64Field(toString(payload["service_message_base64"]))
		_, err = s.db.ExecContext(ctx, `
			UPDATE node_agents
			SET status=?, version=?, last_seen_at=NOW(), last_ip=?, last_error=NULL, last_service_status=?, last_service_message=?,
			    last_total_rx=?, last_total_tx=?, last_user_count=?, last_online_count=?, last_payload_json=?, updated_at=CURRENT_TIMESTAMP
			WHERE id=?`,
			agentStatusOnline, version, ip, serviceStatus, serviceMessage, totalRX, totalTX, userCount, onlineCount, string(lastPayload), record["id"])
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *agentService) enqueueTask(ctx context.Context, nodeID int64, opcode int, payload map[string]any, createdBy int64, expiresInSeconds int) (map[string]any, error) {
	agent, err := s.getAgentRecordByNodeID(ctx, nodeID)
	if err != nil || agent == nil {
		return nil, errors.New("节点 Agent 尚未注册")
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payloadJSON, _ := json.Marshal(payload)
	if len(payload) == 0 {
		payloadJSON = []byte(`{}`)
	}
	if expiresInSeconds < 10 {
		expiresInSeconds = 120
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO agent_tasks (node_id, agent_id, opcode, payload_json, status, created_by, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		nodeID, agent["agent_id"], opcode, string(payloadJSON), taskStatusPending, nullIfZero(createdBy), time.Now().Add(time.Duration(expiresInSeconds)*time.Second).Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, err
	}
	taskID, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	s.notifyPollWaiters(toString(agent["agent_id"]))
	return s.getTask(ctx, taskID)
}

func (s *agentService) pullTaskWithWait(ctx context.Context, record map[string]any, waitSeconds int) (map[string]any, error) {
	task, err := s.pullTask(ctx, record)
	if err != nil || task != nil || waitSeconds <= 0 {
		return task, err
	}
	if waitSeconds > 20 {
		waitSeconds = 20
	}
	deadline := time.NewTimer(time.Duration(waitSeconds) * time.Second)
	defer deadline.Stop()
	agentID := toString(record["agent_id"])
	nodeID := int64Value(record["node_id"])

	for {
		if s.consumeFastHeartbeatWake(nodeID) {
			return nil, nil
		}
		waitCh, cleanup := s.registerPollWaiter(agentID, nodeID)
		task, err = s.pullTask(ctx, record)
		if err != nil || task != nil {
			cleanup()
			return task, err
		}
		select {
		case <-ctx.Done():
			cleanup()
			return nil, nil
		case <-deadline.C:
			cleanup()
			return nil, nil
		case <-waitCh:
			cleanup()
			if s.consumeFastHeartbeatWake(nodeID) {
				return nil, nil
			}
		}
	}
}

func (s *agentService) pullTask(ctx context.Context, record map[string]any) (map[string]any, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, node_id, agent_id, opcode, payload_json, status, created_by, exit_code, output_text, result_json, error_message, expires_at, started_at, finished_at, created_at, updated_at
		FROM agent_tasks
		WHERE node_id = ? AND agent_id = ? AND status = ? AND (expires_at IS NULL OR expires_at >= NOW())
		ORDER BY id ASC LIMIT 1`, record["node_id"], record["agent_id"], taskStatusPending)
	task, err := s.scanTask(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}

	res, err := s.db.ExecContext(ctx, `UPDATE agent_tasks SET status=?, started_at=NOW(), updated_at=CURRENT_TIMESTAMP WHERE id=? AND status=?`, taskStatusRunning, task["id"], taskStatusPending)
	if err != nil {
		return nil, err
	}
	if affected, affErr := res.RowsAffected(); affErr == nil && affected == 0 {
		return nil, nil
	}
	return map[string]any{
		"id":           task["id"],
		"opcode":       task["opcode"],
		"opcode_label": opcodeLabel(intValue(task["opcode"])),
		"payload":      task["payload_json"],
	}, nil
}

func (s *agentService) completeTask(ctx context.Context, record map[string]any, taskID int64, payload map[string]any) (map[string]any, error) {
	task, err := s.getTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if int64Value(task["node_id"]) != int64Value(record["node_id"]) {
		return nil, errors.New("任务不属于当前 Agent")
	}

	status := taskStatusDone
	if toTrimmedString(payload["status"]) == "error" {
		status = taskStatusError
	}
	output := decodeBase64Field(toString(payload["output_base64"]))
	errorMessage := decodeBase64Field(toString(payload["error_message_base64"]))
	resultPayload := decodeJSONBase64Field(toString(payload["result_base64"]))
	resultJSON, _ := json.Marshal(resultPayload)
	exitCode := intValue(payload["exit_code"])
	if status == taskStatusDone && exitCode == 0 {
		exitCode = 0
	} else if exitCode == 0 {
		exitCode = 1
	}

	_, err = s.db.ExecContext(ctx, `
		UPDATE agent_tasks
		SET status=?, exit_code=?, output_text=?, result_json=?, error_message=?, finished_at=NOW(), updated_at=CURRENT_TIMESTAMP
		WHERE id=?`, status, exitCode, output, string(resultJSON), nullIfEmpty(errorMessage), taskID)
	if err != nil {
		return nil, err
	}
	if status == taskStatusError {
		_, _ = s.db.ExecContext(ctx, `UPDATE node_agents SET status=?, last_error=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, agentStatusError, defaultString(errorMessage, "Agent 任务执行失败"), record["id"])
	}
	s.notifyTaskWaiters(taskID)
	return map[string]any{"ok": true}, nil
}

func (s *agentService) waitForTask(ctx context.Context, taskID int64, timeoutSeconds int) (map[string]any, error) {
	if timeoutSeconds < 1 {
		timeoutSeconds = 20
	}
	deadline := time.NewTimer(time.Duration(timeoutSeconds) * time.Second)
	defer deadline.Stop()
	fallbackTicker := time.NewTicker(time.Second)
	defer fallbackTicker.Stop()

	for {
		waitCh, cleanup := s.registerTaskWaiter(taskID)
		task, err := s.getTask(ctx, taskID)
		if err != nil {
			cleanup()
			return nil, err
		}
		status := toString(task["status"])
		if status == taskStatusDone || status == taskStatusError {
			cleanup()
			return task, nil
		}

		select {
		case <-ctx.Done():
			cleanup()
			return nil, ctx.Err()
		case <-deadline.C:
			cleanup()
			return nil, errors.New("等待 Agent 响应超时，请稍后刷新节点状态后重试")
		case <-waitCh:
			cleanup()
		case <-fallbackTicker.C:
			cleanup()
		}
	}
}

func (s *agentService) getTask(ctx context.Context, taskID int64) (map[string]any, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, node_id, agent_id, opcode, payload_json, status, created_by, exit_code, output_text, result_json,
		       error_message, expires_at, started_at, finished_at, created_at, updated_at
		FROM agent_tasks WHERE id = ? LIMIT 1`, taskID)
	return s.scanTask(row)
}

func (s *agentService) buildTaskResult(task map[string]any, command string) map[string]any {
	exitCode := intValue(task["exit_code"])
	status := toString(task["status"])
	if status == taskStatusDone && exitCode == 0 {
		exitCode = 0
	} else if exitCode == 0 {
		exitCode = 1
	}
	return map[string]any{
		"command":    command,
		"output":     defaultString(toString(task["output_text"]), toString(task["error_message"])),
		"exitCode":   exitCode,
		"payload":    mapValue(task["result_json"]),
		"taskStatus": status,
	}
}

func (s *agentService) markAgentOfflineByNodeID(ctx context.Context, nodeID int64, reason string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE node_agents SET status=?, last_error=?, updated_at=CURRENT_TIMESTAMP WHERE node_id=?`, agentStatusOffline, nullIfEmpty(reason), nodeID)
}

func opcodeLabel(opcode int) string {
	switch opcode {
	case opcodeRestartHY2:
		return "重启 hy2"
	case opcodeStopHY2:
		return "停止 hy2"
	case opcodeStartHY2:
		return "启动 hy2"
	case opcodeStatusHY2:
		return "查询 hy2 状态"
	case opcodeFetchLogs:
		return "获取节点日志"
	case opcodeFetchOnline:
		return "获取在线连接"
	case opcodeFetchStreams:
		return "获取连接详情"
	case opcodeFetchUserTraffic:
		return "获取用户流量"
	case opcodeSyncTrafficClear:
		return "同步并清空流量"
	case opcodeWriteConfig:
		return "下发并应用配置"
	case opcodeRestartAgent:
		return "重启 Agent"
	case opcodeKickClients:
		return "踢下线用户"
	case opcodeSyncLocalAuth:
		return "同步本地鉴权"
	case opcodeApplyXrayConfig:
		return "下发 Xray 配置"
	case opcodeFetchXrayStats:
		return "获取 Xray 流量"
	case opcodeUninstallRuntime:
		return "卸载运行时"
	default:
		return "未知任务"
	}
}

func (s *agentService) scanAgentRecord(scanner interface{ Scan(...any) error }) (map[string]any, error) {
	var (
		id                      int64
		nodeID                  int64
		agentID                 string
		sharedSecret            string
		status                  string
		version                 string
		capabilitiesJSON        sql.NullString
		reportIntervalSeconds   int
		taskPollIntervalSeconds int
		installedAt             sql.NullTime
		lastSeenAt              sql.NullTime
		lastIP                  sql.NullString
		lastError               sql.NullString
		lastServiceStatus       sql.NullString
		lastServiceMessage      sql.NullString
		lastTotalRX             int64
		lastTotalTX             int64
		lastUserCount           int64
		lastOnlineCount         int64
		lastPayloadJSON         sql.NullString
		createdAt               time.Time
		updatedAt               time.Time
	)
	err := scanner.Scan(&id, &nodeID, &agentID, &sharedSecret, &status, &version, &capabilitiesJSON, &reportIntervalSeconds, &taskPollIntervalSeconds, &installedAt, &lastSeenAt, &lastIP, &lastError, &lastServiceStatus, &lastServiceMessage, &lastTotalRX, &lastTotalTX, &lastUserCount, &lastOnlineCount, &lastPayloadJSON, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	decryptedSecret, err := DecryptValue(sharedSecret, *s.cfg)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":                         id,
		"node_id":                    nodeID,
		"agent_id":                   agentID,
		"shared_secret":              decryptedSecret,
		"status":                     status,
		"version":                    version,
		"capabilities_json":          decodeJSONColumn(capabilitiesJSON),
		"report_interval_seconds":    reportIntervalSeconds,
		"task_poll_interval_seconds": taskPollIntervalSeconds,
		"installed_at":               nullTimeValue(installedAt),
		"last_seen_at":               nullTimeValue(lastSeenAt),
		"last_ip":                    nullStringValue(lastIP),
		"last_error":                 nullStringValue(lastError),
		"last_service_status":        nullStringValue(lastServiceStatus),
		"last_service_message":       nullStringValue(lastServiceMessage),
		"last_total_rx":              lastTotalRX,
		"last_total_tx":              lastTotalTX,
		"last_user_count":            lastUserCount,
		"last_online_count":          lastOnlineCount,
		"last_payload_json":          decodeJSONColumn(lastPayloadJSON),
		"created_at":                 formatTime(createdAt),
		"updated_at":                 formatTime(updatedAt),
	}, nil
}

func (s *agentService) scanTask(scanner interface{ Scan(...any) error }) (map[string]any, error) {
	var (
		id           int64
		nodeID       int64
		agentID      string
		opcode       int
		payloadJSON  sql.NullString
		status       string
		createdBy    sql.NullInt64
		exitCode     sql.NullInt64
		outputText   sql.NullString
		resultJSON   sql.NullString
		errorMessage sql.NullString
		expiresAt    sql.NullTime
		startedAt    sql.NullTime
		finishedAt   sql.NullTime
		createdAt    time.Time
		updatedAt    time.Time
	)
	err := scanner.Scan(&id, &nodeID, &agentID, &opcode, &payloadJSON, &status, &createdBy, &exitCode, &outputText, &resultJSON, &errorMessage, &expiresAt, &startedAt, &finishedAt, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":            id,
		"node_id":       nodeID,
		"agent_id":      agentID,
		"opcode":        opcode,
		"payload_json":  decodeJSONColumn(payloadJSON),
		"status":        status,
		"created_by":    createdBy.Int64,
		"exit_code":     exitCode.Int64,
		"output_text":   nullStringValue(outputText),
		"result_json":   decodeJSONColumn(resultJSON),
		"error_message": nullStringValue(errorMessage),
		"expires_at":    nullTimeValue(expiresAt),
		"started_at":    nullTimeValue(startedAt),
		"finished_at":   nullTimeValue(finishedAt),
		"created_at":    formatTime(createdAt),
		"updated_at":    formatTime(updatedAt),
	}, nil
}

func decodeBase64Field(value string) string {
	if value == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return ""
	}
	return string(decoded)
}

func decodeJSONBase64Field(value string) map[string]any {
	text := decodeBase64Field(value)
	if strings.TrimSpace(text) == "" {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		return map[string]any{}
	}
	return data
}

func decodeJSONColumn(value any) map[string]any {
	switch typed := value.(type) {
	case sql.NullString:
		if !typed.Valid || strings.TrimSpace(typed.String) == "" {
			return map[string]any{}
		}
		return decodeJSONString(typed.String)
	case string:
		return decodeJSONString(typed)
	default:
		return map[string]any{}
	}
}

func decodeJSONString(value string) map[string]any {
	var data map[string]any
	if err := json.Unmarshal([]byte(value), &data); err != nil {
		return map[string]any{}
	}
	return data
}

func nullIfEmpty(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullIfZero(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

func mapValue(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}

func int64Value(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	default:
		return 0
	}
}

func maxInt64(value int64, fallback int64) int64 {
	if value < fallback {
		return fallback
	}
	return value
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
