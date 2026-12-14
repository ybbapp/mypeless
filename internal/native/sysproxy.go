package native

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type systemProxyConfig struct {
	HTTPProxy  string
	HTTPSProxy string
	SOCKSProxy string
	Exceptions []string
}

var (
	sysProxyMu    sync.Mutex
	sysProxyCache systemProxyConfig
	sysProxyAt    time.Time
	sysProxyTTL   = 5 * time.Second
)

// InstallSystemProxy configures http.DefaultTransport to honor environment
// proxies first, then OS-level system proxy settings (macOS System Settings /
// Windows WinINET), automatically bypassing loopback and exception rules.
func InstallSystemProxy() {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport == nil {
		return
	}
	transport.Proxy = SystemProxyFunc
}

// SystemProxyFunc resolves proxy URLs for req using explicit environment
// variables first, falling back to OS system proxy settings.
func SystemProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if envURL, err := http.ProxyFromEnvironment(req); envURL != nil || err != nil {
		return envURL, err
	}
	cfg := cachedSystemProxy()
	return cfg.resolve(req.URL)
}

func cachedSystemProxy() systemProxyConfig {
	sysProxyMu.Lock()
	defer sysProxyMu.Unlock()
	now := time.Now()
	if !sysProxyAt.IsZero() && now.Sub(sysProxyAt) < sysProxyTTL {
		return sysProxyCache
	}
	sysProxyCache = loadSystemProxyConfig()
	sysProxyAt = now
	return sysProxyCache
}

func (cfg systemProxyConfig) resolve(target *url.URL) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	host := strings.TrimSpace(target.Hostname())
	if host == "" || isLoopbackHost(host) || matchesProxyExceptions(host, cfg.Exceptions) {
		return nil, nil
	}
	scheme := strings.ToLower(target.Scheme)
	var raw string
	switch scheme {
	case "https", "wss":
		if cfg.HTTPSProxy != "" {
			raw = cfg.HTTPSProxy
		} else if cfg.HTTPProxy != "" {
			raw = cfg.HTTPProxy
		} else {
			raw = cfg.SOCKSProxy
		}
	case "http", "ws":
		if cfg.HTTPProxy != "" {
			raw = cfg.HTTPProxy
		} else {
			raw = cfg.SOCKSProxy
		}
	default:
		raw = cfg.SOCKSProxy
	}
	if raw == "" {
		return nil, nil
	}
	return url.Parse(raw)
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	if ip := net.ParseIP(lower); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func matchesProxyExceptions(host string, exceptions []string) bool {
	cleanHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	ip := net.ParseIP(cleanHost)
	for _, raw := range exceptions {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(cleanHost, ".") || (ip != nil && (ip.IsLoopback() || ip.IsPrivate())) {
				return true
			}
			continue
		}
		if ip != nil {
			if _, cidr, err := net.ParseCIDR(rule); err == nil && cidr.Contains(ip) {
				return true
			}
			if ruleIP := net.ParseIP(rule); ruleIP != nil && ruleIP.Equal(ip) {
				return true
			}
			// Handle short macOS CIDR forms like 192.168/16 or 10/8.
			if strings.Contains(rule, "/") {
				if cidr := parseShortCIDR(rule); cidr != nil && cidr.Contains(ip) {
					return true
				}
			}
		}
		if strings.HasPrefix(rule, "*.") {
			suffix := rule[1:] // ".local"
			if strings.HasSuffix(cleanHost, suffix) || cleanHost == rule[2:] {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, ".") {
			if strings.HasSuffix(cleanHost, rule) || cleanHost == rule[1:] {
				return true
			}
			continue
		}
		if strings.HasSuffix(rule, "*") {
			prefix := strings.TrimSuffix(rule, "*")
			if strings.HasPrefix(cleanHost, prefix) {
				return true
			}
			continue
		}
		if cleanHost == rule {
			return true
		}
	}
	return false
}

func parseShortCIDR(raw string) *net.IPNet {
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return nil
	}
	octets := strings.Split(parts[0], ".")
	if len(octets) == 0 || len(octets) > 4 {
		return nil
	}
	for len(octets) < 4 {
		octets = append(octets, "0")
	}
	_, cidr, err := net.ParseCIDR(strings.Join(octets, ".") + "/" + parts[1])
	if err != nil {
		return nil
	}
	return cidr
}

// parseScutilProxy parses the textual output of macOS `scutil --proxy`.
func parseScutilProxy(output string) systemProxyConfig {
	var (
		httpEnable, httpsEnable, socksEnable bool
		httpHost, httpsHost, socksHost       string
		httpPort, httpsPort, socksPort       string
		exceptions                           []string
		inExceptions                         bool
	)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, val, ok := strings.Cut(line, ":"); ok {
				val = strings.TrimSpace(val)
				if val != "" {
					exceptions = append(exceptions, val)
				}
			}
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "ExceptionsList":
			if strings.Contains(val, "{") {
				inExceptions = true
			}
		case "HTTPEnable":
			httpEnable = val == "1"
		case "HTTPProxy":
			httpHost = val
		case "HTTPPort":
			httpPort = val
		case "HTTPSEnable":
			httpsEnable = val == "1"
		case "HTTPSProxy":
			httpsHost = val
		case "HTTPSPort":
			httpsPort = val
		case "SOCKSEnable":
			socksEnable = val == "1"
		case "SOCKSProxy":
			socksHost = val
		case "SOCKSPort":
			socksPort = val
		}
	}
	var cfg systemProxyConfig
	cfg.Exceptions = exceptions
	if httpEnable && httpHost != "" && httpPort != "" {
		cfg.HTTPProxy = "http://" + net.JoinHostPort(httpHost, httpPort)
	}
	if httpsEnable && httpsHost != "" && httpsPort != "" {
		cfg.HTTPSProxy = "http://" + net.JoinHostPort(httpsHost, httpsPort)
	}
	if socksEnable && socksHost != "" && socksPort != "" {
		cfg.SOCKSProxy = "socks5://" + net.JoinHostPort(socksHost, socksPort)
	}
	return cfg
}

// parseWindowsProxy parses Windows WinINET ProxyServer and ProxyOverride values.
func parseWindowsProxy(server, override string) systemProxyConfig {
	var cfg systemProxyConfig
	for _, entry := range strings.Split(override, ";") {
		if entry = strings.TrimSpace(entry); entry != "" {
			cfg.Exceptions = append(cfg.Exceptions, entry)
		}
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return cfg
	}
	if !strings.Contains(server, "=") {
		normalized := normalizeProxyAddress(server, "http")
		cfg.HTTPProxy = normalized
		cfg.HTTPSProxy = normalized
		return cfg
	}
	for _, part := range strings.Split(server, ";") {
		part = strings.TrimSpace(part)
		scheme, addr, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		scheme = strings.ToLower(strings.TrimSpace(scheme))
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		switch scheme {
		case "http":
			cfg.HTTPProxy = normalizeProxyAddress(addr, "http")
		case "https":
			cfg.HTTPSProxy = normalizeProxyAddress(addr, "http")
		case "socks":
			cfg.SOCKSProxy = normalizeProxyAddress(addr, "socks5")
		}
	}
	return cfg
}

func normalizeProxyAddress(addr, defaultScheme string) string {
	if strings.Contains(addr, "://") {
		return addr
	}
	return defaultScheme + "://" + addr
}
