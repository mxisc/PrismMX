package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const udpBufferSysctlPath = "/etc/sysctl.d/99-prismmx-udp-buffer.conf"
const legacyUDPBufferSysctlPath = "/etc/sysctl.d/99-mxinhy-udp-buffer.conf"

type portHopConfig struct {
	Enabled    bool   `json:"enabled"`
	PortRange  string `json:"port_range"`
	ListenPort int    `json:"listen_port"`
}

func normalizeAgentUDPBufferMB(mb int) int {
	switch mb {
	case 0, 8, 16, 32, 64:
		return mb
	default:
		return 0
	}
}

func parseAgentPortHopRange(raw string, listenPort int) (int, int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || listenPort < 1 || listenPort > 65535 {
		return 0, 0, false
	}
	parts := strings.Split(trimmed, "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	end, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || start < 1024 || end > 65535 || start >= end {
		return 0, 0, false
	}
	if start <= listenPort && listenPort <= end {
		return 0, 0, false
	}
	return start, end, true
}

func normalizeAgentPortHop(cfg portHopConfig) portHopConfig {
	if !cfg.Enabled {
		return portHopConfig{Enabled: false, PortRange: "", ListenPort: cfg.ListenPort}
	}
	start, end, ok := parseAgentPortHopRange(cfg.PortRange, cfg.ListenPort)
	if !ok {
		return portHopConfig{Enabled: false, PortRange: "", ListenPort: cfg.ListenPort}
	}
	return portHopConfig{
		Enabled:    true,
		PortRange:  fmt.Sprintf("%d-%d", start, end),
		ListenPort: cfg.ListenPort,
	}
}

func persistAgentConfigField(path string, key string, value any) error {
	if !filepath.IsAbs(path) {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	payload[key] = encoded
	updated, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tmpPath := path + "." + key + ".tmp"
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if err := os.WriteFile(tmpPath, updated, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (a *agent) applyUDPBuffer(mb int) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	return applyUDPBufferWith(mb, udpBufferSysctlPath, runCommand)
}

func applyUDPBufferWith(mb int, sysctlPath string, run func(string) (string, error)) error {
	normalized := normalizeAgentUDPBufferMB(mb)
	if normalized == 0 {
		_ = os.Remove(legacyUDPBufferSysctlPath)
		if err := os.Remove(sysctlPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	bytes := normalized * 1024 * 1024
	if err := os.MkdirAll(filepath.Dir(sysctlPath), 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf("# Managed by prismmx-agent\nnet.core.rmem_max=%d\nnet.core.wmem_max=%d\n", bytes, bytes)
	if err := os.WriteFile(sysctlPath, []byte(content), 0o644); err != nil {
		return err
	}
	_ = os.Remove(legacyUDPBufferSysctlPath)
	_, err := run("sysctl -p " + shellQuote(sysctlPath))
	return err
}

func (a *agent) updateUDPBuffer(nextMB int) error {
	return a.updateUDPBufferWith(nextMB, a.applyUDPBuffer)
}

func (a *agent) updateUDPBufferWith(nextMB int, apply func(int) error) error {
	target := normalizeAgentUDPBufferMB(nextMB)
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	if normalizeAgentUDPBufferMB(a.cfg.UDPBufferMB) == target {
		return nil
	}
	if err := apply(target); err != nil {
		return err
	}
	if err := persistAgentConfigField(a.cfg.AgentConfigPath, "udp_buffer_mb", target); err != nil {
		return err
	}
	a.cfg.UDPBufferMB = target
	if target == 0 {
		writeLog("info", "UDP buffer configuration reset to system default from panel")
	} else {
		writeLog("info", "UDP buffer synchronized from panel: %d MB", target)
	}
	return nil
}

func buildPortHopCleanupScript() string {
	return strings.Join([]string{
		"if command -v nft >/dev/null 2>&1; then nft delete table inet prismmx_hop 2>/dev/null || true; nft delete table inet mxinhy_hop 2>/dev/null || true; fi",
		"for tool in iptables ip6tables; do if command -v $tool >/dev/null 2>&1; then for chain in PRISMMX_HOP MXINHY_HOP; do while $tool -t nat -D PREROUTING -j $chain 2>/dev/null; do :; done; $tool -t nat -F $chain 2>/dev/null || true; $tool -t nat -X $chain 2>/dev/null || true; done; fi; done",
	}, "; ")
}

func buildPortHopApplyScript(cfg portHopConfig) string {
	normalized := normalizeAgentPortHop(cfg)
	cleanup := buildPortHopCleanupScript()
	if !normalized.Enabled {
		return cleanup
	}
	start, end, ok := parseAgentPortHopRange(normalized.PortRange, normalized.ListenPort)
	if !ok {
		return cleanup
	}
	nftBlock := fmt.Sprintf(
		"printf 'table inet prismmx_hop {\\n  chain prerouting {\\n    type nat hook prerouting priority dstnat; policy accept;\\n    udp dport %d-%d redirect to :%d\\n  }\\n}\\n' | nft -f -",
		start, end, normalized.ListenPort,
	)
	iptBlock := fmt.Sprintf(
		"applied=0; for tool in iptables ip6tables; do if command -v $tool >/dev/null 2>&1; then if $tool -t nat -N PRISMMX_HOP 2>/dev/null && $tool -t nat -A PRISMMX_HOP -p udp --dport %d:%d -j REDIRECT --to-ports %d && $tool -t nat -A PREROUTING -j PRISMMX_HOP; then applied=1; fi; fi; done; [ \"$applied\" -eq 1 ]",
		start, end, normalized.ListenPort,
	)
	return fmt.Sprintf("set -e; %s; if command -v nft >/dev/null 2>&1 && %s; then :; else %s; fi", cleanup, nftBlock, iptBlock)
}

func (a *agent) applyPortHop(cfg portHopConfig) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	return applyPortHopWith(cfg, runCommand)
}

func applyPortHopWith(cfg portHopConfig, run func(string) (string, error)) error {
	script := buildPortHopApplyScript(cfg)
	_, err := run(script)
	return err
}

func (a *agent) updatePortHop(next portHopConfig) error {
	return a.updatePortHopWith(next, a.applyPortHop)
}

func (a *agent) updatePortHopWith(next portHopConfig, apply func(portHopConfig) error) error {
	target := normalizeAgentPortHop(next)
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	if normalizeAgentPortHop(a.cfg.PortHop) == target {
		return nil
	}
	if err := apply(target); err != nil {
		return err
	}
	if err := persistAgentConfigField(a.cfg.AgentConfigPath, "port_hop", target); err != nil {
		return err
	}
	a.cfg.PortHop = target
	if target.Enabled {
		writeLog("info", "port hopping synchronized from panel: %s -> :%d", target.PortRange, target.ListenPort)
	} else {
		writeLog("info", "port hopping disabled from panel; forwarding rules cleaned")
	}
	return nil
}
