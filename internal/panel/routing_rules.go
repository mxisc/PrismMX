package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	routingScopeGlobal = "global"
	routingScopeUser   = "user"

	routingTierForce  = "force"
	routingTierNormal = "normal"

	routingMatchDomain        = "DOMAIN"
	routingMatchDomainSuffix  = "DOMAIN-SUFFIX"
	routingMatchDomainKeyword = "DOMAIN-KEYWORD"
	routingMatchIPCIDR        = "IP-CIDR"
	routingMatchIPCIDR6       = "IP-CIDR6"

	routingActionProxy  = "PROXY"
	routingActionDirect = "DIRECT"
	routingActionReject = "REJECT"

	routingModeAll     = "all"
	routingModeForce   = "force"
	routingModeOff     = "off"
	routingModeMinimal = "minimal"
)

type routingRuleRecord struct {
	ID        int64     `json:"id"`
	Scope     string    `json:"scope"`
	Username  string    `json:"username"`
	Tier      string    `json:"tier"`
	MatchType string    `json:"match_type"`
	Pattern   string    `json:"pattern"`
	Action    string    `json:"action"`
	Priority  int       `json:"priority"`
	Enabled   bool      `json:"enabled"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"-"`
	UpdatedAt time.Time `json:"-"`
}

type routingRuleSettings struct {
	DefaultAction       string `json:"default_action"`
	BypassPrivate       bool   `json:"bypass_private"`
	UpdateIntervalHours int    `json:"update_interval_hours"`
}

type routingRuleConflict struct {
	Kind      string `json:"kind"`
	Message   string `json:"message"`
	MatchType string `json:"match_type"`
	Pattern   string `json:"pattern"`
	WinnerID  int64  `json:"winner_id,omitempty"`
	LoserID   int64  `json:"loser_id,omitempty"`
}

type routingRuleInput struct {
	Scope     string
	Username  string
	Tier      string
	MatchType string
	Pattern   string
	Action    string
	Priority  int
	Enabled   bool
	Note      string
}

type routingRulesService struct {
	db       *sql.DB
	settings *systemSettingsStore
}

func newRoutingRulesService(db *sql.DB, settings *systemSettingsStore) *routingRulesService {
	return &routingRulesService{db: db, settings: settings}
}

func defaultRoutingRuleSettings() routingRuleSettings {
	return routingRuleSettings{
		DefaultAction:       routingActionProxy,
		BypassPrivate:       true,
		UpdateIntervalHours: 24,
	}
}

func normalizeRoutingScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", routingScopeGlobal:
		return routingScopeGlobal, nil
	case routingScopeUser:
		return routingScopeUser, nil
	default:
		return "", errors.New("规则作用域无效")
	}
}

func normalizeRoutingTier(raw string, scope string) (string, error) {
	if scope == routingScopeUser {
		return routingTierNormal, nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", routingTierNormal:
		return routingTierNormal, nil
	case routingTierForce:
		return routingTierForce, nil
	default:
		return "", errors.New("规则层级无效")
	}
}

func normalizeRoutingMatchType(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "", routingMatchDomainSuffix:
		return routingMatchDomainSuffix, nil
	case routingMatchDomain:
		return routingMatchDomain, nil
	case routingMatchDomainKeyword:
		return routingMatchDomainKeyword, nil
	case routingMatchIPCIDR:
		return routingMatchIPCIDR, nil
	case routingMatchIPCIDR6:
		return routingMatchIPCIDR6, nil
	default:
		return "", errors.New("不支持的匹配类型")
	}
}

func normalizeRoutingAction(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "", routingActionDirect:
		return routingActionDirect, nil
	case routingActionProxy:
		return routingActionProxy, nil
	case routingActionReject:
		return routingActionReject, nil
	default:
		return "", errors.New("不支持的分流动作")
	}
}

func normalizeRoutingDefaultAction(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case routingActionDirect:
		return routingActionDirect
	default:
		return routingActionProxy
	}
}

func normalizeRoutingMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case routingModeForce:
		return routingModeForce
	case routingModeOff, routingModeMinimal:
		return routingModeOff
	default:
		return routingModeAll
	}
}

func normalizeRoutingPattern(matchType string, raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.ContainsAny(value, ", \t\r\n") {
		return "", errors.New("匹配内容不能为空且不能包含空格或逗号")
	}
	switch matchType {
	case routingMatchDomain, routingMatchDomainSuffix:
		value = strings.Trim(strings.ToLower(value), ".")
		if value == "" || strings.Contains(value, "..") || strings.ContainsAny(value, "/*?\"'\\") {
			return "", errors.New("域名格式无效")
		}
		if matchType == routingMatchDomain && !strings.Contains(value, ".") {
			return "", errors.New("精确域名格式无效")
		}
		return value, nil
	case routingMatchDomainKeyword:
		value = strings.ToLower(value)
		if strings.ContainsAny(value, "\"'\\") {
			return "", errors.New("关键词不能包含引号或反斜杠")
		}
		return value, nil
	case routingMatchIPCIDR:
		if ip := net.ParseIP(value); ip != nil {
			ip4 := ip.To4()
			if ip4 == nil {
				return "", errors.New("IP-CIDR 需要填写 IPv4 地址或网段")
			}
			return ip4.String() + "/32", nil
		}
		ip, network, err := net.ParseCIDR(value)
		if err != nil || ip.To4() == nil {
			return "", errors.New("IP-CIDR 格式无效")
		}
		return network.String(), nil
	case routingMatchIPCIDR6:
		if ip := net.ParseIP(value); ip != nil {
			if ip.To4() != nil {
				return "", errors.New("IP-CIDR6 需要填写 IPv6 地址或网段")
			}
			return ip.String() + "/128", nil
		}
		ip, network, err := net.ParseCIDR(value)
		if err != nil || ip.To4() != nil {
			return "", errors.New("IP-CIDR6 格式无效")
		}
		return network.String(), nil
	default:
		return "", errors.New("不支持的匹配类型")
	}
}

func normalizeRoutingRuleInput(payload map[string]any) (routingRuleInput, error) {
	scope, err := normalizeRoutingScope(toString(payload["scope"]))
	if err != nil {
		return routingRuleInput{}, err
	}
	username := strings.TrimSpace(toString(payload["username"]))
	if scope == routingScopeGlobal {
		username = ""
	} else if username == "" {
		return routingRuleInput{}, errors.New("用户级规则必须指定用户名")
	}
	tier, err := normalizeRoutingTier(toString(payload["tier"]), scope)
	if err != nil {
		return routingRuleInput{}, err
	}
	matchType, err := normalizeRoutingMatchType(toString(payload["match_type"]))
	if err != nil {
		return routingRuleInput{}, err
	}
	pattern, err := normalizeRoutingPattern(matchType, toString(payload["pattern"]))
	if err != nil {
		return routingRuleInput{}, err
	}
	action, err := normalizeRoutingAction(toString(payload["action"]))
	if err != nil {
		return routingRuleInput{}, err
	}
	priority := 100
	if _, exists := payload["priority"]; exists {
		priority = boundedInt(toString(payload["priority"]), 1, 9999, 100)
		if v := intValue(payload["priority"]); v >= 1 && v <= 9999 {
			priority = v
		}
	}
	enabled := true
	if _, exists := payload["enabled"]; exists {
		enabled = boolValue(payload["enabled"], true)
	}
	note := strings.TrimSpace(toString(payload["note"]))
	if len(note) > 255 {
		note = note[:255]
	}
	return routingRuleInput{
		Scope:     scope,
		Username:  username,
		Tier:      tier,
		MatchType: matchType,
		Pattern:   pattern,
		Action:    action,
		Priority:  priority,
		Enabled:   enabled,
		Note:      note,
	}, nil
}

func routingLayerRank(rule routingRuleRecord) int {
	if rule.Scope == routingScopeGlobal && rule.Tier == routingTierForce {
		return 1
	}
	if rule.Scope == routingScopeUser {
		return 2
	}
	return 3
}

func routingMatchSpecificity(matchType string) int {
	switch matchType {
	case routingMatchDomain:
		return 1
	case routingMatchIPCIDR, routingMatchIPCIDR6:
		return 2
	case routingMatchDomainSuffix:
		return 3
	case routingMatchDomainKeyword:
		return 4
	default:
		return 5
	}
}

func compareRoutingRulePriority(a, b routingRuleRecord) bool {
	if a.Enabled != b.Enabled {
		return a.Enabled
	}
	ra, rb := routingLayerRank(a), routingLayerRank(b)
	if ra != rb {
		return ra < rb
	}
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	sa, sb := routingMatchSpecificity(a.MatchType), routingMatchSpecificity(b.MatchType)
	if sa != sb {
		return sa < sb
	}
	if len(a.Pattern) != len(b.Pattern) {
		return len(a.Pattern) > len(b.Pattern)
	}
	if a.Pattern != b.Pattern {
		return a.Pattern < b.Pattern
	}
	return a.ID < b.ID
}

func resolveEffectiveRoutingRules(rules []routingRuleRecord, username string) ([]routingRuleRecord, []routingRuleConflict) {
	trimmedUser := strings.TrimSpace(username)
	candidates := make([]routingRuleRecord, 0, len(rules))
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if rule.Scope == routingScopeUser && (trimmedUser == "" || rule.Username != trimmedUser) {
			continue
		}
		candidates = append(candidates, rule)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return compareRoutingRulePriority(candidates[i], candidates[j])
	})

	type matchKey struct {
		matchType string
		pattern   string
	}
	winnerByKey := make(map[matchKey]routingRuleRecord, len(candidates))
	effective := make([]routingRuleRecord, 0, len(candidates))
	conflicts := make([]routingRuleConflict, 0)

	for _, rule := range candidates {
		key := matchKey{matchType: rule.MatchType, pattern: rule.Pattern}
		if winner, exists := winnerByKey[key]; exists {
			if winner.Scope == routingScopeGlobal && winner.Tier == routingTierForce && rule.Scope == routingScopeUser {
				conflicts = append(conflicts, routingRuleConflict{
					Kind:      "force_override_blocked",
					Message:   fmt.Sprintf("用户 %s 的 %s(%s -> %s) 被全局强制规则（%s）覆盖", rule.Username, rule.MatchType, rule.Pattern, rule.Action, winner.Action),
					MatchType: rule.MatchType,
					Pattern:   rule.Pattern,
					WinnerID:  winner.ID,
					LoserID:   rule.ID,
				})
			} else if winner.Scope == routingScopeUser && rule.Scope == routingScopeGlobal && winner.Action != rule.Action {
				conflicts = append(conflicts, routingRuleConflict{
					Kind:      "user_override_applied",
					Message:   fmt.Sprintf("用户 %s 的 %s(%s -> %s) 已覆盖全局推荐规则（%s）", winner.Username, rule.MatchType, rule.Pattern, winner.Action, rule.Action),
					MatchType: rule.MatchType,
					Pattern:   rule.Pattern,
					WinnerID:  winner.ID,
					LoserID:   rule.ID,
				})
			}
			continue
		}
		winnerByKey[key] = rule
		effective = append(effective, rule)
	}

	// Detect broad-before-specific shadowing in the final ordered list.
	for i := 0; i < len(effective); i++ {
		broad := effective[i]
		if broad.MatchType != routingMatchDomainSuffix && broad.MatchType != routingMatchDomainKeyword {
			continue
		}
		for j := i + 1; j < len(effective); j++ {
			narrow := effective[j]
			if broad.Action == narrow.Action {
				continue
			}
			if ruleShadows(broad, narrow) {
				conflicts = append(conflicts, routingRuleConflict{
					Kind:      "shadowed_rule",
					Message:   fmt.Sprintf("%s(%s -> %s) 排在更具体的 %s(%s -> %s) 之前，后者可能无法命中", broad.MatchType, broad.Pattern, broad.Action, narrow.MatchType, narrow.Pattern, narrow.Action),
					MatchType: narrow.MatchType,
					Pattern:   narrow.Pattern,
					WinnerID:  broad.ID,
					LoserID:   narrow.ID,
				})
			}
		}
	}

	return effective, conflicts
}

func ruleShadows(broad, narrow routingRuleRecord) bool {
	switch broad.MatchType {
	case routingMatchDomainSuffix:
		if narrow.MatchType != routingMatchDomain && narrow.MatchType != routingMatchDomainSuffix {
			return false
		}
		return narrow.Pattern == broad.Pattern || strings.HasSuffix(narrow.Pattern, "."+broad.Pattern)
	case routingMatchDomainKeyword:
		if narrow.MatchType != routingMatchDomain && narrow.MatchType != routingMatchDomainSuffix && narrow.MatchType != routingMatchDomainKeyword {
			return false
		}
		return strings.Contains(narrow.Pattern, broad.Pattern)
	default:
		return false
	}
}

func formatClashRuleLine(rule routingRuleRecord) string {
	if rule.MatchType == routingMatchIPCIDR || rule.MatchType == routingMatchIPCIDR6 {
		return fmt.Sprintf("  - %s,%s,%s,no-resolve", rule.MatchType, rule.Pattern, rule.Action)
	}
	return fmt.Sprintf("  - %s,%s,%s", rule.MatchType, rule.Pattern, rule.Action)
}

func formatRuleProviderEntry(rule routingRuleRecord) string {
	if rule.MatchType == routingMatchIPCIDR || rule.MatchType == routingMatchIPCIDR6 {
		return fmt.Sprintf("%s,%s,no-resolve", rule.MatchType, rule.Pattern)
	}
	return fmt.Sprintf("%s,%s", rule.MatchType, rule.Pattern)
}

var privateBypassClashLines = []string{
	"  - IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
	"  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
	"  - IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
	"  - IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
	"  - IP-CIDR6,::1/128,DIRECT,no-resolve",
	"  - IP-CIDR6,fc00::/7,DIRECT,no-resolve",
	"  - IP-CIDR6,fe80::/10,DIRECT,no-resolve",
}

func renderClashRuleLines(effective []routingRuleRecord, settings routingRuleSettings, mode string) []string {
	normalizedMode := normalizeRoutingMode(mode)
	if normalizedMode == routingModeOff {
		return []string{"  - MATCH,PROXY"}
	}

	lines := make([]string, 0, len(effective)+len(privateBypassClashLines)+1)
	for _, rule := range effective {
		if normalizedMode == routingModeForce && !(rule.Scope == routingScopeGlobal && rule.Tier == routingTierForce) {
			continue
		}
		lines = append(lines, formatClashRuleLine(rule))
	}
	if settings.BypassPrivate {
		lines = append(lines, privateBypassClashLines...)
	}
	lines = append(lines, "  - MATCH,"+normalizeRoutingDefaultAction(settings.DefaultAction))
	return lines
}

func renderRuleProviderPayload(effective []routingRuleRecord, action string, tier string, format string) string {
	targetAction := strings.ToUpper(strings.TrimSpace(action))
	targetTier := strings.ToLower(strings.TrimSpace(tier))
	entries := make([]string, 0, len(effective))
	seen := make(map[string]struct{}, len(effective))

	for _, rule := range effective {
		if targetAction != "" && targetAction != "ALL" && rule.Action != targetAction {
			continue
		}
		switch targetTier {
		case routingTierForce:
			if !(rule.Scope == routingScopeGlobal && rule.Tier == routingTierForce) {
				continue
			}
		case routingTierNormal:
			if rule.Scope == routingScopeGlobal && rule.Tier == routingTierForce {
				continue
			}
		case routingScopeUser:
			if rule.Scope != routingScopeUser {
				continue
			}
		}
		entry := formatRuleProviderEntry(rule)
		if _, exists := seen[entry]; exists {
			continue
		}
		seen[entry] = struct{}{}
		entries = append(entries, entry)
	}

	if strings.ToLower(strings.TrimSpace(format)) == "text" {
		if len(entries) == 0 {
			return ""
		}
		return strings.Join(entries, "\n") + "\n"
	}

	if len(entries) == 0 {
		return "payload: []\n"
	}
	var builder strings.Builder
	builder.WriteString("payload:\n")
	for _, entry := range entries {
		builder.WriteString("  - " + yamlQuote(entry) + "\n")
	}
	return builder.String()
}

func buildClashRuleProviderSnippet(providers map[string]string, updateHours int) string {
	if updateHours < 1 {
		updateHours = 24
	}
	intervalSeconds := updateHours * 3600
	var builder strings.Builder
	builder.WriteString("rule-providers:\n")
	order := []struct {
		key  string
		name string
	}{
		{key: "force_direct", name: "prismmx-force-direct"},
		{key: "force_proxy", name: "prismmx-force-proxy"},
		{key: "force_reject", name: "prismmx-force-reject"},
		{key: "direct", name: "prismmx-direct"},
		{key: "proxy", name: "prismmx-proxy"},
		{key: "reject", name: "prismmx-reject"},
	}
	for _, item := range order {
		rawURL := strings.TrimSpace(providers[item.key])
		if rawURL == "" {
			continue
		}
		builder.WriteString("  " + item.name + ":\n")
		builder.WriteString("    type: http\n")
		builder.WriteString("    behavior: classical\n")
		builder.WriteString("    format: yaml\n")
		builder.WriteString("    url: " + yamlQuote(rawURL) + "\n")
		builder.WriteString("    path: ./ruleset/" + item.name + ".yaml\n")
		builder.WriteString(fmt.Sprintf("    interval: %d\n", intervalSeconds))
	}
	builder.WriteString("rules:\n")
	builder.WriteString("  - RULE-SET,prismmx-force-reject,REJECT\n")
	builder.WriteString("  - RULE-SET,prismmx-force-direct,DIRECT\n")
	builder.WriteString("  - RULE-SET,prismmx-force-proxy,PROXY\n")
	builder.WriteString("  # 此处可插入你的本地自定义规则\n")
	builder.WriteString("  - RULE-SET,prismmx-reject,REJECT\n")
	builder.WriteString("  - RULE-SET,prismmx-direct,DIRECT\n")
	builder.WriteString("  - RULE-SET,prismmx-proxy,PROXY\n")
	return builder.String()
}

func (s *routingRulesService) getSettings(ctx context.Context) (routingRuleSettings, error) {
	cfg := defaultRoutingRuleSettings()
	if s == nil || s.settings == nil {
		return cfg, nil
	}
	values, err := s.settings.getByPrefix(ctx, "routing_")
	if err != nil {
		return cfg, err
	}
	if v, ok := values[settingRoutingDefaultAction]; ok {
		cfg.DefaultAction = normalizeRoutingDefaultAction(v)
	}
	if v, ok := values[settingRoutingBypassPrivate]; ok {
		cfg.BypassPrivate = boolValue(v, true)
	}
	if v, ok := values[settingRoutingUpdateIntervalHours]; ok {
		cfg.UpdateIntervalHours = boundedInt(v, 1, 720, 24)
	}
	return cfg, nil
}

func (s *routingRulesService) saveSettings(ctx context.Context, payload map[string]any) (routingRuleSettings, error) {
	if s == nil || s.settings == nil {
		return defaultRoutingRuleSettings(), errors.New("设置存储不可用")
	}
	current, err := s.getSettings(ctx)
	if err != nil {
		return current, err
	}
	if _, ok := payload["default_action"]; ok {
		current.DefaultAction = normalizeRoutingDefaultAction(toString(payload["default_action"]))
	}
	if _, ok := payload["bypass_private"]; ok {
		current.BypassPrivate = boolValue(payload["bypass_private"], true)
	}
	if _, ok := payload["update_interval_hours"]; ok {
		hours := boundedInt(toString(payload["update_interval_hours"]), 1, 720, current.UpdateIntervalHours)
		if v := intValue(payload["update_interval_hours"]); v >= 1 && v <= 720 {
			hours = v
		}
		current.UpdateIntervalHours = hours
	}
	if err := s.settings.set(ctx, settingRoutingDefaultAction, current.DefaultAction); err != nil {
		return current, err
	}
	if err := s.settings.set(ctx, settingRoutingBypassPrivate, strconv.FormatBool(current.BypassPrivate)); err != nil {
		return current, err
	}
	if err := s.settings.set(ctx, settingRoutingUpdateIntervalHours, strconv.Itoa(current.UpdateIntervalHours)); err != nil {
		return current, err
	}
	return current, nil
}

func (s *routingRulesService) listAllRules(ctx context.Context) ([]routingRuleRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("数据库不可用")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, scope, username, tier, match_type, pattern, action, priority, enabled, note, created_at, updated_at
		FROM routing_rules
		ORDER BY CASE WHEN scope = 'global' AND tier = 'force' THEN 1 WHEN scope = 'user' THEN 2 ELSE 3 END ASC, priority ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]routingRuleRecord, 0)
	for rows.Next() {
		var item routingRuleRecord
		if scanErr := rows.Scan(
			&item.ID,
			&item.Scope,
			&item.Username,
			&item.Tier,
			&item.MatchType,
			&item.Pattern,
			&item.Action,
			&item.Priority,
			&item.Enabled,
			&item.Note,
			&item.CreatedAt,
			&item.UpdatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	sort.SliceStable(items, func(i, j int) bool {
		return compareRoutingRulePriority(items[i], items[j])
	})
	return items, nil
}

func (s *routingRulesService) listLogicalUsernames(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT u.username
		FROM hysteria_users u
		INNER JOIN server_nodes n ON n.id = u.node_id AND n.deleted_at IS NULL
		ORDER BY u.username ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	usernames := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if strings.TrimSpace(name) != "" {
			usernames = append(usernames, name)
		}
	}
	return usernames, rows.Err()
}

func (s *routingRulesService) presentRulesPayload(ctx context.Context, scopeFilter string, usernameFilter string) (map[string]any, error) {
	allRules, err := s.listAllRules(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return nil, err
	}
	usernames, err := s.listLogicalUsernames(ctx)
	if err != nil {
		return nil, err
	}

	filtered := make([]map[string]any, 0, len(allRules))
	for _, rule := range allRules {
		if scopeFilter != "" && scopeFilter != "all" && rule.Scope != scopeFilter {
			continue
		}
		if usernameFilter != "" && rule.Scope == routingScopeUser && rule.Username != usernameFilter {
			continue
		}
		filtered = append(filtered, presentRoutingRule(rule))
	}

	// Collect conflicts globally and per active user.
	_, conflicts := resolveEffectiveRoutingRules(allRules, usernameFilter)
	if usernameFilter == "" {
		seenUsers := make(map[string]struct{})
		for _, rule := range allRules {
			if rule.Scope != routingScopeUser || rule.Username == "" {
				continue
			}
			if _, ok := seenUsers[rule.Username]; ok {
				continue
			}
			seenUsers[rule.Username] = struct{}{}
			_, userConflicts := resolveEffectiveRoutingRules(allRules, rule.Username)
			conflicts = append(conflicts, userConflicts...)
		}
	}

	return map[string]any{
		"items":     filtered,
		"settings":  settings,
		"conflicts": conflicts,
		"usernames": usernames,
	}, nil
}

func presentRoutingRule(rule routingRuleRecord) map[string]any {
	return map[string]any{
		"id":         rule.ID,
		"scope":      rule.Scope,
		"username":   rule.Username,
		"tier":       rule.Tier,
		"match_type": rule.MatchType,
		"pattern":    rule.Pattern,
		"action":     rule.Action,
		"priority":   rule.Priority,
		"enabled":    rule.Enabled,
		"note":       rule.Note,
		"created_at": formatTime(rule.CreatedAt),
		"updated_at": formatTime(rule.UpdatedAt),
	}
}

func (s *routingRulesService) createRule(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("数据库不可用")
	}
	input, err := normalizeRoutingRuleInput(payload)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO routing_rules (scope, username, tier, match_type, pattern, action, priority, enabled, note)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.Scope, input.Username, input.Tier, input.MatchType, input.Pattern, input.Action, input.Priority, input.Enabled, input.Note,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil, errors.New("同作用域下已存在相同匹配规则")
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.getRuleMap(ctx, id)
}

func (s *routingRulesService) batchCreateRules(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("数据库不可用")
	}

	var inputs []routingRuleInput
	if rawItems, ok := payload["items"].([]any); ok && len(rawItems) > 0 {
		inputs = make([]routingRuleInput, 0, len(rawItems))
		for idx, rawItem := range rawItems {
			itemMap, isMap := rawItem.(map[string]any)
			if !isMap {
				return nil, fmt.Errorf("第 %d 条规则格式无效", idx+1)
			}
			input, err := normalizeRoutingRuleInput(itemMap)
			if err != nil {
				return nil, fmt.Errorf("第 %d 条规则无效：%w", idx+1, err)
			}
			inputs = append(inputs, input)
		}
	} else {
		rawLines := strings.Split(toString(payload["patterns"]), "\n")
		if len(rawLines) == 0 {
			return nil, errors.New("请输入至少一条匹配内容")
		}

		inputs = make([]routingRuleInput, 0, len(rawLines))
		for _, line := range rawLines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			itemPayload := map[string]any{
				"scope":      payload["scope"],
				"username":   payload["username"],
				"tier":       payload["tier"],
				"match_type": payload["match_type"],
				"pattern":    trimmed,
				"action":     payload["action"],
				"priority":   payload["priority"],
				"enabled":    payload["enabled"],
				"note":       payload["note"],
			}
			input, err := normalizeRoutingRuleInput(itemPayload)
			if err != nil {
				return nil, fmt.Errorf("规则「%s」无效：%w", trimmed, err)
			}
			inputs = append(inputs, input)
		}
	}
	if len(inputs) == 0 {
		return nil, errors.New("请输入至少一条有效匹配内容")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	created := 0
	updated := 0
	for _, input := range inputs {
		res, execErr := tx.ExecContext(ctx, `
			INSERT INTO routing_rules (scope, username, tier, match_type, pattern, action, priority, enabled, note)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE
				tier = VALUES(tier),
				action = VALUES(action),
				priority = VALUES(priority),
				enabled = VALUES(enabled),
				note = VALUES(note),
				updated_at = CURRENT_TIMESTAMP`,
			input.Scope, input.Username, input.Tier, input.MatchType, input.Pattern, input.Action, input.Priority, input.Enabled, input.Note,
		)
		if execErr != nil {
			return nil, execErr
		}
		affected, _ := res.RowsAffected()
		if affected == 1 {
			created++
		} else if affected == 2 {
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total":   len(inputs),
		"created": created,
		"updated": updated,
	}, nil
}

func (s *routingRulesService) updateRule(ctx context.Context, id int64, payload map[string]any) (map[string]any, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("数据库不可用")
	}
	if id < 1 {
		return nil, errors.New("规则不存在")
	}
	input, err := normalizeRoutingRuleInput(payload)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE routing_rules
		SET scope = ?, username = ?, tier = ?, match_type = ?, pattern = ?, action = ?, priority = ?, enabled = ?, note = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		input.Scope, input.Username, input.Tier, input.MatchType, input.Pattern, input.Action, input.Priority, input.Enabled, input.Note, id,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil, errors.New("同作用域下已存在相同匹配规则")
		}
		return nil, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		existing, _ := s.getRuleMap(ctx, id)
		if existing == nil {
			return nil, errors.New("规则不存在")
		}
	}
	return s.getRuleMap(ctx, id)
}

func parseRoutingRuleIDs(raw any) []int64 {
	slice, ok := raw.([]any)
	if !ok || len(slice) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(slice))
	ids := make([]int64, 0, len(slice))
	for _, item := range slice {
		id := int64Value(item)
		if id < 1 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func parseRoutingRulePatterns(raw any) []string {
	var rawTokens []string
	switch v := raw.(type) {
	case []any:
		for _, item := range v {
			s := toString(item)
			for _, part := range strings.FieldsFunc(s, func(r rune) bool {
				return r == '\n' || r == '\r' || r == ',' || r == '，' || r == ' ' || r == '\t'
			}) {
				rawTokens = append(rawTokens, part)
			}
		}
	case []string:
		for _, s := range v {
			for _, part := range strings.FieldsFunc(s, func(r rune) bool {
				return r == '\n' || r == '\r' || r == ',' || r == '，' || r == ' ' || r == '\t'
			}) {
				rawTokens = append(rawTokens, part)
			}
		}
	default:
		text := toString(raw)
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			for _, part := range strings.FieldsFunc(trimmed, func(r rune) bool {
				return r == ',' || r == '，' || r == ' ' || r == '\t'
			}) {
				rawTokens = append(rawTokens, part)
			}
		}
	}

	out := make([]string, 0, len(rawTokens))
	for _, token := range rawTokens {
		trimmed := strings.TrimSpace(token)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func (s *routingRulesService) syncRuleGroup(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("数据库不可用")
	}

	patterns := parseRoutingRulePatterns(payload["patterns"])
	if len(patterns) == 0 {
		if single := strings.TrimSpace(toString(payload["pattern"])); single != "" {
			patterns = []string{single}
		}
	}
	if len(patterns) == 0 {
		return nil, errors.New("请输入至少一条匹配内容")
	}

	type dedupKey struct {
		scope     string
		username  string
		matchType string
		pattern   string
	}
	seen := make(map[dedupKey]struct{}, len(patterns))
	inputs := make([]routingRuleInput, 0, len(patterns))
	for _, p := range patterns {
		itemPayload := map[string]any{
			"scope":      payload["scope"],
			"username":   payload["username"],
			"tier":       payload["tier"],
			"match_type": payload["match_type"],
			"pattern":    p,
			"action":     payload["action"],
			"priority":   payload["priority"],
			"enabled":    payload["enabled"],
			"note":       payload["note"],
		}
		input, err := normalizeRoutingRuleInput(itemPayload)
		if err != nil {
			return nil, fmt.Errorf("规则「%s」无效：%w", p, err)
		}
		key := dedupKey{
			scope:     input.Scope,
			username:  input.Username,
			matchType: input.MatchType,
			pattern:   input.Pattern,
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		inputs = append(inputs, input)
	}

	ids := parseRoutingRuleIDs(payload["ids"])
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if len(ids) > 0 {
		placeholders := strings.Repeat("?,", len(ids))
		placeholders = strings.TrimSuffix(placeholders, ",")
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM routing_rules WHERE id IN ("+placeholders+")", args...); err != nil {
			return nil, err
		}
	}

	created := 0
	updated := 0
	for _, input := range inputs {
		res, execErr := tx.ExecContext(ctx, `
			INSERT INTO routing_rules (scope, username, tier, match_type, pattern, action, priority, enabled, note)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE
				tier = VALUES(tier),
				action = VALUES(action),
				priority = VALUES(priority),
				enabled = VALUES(enabled),
				note = VALUES(note),
				updated_at = CURRENT_TIMESTAMP`,
			input.Scope, input.Username, input.Tier, input.MatchType, input.Pattern, input.Action, input.Priority, input.Enabled, input.Note,
		)
		if execErr != nil {
			return nil, execErr
		}
		affected, _ := res.RowsAffected()
		if affected == 1 {
			created++
		} else if affected == 2 {
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total":   len(inputs),
		"created": created,
		"updated": updated,
	}, nil
}

func (s *routingRulesService) deleteRuleGroup(ctx context.Context, ids []int64) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("数据库不可用")
	}
	if len(ids) == 0 {
		return 0, errors.New("请选择要删除的规则")
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = strings.TrimSuffix(placeholders, ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM routing_rules WHERE id IN ("+placeholders+")", args...)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

func (s *routingRulesService) deleteRule(ctx context.Context, id int64) error {
	if s == nil || s.db == nil {
		return errors.New("数据库不可用")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM routing_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return errors.New("规则不存在")
	}
	return nil
}

func (s *routingRulesService) getRuleMap(ctx context.Context, id int64) (map[string]any, error) {
	var item routingRuleRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id, scope, username, tier, match_type, pattern, action, priority, enabled, note, created_at, updated_at
		FROM routing_rules WHERE id = ? LIMIT 1`, id).Scan(
		&item.ID, &item.Scope, &item.Username, &item.Tier, &item.MatchType, &item.Pattern,
		&item.Action, &item.Priority, &item.Enabled, &item.Note, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("规则不存在")
		}
		return nil, err
	}
	return presentRoutingRule(item), nil
}

func (s *routingRulesService) resolveForUser(ctx context.Context, username string) ([]routingRuleRecord, routingRuleSettings, []routingRuleConflict, error) {
	settings := defaultRoutingRuleSettings()
	if s == nil || s.db == nil {
		return nil, settings, nil, nil
	}
	var err error
	settings, err = s.getSettings(ctx)
	if err != nil {
		return nil, settings, nil, err
	}
	allRules, err := s.listAllRules(ctx)
	if err != nil {
		return nil, settings, nil, err
	}
	effective, conflicts := resolveEffectiveRoutingRules(allRules, username)
	return effective, settings, conflicts, nil
}

func (s *routingRulesService) preview(ctx context.Context, username string, mode string) (map[string]any, error) {
	effective, settings, conflicts, err := s.resolveForUser(ctx, username)
	if err != nil {
		return nil, err
	}
	lines := renderClashRuleLines(effective, settings, mode)
	return map[string]any{
		"username":  strings.TrimSpace(username),
		"mode":      normalizeRoutingMode(mode),
		"settings":  settings,
		"conflicts": conflicts,
		"rules_yaml": "rules:\n" + strings.Join(lines, "\n") + "\n",
	}, nil
}
