package ui

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	codexInstallCommand = "npm install -g @openai/codex"
	codexDocsURL        = "https://github.com/openai/codex"
)

// peerSyncController is the structural interface satisfied by controllers that
// support cross-Mac discovery, reuse, LAN pairing, and local dependency gap checks.
type peerSyncController interface {
	DiscoverPeerConfigs(context.Context) ([]domain.PeerConfigSummary, error)
	ReusePeerConfig(context.Context, domain.PeerReuseRequest) (domain.PeerReuseResult, error)
	DismissPeerPrompt(string) error
	StartLANShare(context.Context) (code string, expiresAt time.Time, stop func(), err error)
	DetectLocalDepGaps(context.Context) []domain.LocalDepGap
}

func peerSync(ctrl domain.Controller) (peerSyncController, bool) {
	if ctrl == nil {
		return nil, false
	}
	p, ok := ctrl.(peerSyncController)
	return p, ok
}

func hRow(fn func(), attrs ...style.Attr) {
	base := []style.Attr{style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)}
	mygoui.Row().Style(append(base, attrs...)...).Children(fn)
}

func accentBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(8), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.28)))
	}))
}

func infoBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(10), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		return style.Of(style.Background(tk.InfoSoft), style.BorderColor(tk.Info.Alpha(0.28)))
	}))
}

func warningBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(10), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		return style.Of(style.Background(tk.WarningSoft), style.BorderColor(tk.WarningBorder))
	}))
}

func contentWidth(s *appState) float32 {
	if s == nil || s.uiCtx == nil {
		return 748
	}
	w := s.uiCtx.Size().Get().Width
	if w <= 0 {
		return 748
	}
	return max(0, w-sidebarWidth)
}

func isNarrowContent(s *appState) bool {
	return contentWidth(s) < 680
}

func shortenHomeDir(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		cleanPath := filepath.Clean(trimmed)
		if cleanPath == cleanHome {
			return "~"
		}
		prefix := cleanHome + string(filepath.Separator)
		if strings.HasPrefix(cleanPath, prefix) {
			return "~/" + strings.TrimPrefix(cleanPath, prefix)
		}
	}
	return trimmed
}

func expandHomeDir(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || !strings.HasPrefix(trimmed, "~") {
		return trimmed
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return trimmed
	}
	if trimmed == "~" {
		return home
	}
	if strings.HasPrefix(trimmed, "~/") {
		return filepath.Join(home, strings.TrimPrefix(trimmed, "~/"))
	}
	return trimmed
}

func providerShortHost(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return trimmed
	}
	out := u.Host
	if p := strings.TrimRight(u.Path, "/"); p != "" {
		out += p
	}
	return out
}

func formatPairingCodeSpaced(code string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(clean) == 6 {
		return clean[:3] + " " + clean[3:]
	}
	return clean
}
