package native

import (
	"net/url"
	"strings"
)

var browserBundles = map[string]bool{
	"com.apple.safari":                     true,
	"com.apple.safaritechnologypreview":    true,
	"com.google.chrome":                    true,
	"com.google.chrome.beta":               true,
	"com.google.chrome.canary":             true,
	"com.google.chrome.dev":                true,
	"org.chromium.chromium":                true,
	"com.microsoft.edgemac":                true,
	"com.microsoft.edgemac.beta":           true,
	"com.microsoft.edgemac.dev":            true,
	"com.microsoft.edgemac.canary":         true,
	"com.brave.browser":                    true,
	"com.brave.browser.beta":               true,
	"com.brave.browser.nightly":            true,
	"company.thebrowser.browser":           true, // Arc
	"company.thebrowser.dia":               true, // Dia
	"org.mozilla.firefox":                  true,
	"org.mozilla.firefoxdeveloperedition":  true,
	"org.mozilla.nightly":                  true,
	"app.zen-browser.zen":                  true,
	"com.operasoftware.opera":              true,
	"com.vivaldi.vivaldi":                  true,
	"com.kagi.kagimacos":                   true, // Orion
	"com.sigmaos.sigmaos.macos":            true,
}

func isBrowserBundle(bundleID string) bool {
	return browserBundles[strings.ToLower(strings.TrimSpace(bundleID))]
}

// parseBrowserURLHost strictly parses an http/https URL and returns its
// normalized lowercase hostname with any trailing dot and port removed.
// Non-http(s) schemes (chrome://, about:, file:, etc.) and invalid URLs return "".
func parseBrowserURLHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return cleanHostname(u.Hostname())
}

// parseAddressBarHost parses a browser address bar string. It accepts full
// http/https URLs as well as bare hostnames/paths that Chromium-based browsers
// may expose in AXValue without an explicit scheme (e.g. "github.com/org/repo").
func parseAddressBarHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	if strings.Contains(s, "://") {
		return parseBrowserURLHost(s)
	}
	// Reject non-http schemes like about:blank, chrome:settings, javascript:...
	if colon := strings.IndexByte(s, ':'); colon >= 0 {
		slash := strings.IndexAny(s, "/?#")
		if slash < 0 || colon < slash {
			portPart := s[colon+1:]
			if cut := strings.IndexAny(portPart, "/?#"); cut >= 0 {
				portPart = portPart[:cut]
			}
			isPort := portPart != "" && strings.IndexFunc(portPart, func(r rune) bool { return r < '0' || r > '9' }) < 0
			if !isPort && !strings.HasPrefix(s, "[") {
				return ""
			}
		}
	}
	u, err := url.Parse("https://" + s)
	if err != nil {
		return ""
	}
	h := cleanHostname(u.Hostname())
	if h == "" {
		return ""
	}
	// Require a dot or localhost for schemeless strings to avoid matching UI labels.
	if h != "localhost" && !strings.Contains(h, ".") && !strings.Contains(h, ":") {
		return ""
	}
	return h
}

func cleanHostname(host string) string {
	h := strings.ToLower(strings.TrimRight(strings.TrimSpace(host), "."))
	if h == "" || strings.HasPrefix(h, ".") || strings.ContainsAny(h, "* \t\r\n") {
		return ""
	}
	return h
}
