package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *agent) serviceStopPath() string {
	return a.cfg.AgentConfigPath + ".service-stopped"
}

func (a *agent) setServiceStopped(stopped bool) error {
	path := a.serviceStopPath()
	if stopped {
		return os.WriteFile(path, []byte("stopped\n"), 0600)
	}
	return os.WriteFile(path, []byte("running\n"), 0600)
}

func watchdogInterval(seconds int) time.Duration {
	if seconds < 5 || seconds > 3600 {
		seconds = 30
	}
	return time.Duration(seconds) * time.Second
}

func (a *agent) watchdogSignalChan() chan struct{} {
	a.watchdogMu.Lock()
	defer a.watchdogMu.Unlock()
	if a.watchdogNotifyCh == nil {
		a.watchdogNotifyCh = make(chan struct{}, 1)
	}
	return a.watchdogNotifyCh
}

func (a *agent) getWatchdogInterval() time.Duration {
	a.watchdogMu.Lock()
	seconds := a.cfg.WatchdogIntervalSeconds
	a.watchdogMu.Unlock()
	return watchdogInterval(seconds)
}

func (a *agent) updateWatchdogInterval(nextSeconds int) error {
	target := int(watchdogInterval(nextSeconds) / time.Second)
	if int(a.getWatchdogInterval()/time.Second) == target {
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
		encoded, err := json.Marshal(target)
		if err != nil {
			return err
		}
		payload["watchdog_interval_seconds"] = encoded
		updated, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		tmpPath := path + ".watchdog-tmp"
		defer func() {
			_ = os.Remove(tmpPath)
		}()
		if err := os.WriteFile(tmpPath, updated, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			return err
		}
	}

	a.watchdogMu.Lock()
	a.cfg.WatchdogIntervalSeconds = target
	ch := a.watchdogNotifyCh
	a.watchdogMu.Unlock()

	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	writeLog("info", "watchdog interval synchronized from panel: %ds", target)
	return nil
}

func (a *agent) runServiceWatchdog(ctx context.Context) {
	a.runServiceWatchdogWith(ctx, a.recoverService)
}

func (a *agent) runServiceWatchdogWith(ctx context.Context, check func()) {
	notifyCh := a.watchdogSignalChan()
	check()
	ticker := time.NewTicker(a.getWatchdogInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check()
		case <-notifyCh:
			ticker.Reset(a.getWatchdogInterval())
			check()
		}
	}
}

func (a *agent) recoverService() {
	a.recoverServiceWith(runCommand)
}

func (a *agent) recoverServiceWith(run func(string) (string, error)) {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	a.mu.Lock()
	skip := a.selfUninstalling || a.selfUpgrading
	a.mu.Unlock()
	if skip || !filepath.IsAbs(a.cfg.AgentConfigPath) {
		return
	}
	intent, err := os.ReadFile(a.serviceStopPath())
	if (err != nil && !os.IsNotExist(err)) || (err == nil && strings.TrimSpace(string(intent)) != "running") {
		return // Fail closed when operator intent cannot be read.
	}
	recovered := false
	for _, unit := range a.serviceUnits() {
		status, _ := run("systemctl is-active " + shellQuote(unit))
		status = strings.TrimSpace(status)
		if status != "inactive" && status != "failed" {
			continue // Do not interrupt transitions or start a missing/unknown unit.
		}
		if _, err := run("systemctl start " + shellQuote(unit)); err != nil {
			writeLog("warn", "服务自动恢复失败，将在下一检查周期重试")
			continue
		}
		recovered = true
	}
	if recovered {
		writeLog("info", "已尝试自动恢复停止运行的服务")
	}
}
