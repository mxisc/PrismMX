package panel

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	protocolModeHysteria2    = "hysteria2"
	protocolModeVlessReality = "vless_reality"
	protocolModeDual         = "dual"

	defaultVlessListenPort   = 443
	defaultVlessServiceName  = "xray"
	defaultVlessConfigPath   = "/usr/local/etc/xray/config.json"
	defaultVlessAPIListen    = "127.0.0.1:10085"
	defaultRealityDest       = "www.microsoft.com:443"
	defaultRealityServerName = "www.microsoft.com"
	defaultRealityFP         = "chrome"
	defaultRealityFlow       = "xtls-rprx-vision"
)

var allowedRealityFingerprints = map[string]struct{}{
	"chrome":     {},
	"firefox":    {},
	"safari":     {},
	"ios":        {},
	"android":    {},
	"edge":       {},
	"qq":         {},
	"360":        {},
	"random":     {},
	"randomized": {},
}

func normalizeProtocolMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case protocolModeVlessReality:
		return protocolModeVlessReality
	case protocolModeDual:
		return protocolModeDual
	default:
		return protocolModeHysteria2
	}
}

func protocolModeHasHysteria2(mode string) bool {
	normalized := normalizeProtocolMode(mode)
	return normalized == protocolModeHysteria2 || normalized == protocolModeDual
}

func protocolModeHasVlessReality(mode string) bool {
	normalized := normalizeProtocolMode(mode)
	return normalized == protocolModeVlessReality || normalized == protocolModeDual
}

func nodeHasHysteria2(node nodeRecord) bool {
	return protocolModeHasHysteria2(node.ProtocolMode)
}

func nodeHasVlessReality(node nodeRecord) bool {
	return protocolModeHasVlessReality(node.ProtocolMode)
}

func generateRealityKeyPair() (string, string, error) {
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return "", "", err
	}
	// Match Xray / Curve25519 clamping so generated private keys are canonical.
	seed[0] &= 248
	seed[31] &= 127
	seed[31] |= 64

	privKey, err := ecdh.X25519().NewPrivateKey(seed)
	if err != nil {
		return "", "", err
	}
	privateKey := base64.RawURLEncoding.EncodeToString(privKey.Bytes())
	publicKey := base64.RawURLEncoding.EncodeToString(privKey.PublicKey().Bytes())
	return privateKey, publicKey, nil
}

func deriveRealityPublicKey(privateKey string) (string, error) {
	trimmed := strings.TrimSpace(privateKey)
	if trimmed == "" {
		return "", errors.New("REALITY 私钥不能为空")
	}
	trimmed = strings.TrimRight(trimmed, "=")
	var raw []byte
	var err error
	if strings.ContainsAny(trimmed, "+/") {
		raw, err = base64.RawStdEncoding.DecodeString(trimmed)
	} else {
		raw, err = base64.RawURLEncoding.DecodeString(trimmed)
	}
	if err != nil || len(raw) != 32 {
		return "", errors.New("REALITY 私钥格式无效，请使用 32 字节 Base64URL 密钥")
	}
	privKey, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", errors.New("REALITY 私钥格式无效")
	}
	return base64.RawURLEncoding.EncodeToString(privKey.PublicKey().Bytes()), nil
}

func generateRealityShortID() (string, error) {
	return randomHex(8)
}

func generateUUIDv4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func isValidUUID(value string) bool {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != 36 {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func normalizeRealityDest(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("REALITY 目标回落地址（dest）不能为空")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("REALITY 目标回落地址不能包含空白字符")
	}
	candidate := trimmed
	if !strings.Contains(candidate, ":") {
		candidate += ":443"
	} else if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
		candidate += ":443"
	}
	host, portText, err := net.SplitHostPort(candidate)
	if err != nil || strings.TrimSpace(host) == "" {
		return "", errors.New("REALITY 目标回落地址格式无效，请填写如 www.microsoft.com:443")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("REALITY 目标回落端口必须在 1 到 65535 之间")
	}
	return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)), nil
}

func normalizeRealityServerNames(raw string, fallbackDest string) ([]string, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	seen := make(map[string]struct{}, len(parts))
	names := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if strings.ContainsAny(name, ":/\\") {
			return nil, errors.New("REALITY 伪装域名（serverNames）不应包含协议或端口")
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 && strings.TrimSpace(fallbackDest) != "" {
		if host, _, err := net.SplitHostPort(fallbackDest); err == nil && strings.TrimSpace(host) != "" {
			names = append(names, strings.ToLower(strings.TrimSpace(host)))
		}
	}
	if len(names) == 0 {
		return nil, errors.New("REALITY 伪装域名（serverNames）不能为空")
	}
	return names, nil
}

func normalizeRealityShortIDs(raw string) ([]string, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	seen := make(map[string]struct{}, len(parts))
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" {
			continue
		}
		if len(id) < 2 || len(id) > 16 || len(id)%2 != 0 {
			return nil, errors.New("REALITY ShortID 必须为 2 到 16 位偶数长度十六进制字符串")
		}
		if _, err := hex.DecodeString(id); err != nil {
			return nil, errors.New("REALITY ShortID 只能包含十六进制字符（0-9, a-f）")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func normalizeRealityFingerprint(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := allowedRealityFingerprints[trimmed]; ok {
		return trimmed
	}
	return defaultRealityFP
}

func normalizeRealityFlow(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.EqualFold(trimmed, "none") {
		return ""
	}
	return defaultRealityFlow
}

func normalizeRealityXver(value int) int {
	if value < 0 || value > 2 {
		return 0
	}
	return value
}

func normalizeVlessAPIListen(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultVlessAPIListen, nil
	}
	host, portText, err := net.SplitHostPort(trimmed)
	if err != nil || strings.TrimSpace(host) == "" {
		return "", errors.New("Xray API 监听地址格式无效，请填写如 127.0.0.1:10085")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("Xray API 监听端口必须在 1 到 65535 之间")
	}
	return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)), nil
}

// normalizeVlessNodeFields validates and normalizes VLESS/REALITY fields inside the node
// payload map produced by normalizeNodePayload. It only runs when VLESS is enabled.
func normalizeVlessNodeFields(data map[string]any) error {
	port := intValue(data["vless_listen_port"])
	if port < 1 || port > 65535 {
		return errors.New("VLESS 监听端口必须在 1 到 65535 之间")
	}
	data["vless_listen_port"] = port
	if strings.TrimSpace(toString(data["vless_service_name"])) == "" {
		return errors.New("Xray 服务名不能为空")
	}
	if strings.TrimSpace(toString(data["vless_config_path"])) == "" {
		return errors.New("Xray 配置文件路径不能为空")
	}

	apiListen, err := normalizeVlessAPIListen(toString(data["vless_api_listen"]))
	if err != nil {
		return err
	}
	data["vless_api_listen"] = apiListen

	dest, err := normalizeRealityDest(toString(data["reality_dest"]))
	if err != nil {
		return err
	}
	data["reality_dest"] = dest

	serverNames, err := normalizeRealityServerNames(toString(data["reality_server_names"]), dest)
	if err != nil {
		return err
	}
	data["reality_server_names"] = strings.Join(serverNames, ",")

	shortIDs, err := normalizeRealityShortIDs(toString(data["reality_short_ids"]))
	if err != nil {
		return err
	}
	if len(shortIDs) == 0 {
		generated, genErr := generateRealityShortID()
		if genErr != nil {
			return errors.New("REALITY ShortID 生成失败")
		}
		shortIDs = []string{generated}
	}
	data["reality_short_ids"] = strings.Join(shortIDs, ",")

	privateKey := strings.TrimSpace(toString(data["reality_private_key"]))
	if privateKey == "" {
		generatedKey, generatedPublicKey, genErr := generateRealityKeyPair()
		if genErr != nil {
			return errors.New("REALITY 密钥对生成失败")
		}
		data["reality_private_key"] = generatedKey
		data["reality_public_key"] = generatedPublicKey
		return nil
	}
	publicKey, err := deriveRealityPublicKey(privateKey)
	if err != nil {
		return err
	}
	data["reality_private_key"] = privateKey
	data["reality_public_key"] = publicKey
	return nil
}

func parseHostPortDefault(raw string, defaultHost string, defaultPort int) (string, int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultHost, defaultPort
	}
	host, portText, err := net.SplitHostPort(trimmed)
	if err != nil {
		return defaultHost, defaultPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return defaultHost, defaultPort
	}
	if strings.TrimSpace(host) == "" {
		host = defaultHost
	}
	return host, port
}

func buildXrayRealityConfig(node nodeRecord, users []userRecord) (string, error) {
	listenPort := node.VlessListenPort
	if listenPort < 1 || listenPort > 65535 {
		listenPort = defaultVlessListenPort
	}
	dest, err := normalizeRealityDest(defaultString(node.RealityDest, defaultRealityDest))
	if err != nil {
		return "", err
	}
	serverNames, err := normalizeRealityServerNames(node.RealityServerNames, dest)
	if err != nil {
		return "", err
	}
	shortIDs, err := normalizeRealityShortIDs(node.RealityShortIDs)
	if err != nil {
		return "", err
	}
	if len(shortIDs) == 0 {
		shortIDs = []string{""}
	}
	privateKey := strings.TrimSpace(node.RealityPrivateKey)
	if privateKey == "" {
		return "", errors.New("REALITY 私钥未配置")
	}

	flow := normalizeRealityFlow(node.RealityFlow)
	clients := make([]map[string]any, 0, len(users))
	for _, user := range users {
		if !isUserSubscribable(user) {
			continue
		}
		uuid := strings.TrimSpace(user.VlessUUID)
		if !isValidUUID(uuid) {
			continue
		}
		client := map[string]any{
			"id":    strings.ToLower(uuid),
			"email": user.Username,
			"level": 0,
		}
		if flow != "" {
			client["flow"] = flow
		}
		clients = append(clients, client)
	}

	apiHost, apiPort := parseHostPortDefault(node.VlessAPIListen, "127.0.0.1", 10085)

	config := map[string]any{
		"log": map[string]any{
			"loglevel": "warning",
			"dnsLog":   false,
		},
		"api": map[string]any{
			"tag":      "api",
			"services": []string{"HandlerService", "StatsService"},
		},
		"stats": map[string]any{},
		"policy": map[string]any{
			"levels": map[string]any{
				"0": map[string]any{
					"statsUserUplink":   true,
					"statsUserDownlink": true,
					"statsUserOnline":   true,
				},
			},
			"system": map[string]any{
				"statsInboundUplink":   true,
				"statsInboundDownlink": true,
			},
		},
		"inbounds": []map[string]any{
			{
				"tag":      "api",
				"listen":   apiHost,
				"port":     apiPort,
				"protocol": "dokodemo-door",
				"settings": map[string]any{
					"address": "127.0.0.1",
				},
			},
			{
				"tag":      "vless-reality",
				"port":     listenPort,
				"protocol": "vless",
				"settings": map[string]any{
					"clients":    clients,
					"decryption": "none",
				},
				"streamSettings": map[string]any{
					"network":  "tcp",
					"security": "reality",
					"realitySettings": map[string]any{
						"show":        false,
						"dest":        dest,
						"xver":        normalizeRealityXver(node.RealityXver),
						"serverNames": serverNames,
						"privateKey":  privateKey,
						"shortIds":    shortIDs,
					},
				},
				"sniffing": map[string]any{
					"enabled":      true,
					"destOverride": []string{"http", "tls", "quic"},
				},
			},
		},
		"outbounds": []map[string]any{
			{
				"tag":      "direct",
				"protocol": "freedom",
			},
			{
				"tag":      "block",
				"protocol": "blackhole",
			},
		},
		"routing": map[string]any{
			"domainStrategy": "AsIs",
			"rules": []map[string]any{
				{
					"type":        "field",
					"inboundTag":  []string{"api"},
					"outboundTag": "api",
				},
				{
					"type": "field",
					"ip": []string{
						"127.0.0.0/8",
						"10.0.0.0/8",
						"172.16.0.0/12",
						"192.168.0.0/16",
						"169.254.0.0/16",
						"::1/128",
						"fc00::/7",
						"fe80::/10",
					},
					"outboundTag": "block",
				},
			},
		},
	}

	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded) + "\n", nil
}

func isForbiddenProbeIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func tlsVersionName(version uint16) string {
	switch version {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS10:
		return "TLS 1.0"
	default:
		return "未知版本"
	}
}

func probeRealityTarget(ctx context.Context, rawDest string, rawServerName string) (map[string]any, error) {
	dest, err := normalizeRealityDest(rawDest)
	if err != nil {
		return nil, err
	}
	host, port, _ := net.SplitHostPort(dest)
	serverName := strings.TrimSpace(rawServerName)
	if serverName == "" {
		serverName = host
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	resolver := &net.Resolver{}
	ips, err := resolver.LookupIPAddr(probeCtx, host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("无法解析目标域名或地址")
	}

	var targetIP net.IP
	for _, item := range ips {
		if isForbiddenProbeIP(item.IP) {
			return nil, errors.New("不允许探测内网或保留地址")
		}
		if targetIP == nil {
			targetIP = item.IP
		}
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	start := time.Now()
	rawConn, err := dialer.DialContext(probeCtx, "tcp", net.JoinHostPort(targetIP.String(), port))
	if err != nil {
		return nil, errors.New("目标地址 TCP 连接失败，请检查目标站点或端口可达性")
	}
	defer rawConn.Close()

	tlsConn := tls.Client(rawConn, &tls.Config{
		ServerName:         serverName,
		MinVersion:         tls.VersionTLS12,
		NextProtos:         []string{"h2", "http/1.1"},
		InsecureSkipVerify: false,
	})
	if err := tlsConn.HandshakeContext(probeCtx); err != nil {
		return nil, errors.New("目标地址 TLS 握手失败，请确认目标支持标准 HTTPS 与 SNI 匹配")
	}
	rttMs := time.Since(start).Milliseconds()

	state := tlsConn.ConnectionState()
	tls13 := state.Version == tls.VersionTLS13
	alpn := state.NegotiatedProtocol
	h2 := alpn == "h2"
	ok := tls13 && h2

	message := "目标满足 REALITY 要求（TLS 1.3 + HTTP/2）"
	if !tls13 && !h2 {
		message = "目标不支持 TLS 1.3 且未协商 HTTP/2，不适合作为 REALITY 目标"
	} else if !tls13 {
		message = "目标未启用 TLS 1.3，不适合作为 REALITY 目标"
	} else if !h2 {
		message = "目标未协商 HTTP/2（h2），不建议作为 REALITY 目标"
	}

	return map[string]any{
		"ok":          ok,
		"dest":        dest,
		"server_name": serverName,
		"tls_version": tlsVersionName(state.Version),
		"tls13":       tls13,
		"alpn":        alpn,
		"h2":          h2,
		"rtt_ms":      rttMs,
		"message":     message,
	}, nil
}

func vlessRealityServerName(node nodeRecord) string {
	names, err := normalizeRealityServerNames(node.RealityServerNames, node.RealityDest)
	if err != nil || len(names) == 0 {
		return ""
	}
	return names[0]
}

func vlessRealityShortID(node nodeRecord) string {
	ids, err := normalizeRealityShortIDs(node.RealityShortIDs)
	if err != nil || len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func vlessRealityListenPort(node nodeRecord) int {
	if node.VlessListenPort > 0 && node.VlessListenPort <= 65535 {
		return node.VlessListenPort
	}
	return defaultVlessListenPort
}

func vlessRealityConnectHost(node nodeRecord) string {
	host := strings.Trim(strings.TrimSpace(node.Host), "[]")
	lower := strings.ToLower(host)
	if host == "" || lower == "127.0.0.1" || lower == "localhost" || lower == "::1" {
		if domain := strings.Trim(strings.TrimSpace(node.Domain), "[]"); domain != "" {
			return domain
		}
	}
	return host
}

// buildVlessRealityProxyURI renders a standard vless:// share link for a node/user pair.
// It returns an empty string when the user has no valid UUID yet.
func buildVlessRealityProxyURI(node nodeRecord, user userRecord) string {
	uuid := strings.ToLower(strings.TrimSpace(user.VlessUUID))
	if !isValidUUID(uuid) {
		return ""
	}
	publicKey := strings.TrimSpace(node.RealityPublicKey)
	if publicKey == "" {
		return ""
	}

	params := url.Values{}
	params.Set("encryption", "none")
	params.Set("security", "reality")
	params.Set("type", "tcp")
	if serverName := vlessRealityServerName(node); serverName != "" {
		params.Set("sni", serverName)
	}
	params.Set("fp", normalizeRealityFingerprint(node.RealityFingerprint))
	params.Set("pbk", publicKey)
	if shortID := vlessRealityShortID(node); shortID != "" {
		params.Set("sid", shortID)
	}
	if flow := normalizeRealityFlow(node.RealityFlow); flow != "" {
		params.Set("flow", flow)
	}

	host := vlessRealityConnectHost(node)
	name := user.Username + "@" + node.Name
	if normalizeProtocolMode(node.ProtocolMode) == protocolModeDual {
		name += " [VLESS]"
	}
	label := url.QueryEscape(name)
	return fmt.Sprintf("vless://%s@%s?%s#%s", uuid, net.JoinHostPort(host, strconv.Itoa(vlessRealityListenPort(node))), params.Encode(), label)
}

// appendVlessClashProxy writes a Clash Meta compatible VLESS+REALITY proxy entry.
// It returns false when the user has no usable UUID or the node lacks a public key.
func appendVlessClashProxy(builder *strings.Builder, name string, node nodeRecord, user userRecord) bool {
	uuid := strings.ToLower(strings.TrimSpace(user.VlessUUID))
	if !isValidUUID(uuid) {
		return false
	}
	publicKey := strings.TrimSpace(node.RealityPublicKey)
	if publicKey == "" {
		return false
	}
	serverName := vlessRealityServerName(node)
	if serverName == "" {
		return false
	}

	builder.WriteString("  - name: " + yamlQuote(name) + "\n")
	builder.WriteString("    type: vless\n")
	builder.WriteString("    server: " + yamlQuote(vlessRealityConnectHost(node)) + "\n")
	builder.WriteString(fmt.Sprintf("    port: %d\n", vlessRealityListenPort(node)))
	builder.WriteString("    uuid: " + yamlQuote(uuid) + "\n")
	builder.WriteString("    network: tcp\n")
	builder.WriteString("    udp: true\n")
	builder.WriteString("    tls: true\n")
	builder.WriteString("    servername: " + yamlQuote(serverName) + "\n")
	builder.WriteString("    client-fingerprint: " + yamlQuote(normalizeRealityFingerprint(node.RealityFingerprint)) + "\n")
	if flow := normalizeRealityFlow(node.RealityFlow); flow != "" {
		builder.WriteString("    flow: " + yamlQuote(flow) + "\n")
	}
	builder.WriteString("    reality-opts:\n")
	builder.WriteString("      public-key: " + yamlQuote(publicKey) + "\n")
	if shortID := vlessRealityShortID(node); shortID != "" {
		builder.WriteString("      short-id: " + yamlQuote(shortID) + "\n")
	}
	// Xray 26.x 默认启用 X25519MLKEM768；Mihomo 默认会移除该 key share 导致 REALITY
	// 认证失败，显式开启后新旧内核都能兼容（旧内核会忽略未知字段）。
	builder.WriteString("      support-x25519mlkem768: true\n")
	return true
}
