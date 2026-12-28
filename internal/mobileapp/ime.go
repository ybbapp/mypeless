package mobileapp

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	imeSelectionFollowHost = "followHost"
	imeSelectionPinned     = "pinned"
)

type imeRoute struct {
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	Kind         string `json:"kind"` // "lan", "tailscale", "other"
	LastVerified bool   `json:"lastVerified,omitempty"`
}

type imeConfig struct {
	Hosts           []imeConfig `json:"hosts,omitempty"`
	HostName        string      `json:"hostName"`
	IP              string      `json:"ip"`
	IPs             []string    `json:"ips,omitempty"`
	ComputePort     int         `json:"computePort"`
	RoomCode        string      `json:"roomCode"`
	ComputeToken    string      `json:"computeToken"`
	DeviceID        string      `json:"deviceID"`
	ActiveHostID    string      `json:"activeHostID,omitempty"`
	SelectionMode   string      `json:"selectionMode,omitempty"`
	Revision        int         `json:"revision,omitempty"`
	UpdatedAt       int64       `json:"updatedAt,omitempty"`
	LastVerifiedIP  string      `json:"lastVerifiedIP,omitempty"`
	LastConnectedAt int64       `json:"lastConnectedAt,omitempty"`
	Routes          []imeRoute  `json:"routes,omitempty"`
}

type imeUpdate struct {
	selected string
	config   imeConfig
}

type imeState struct {
	selected, status, warning string
	updates                   chan imeUpdate
	revision                  int
	probe                     func(imeConfig, func(string))
	savePrefs                 func(map[string]any)
}

func computePort(port int) int {
	if port < 1 || port > 65535 {
		return 19421
	}
	return port
}

func computeToken(code string) string {
	digest := sha256.Sum256([]byte("mypeless-compute-v1:" + code))
	return hex.EncodeToString(digest[:])
}

func hostTokenID(token string) string {
	if token == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func classifyRouteKind(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	switch {
	case isCGNATIP(ip):
		return "tailscale"
	case isUsableLANIP(ip):
		return "lan"
	default:
		return "other"
	}
}

func buildIMERoutes(ips []string, port int, verifiedIP string) []imeRoute {
	if len(ips) == 0 {
		return nil
	}
	routes := make([]imeRoute, 0, len(ips))
	for _, ip := range ips {
		routes = append(routes, imeRoute{
			IP:           ip,
			Port:         port,
			Kind:         classifyRouteKind(ip),
			LastVerified: verifiedIP != "" && ip == verifiedIP,
		})
	}
	return routes
}

func (remote *app) computeHost(link string) imeConfig {
	meta := remote.hostsMeta[link]
	room, err := parsePairing(link)
	ips := mergeLocalIPs(meta.ConnectedIP, meta.LocalIPs, nil)
	if err != nil || len(ips) == 0 {
		return imeConfig{}
	}
	port := computePort(meta.ComputePort)
	token := computeToken(room.code)
	verified := strings.TrimSpace(meta.ConnectedIP)
	if verified == "" {
		verified = ips[0]
	}
	return imeConfig{
		HostName:        meta.HostName,
		IP:              ips[0],
		IPs:             ips,
		ComputePort:     port,
		RoomCode:        room.code,
		ComputeToken:    token,
		LastVerifiedIP:  verified,
		LastConnectedAt: meta.LastConnectedAt,
		Routes:          buildIMERoutes(ips, port, verified),
	}
}

func (remote *app) imeSelectionMode() string {
	if remote.ime.selected != "" && slices.Contains(remote.recent, remote.ime.selected) {
		return imeSelectionPinned
	}
	return imeSelectionFollowHost
}

func (remote *app) imeHost() string {
	if slices.Contains(remote.recent, remote.ime.selected) {
		return remote.ime.selected
	}
	// Follow the host App's active connected room first, then best ranked host.
	if current := remote.currentRoomLink(); current != "" && remote.connected && slices.Contains(remote.recent, current) {
		if remote.computeHost(current).IP != "" {
			return current
		}
	}
	if best := remote.preferredHostLink(); best != "" && remote.computeHost(best).IP != "" {
		return best
	}
	for _, link := range remote.recent {
		if remote.computeHost(link).IP != "" {
			return link
		}
	}
	return ""
}

func (remote *app) syncIME() {
	state := &remote.ime
	if !slices.Contains(remote.recent, state.selected) {
		state.selected = ""
	}
	state.revision++
	state.status = ""
	if state.updates == nil {
		return
	}
	select {
	case <-state.updates:
	default:
	}
	activeLink := remote.imeHost()
	config := remote.computeHost(activeLink)
	mode := remote.imeSelectionMode()
	config.ActiveHostID = hostTokenID(config.ComputeToken)
	config.SelectionMode = mode
	config.Revision = state.revision
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	config.UpdatedAt = now.UnixMilli()
	for _, link := range remote.recent {
		candidate := remote.computeHost(link)
		if candidate.IP == "" {
			continue
		}
		if config.IP == "" {
			config = candidate
			config.ActiveHostID = hostTokenID(candidate.ComputeToken)
			config.SelectionMode = mode
			config.Revision = state.revision
			config.UpdatedAt = now.UnixMilli()
		}
		candidate.RoomCode = ""
		config.Hosts = append(config.Hosts, candidate)
	}
	state.updates <- imeUpdate{state.selected, config}
}

func (config *imeConfig) identify() error {
	key, err := identity()
	if err == nil {
		config.DeviceID = hex.EncodeToString(key.Public().(ed25519.PublicKey)[:16])
	}
	return err
}

func (remote *app) syncIMEPrefs() {
	height := normalizeKeyboardHeight(remote.prefs.KeyboardHeight)
	remote.prefs.KeyboardHeight = height
	payload := map[string]any{"keyboardHeight": height}
	if remote.ime.savePrefs != nil {
		remote.ime.savePrefs(payload)
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		_ = mygo.Native("remoteinput").Call(context.Background(), "saveIMEPrefs", payload, nil)
	}()
}

func (remote *app) setKeyboardHeight(height string) {
	remote.prefs.KeyboardHeight = normalizeKeyboardHeight(height)
	if remote.pad.haptic != nil {
		remote.pad.haptic.Selection()
	}
	remote.syncIMEPrefs()
	remote.syncBuiltinKeyboardState()
	remote.savePreferences()
}

func keyboardHeightStatusLabel(height string) string {
	switch normalizeKeyboardHeight(height) {
	case keyboardHeightCompact:
		return "紧凑"
	case keyboardHeightTall:
		return "加高"
	case keyboardHeightExtra:
		return "特高"
	default:
		return "标准 · 默认"
	}
}

func (remote *app) keyboardHeightPicker(th remoteTheme) {
	current := normalizeKeyboardHeight(remote.prefs.KeyboardHeight)
	ctrlBg := cardControlBg(th)
	ui.Box().Style(
		s.Width(s.Fill), s.Height(1),
		s.Background(th.BorderSubtle), s.NoShrink(true),
	)
	ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Text("键盘高度").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
			ui.Text(keyboardHeightStatusLabel(current)).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1))
		})
		ui.Row().Style(
			s.Width(s.Fill), s.Height(36), s.Padding(3), s.Gap(4), s.NoShrink(true),
			s.Background(ctrlBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
			s.Radius(radiusControl), s.Align(s.Center),
		).Children(func() {
			for _, opt := range []struct{ key, label string }{
				{keyboardHeightCompact, "紧凑"},
				{keyboardHeightStandard, "标准"},
				{keyboardHeightTall, "加高"},
				{keyboardHeightExtra, "特高"},
			} {
				k := opt.key
				selected := current == k
				bg := s.Transparent
				fg := th.TextMuted
				if selected {
					bg = th.AccentSoft
					fg = th.AccentText
				}
				ui.Box().Role(ui.RoleButton).Label(opt.label).OnClick(func() {
					remote.setKeyboardHeight(k)
				}).Style(
					s.Grow(1), s.Basis(0), s.Height(28), s.Radius(9),
					s.Background(bg), s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.96)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Text(opt.label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
				})
			}
		})
	})
}

func (remote *app) writeIME(updates <-chan imeUpdate) {
	for update := range updates {
		err := mygo.Secrets.Set("mobile-ime-host", []byte(update.selected))
		if update.config.IP != "" {
			err = errors.Join(err, update.config.identify())
		}
		if update.config.DeviceID == "" {
			update.config = imeConfig{}
		}
		err = errors.Join(err, mygo.Native("remoteinput").Call(context.Background(), "saveIMEConfig", update.config, nil))
		remote.window.Update(func() {
			remote.ime.warning = ""
			if err != nil {
				remote.ime.warning = "输入法配置同步失败，请重新选择主机"
			}
			remote.refresh()
		})
	}
}

// Only the previous primary may fall back to a pre-discovery Mac.
func verifyRoute(ctx context.Context, addr, token string, primary bool, transport http.RoundTripper) bool {
	if transport == nil {
		tr := &http.Transport{DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		transport = tr
	}
	client := http.Client{Timeout: 1500 * time.Millisecond, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/compute/route", nil)
	if err != nil {
		return false
	}
	req.Close = true
	var raw [18]byte
	rand.Read(raw[:])
	nonce := hex.EncodeToString(raw[:])
	req.Header.Set("X-Mypeless-Nonce", nonce)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if primary && resp.StatusCode == http.StatusUnauthorized {
		return true
	}
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("mypeless-route:" + nonce))
	proof, err := base64.StdEncoding.DecodeString(resp.Header.Get("X-Mypeless-Proof"))
	return err == nil && resp.StatusCode == http.StatusNoContent && hmac.Equal(mac.Sum(nil), proof)
}

func pingCompute(config imeConfig, transport http.RoundTripper) string {
	ips := mergeLocalIPs(config.IP, config.IPs, nil)
	if len(ips) < 2 {
		status, _ := pingOne(context.Background(), config, transport)
		return status
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct {
		status string
		ok     bool
	}
	results := make(chan result, len(ips))
	for _, ip := range ips {
		candidate := config
		candidate.IP = ip
		go func() {
			addr := net.JoinHostPort(ip, strconv.Itoa(config.ComputePort))
			if !verifyRoute(ctx, addr, config.ComputeToken, ip == config.IP, transport) {
				results <- result{status: "连接失败，请检查局域网和算力服务"}
				return
			}
			status, ok := pingOne(ctx, candidate, transport)
			results <- result{status, ok}
		}()
	}
	var status string
	for range ips {
		r := <-results
		if r.ok {
			return r.status
		}
		status = r.status
	}
	return status
}

type pingInfo struct {
	OK                 bool     `json:"ok"`
	HostName           string   `json:"hostName,omitempty"`
	OS                 string   `json:"os,omitempty"`
	Version            string   `json:"version,omitempty"`
	ProtocolVersion    int      `json:"protocolVersion,omitempty"`
	UpdateReadyVersion string   `json:"updateReadyVersion,omitempty"`
	MinMobileVersion   string   `json:"minMobileVersion,omitempty"`
	STTEngine          string   `json:"sttEngine,omitempty"`
	AIEnabled          bool     `json:"aiEnabled,omitempty"`
	AIConfigured       bool     `json:"aiConfigured,omitempty"`
	RemoteEnabled      *bool    `json:"remoteEnabled,omitempty"`
	InjectEnabled      *bool    `json:"injectEnabled,omitempty"`
	ScreenAvailable    *bool    `json:"screenAvailable,omitempty"`
	SharedMicActive    bool     `json:"sharedMicActive,omitempty"`
	Caps               []string `json:"caps,omitempty"`
}

func pingOne(ctx context.Context, config imeConfig, transport http.RoundTripper) (string, bool) {
	_, status, ok := pingOneDetail(ctx, config, transport)
	return status, ok
}

func pingOneDetail(ctx context.Context, config imeConfig, transport http.RoundTripper) (pingInfo, string, bool) {
	if transport == nil {
		tr := &http.Transport{DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		transport = tr
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	addr := net.JoinHostPort(config.IP, strconv.Itoa(config.ComputePort))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/compute/ping", nil)
	if err != nil {
		return pingInfo{}, "主机地址无效", false
	}
	req.Close = true
	req.Header.Set("Authorization", "Bearer "+config.ComputeToken)
	req.Header.Set("X-Mypeless-Device-ID", config.DeviceID)
	response, err := client.Do(req)
	if err != nil {
		return pingInfo{}, "连接失败，请检查局域网和算力服务", false
	}
	defer response.Body.Close()
	var result pingInfo
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&result) != nil || !result.OK {
		return pingInfo{}, "算力服务未就绪，请检查配对", false
	}
	ai := "关"
	if result.AIEnabled {
		ai = "开"
	}
	return result, "已连通 · STT " + result.STTEngine + " · AI " + ai, true
}

func (remote *app) testIME(config imeConfig) {
	remote.ime.revision++
	revision := remote.ime.revision
	remote.ime.status = "测试中…"
	remote.refresh()
	done := func(status string) {
		if remote.ime.revision == revision {
			remote.ime.status = status
			remote.refresh()
		}
	}
	if remote.ime.probe != nil {
		remote.ime.probe(config, done)
		return
	}
	go func() {
		status := "无法读取设备密钥"
		if config.identify() == nil {
			status = pingCompute(config, nil)
		}
		remote.window.Update(func() { done(status) })
	}()
}

func (remote *app) refreshNativeStatus() {
	if remote.window == nil {
		return
	}
	go func() {
		plugin := mygo.Native("remoteinput")
		var kb struct {
			Enabled  bool   `json:"enabled"`
			Platform string `json:"platform"`
		}
		kbOK := plugin.Call(context.Background(), "keyboardStatus", nil, &kb) == nil
		var mic struct {
			Supported    bool   `json:"supported"`
			Preferred    string `json:"preferred"`
			AudioProfile string `json:"audioProfile"`
		}
		micOK := plugin.Call(context.Background(), "micModeStatus", nil, &mic) == nil
		remote.window.Update(func() {
			if kbOK {
				remote.keyboardKnown = true
				remote.keyboardEnabled = kb.Enabled
				remote.keyboardPlatform = kb.Platform
			}
			if micOK {
				remote.micModeSupported = mic.Supported
				remote.micModePreferred = mic.Preferred
				if mic.AudioProfile != "" {
					remote.audioProfile = mic.AudioProfile
				}
			}
			remote.refresh()
		})
	}()
}

func (remote *app) openKeyboardSettings(picker bool) {
	if remote.openSettingsAction != nil {
		remote.openSettingsAction(picker)
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		_ = mygo.Native("remoteinput").Call(context.Background(), "openAppSettings", map[string]bool{"picker": picker}, nil)
	}()
}

func (remote *app) showSystemMicModes() {
	if remote.showMicModesAction != nil {
		remote.showMicModesAction()
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		var mic struct {
			Supported bool   `json:"supported"`
			Preferred string `json:"preferred"`
		}
		if mygo.Native("remoteinput").Call(context.Background(), "showMicModes", nil, &mic) == nil {
			remote.window.Update(func() {
				remote.micModeSupported = mic.Supported
				remote.micModePreferred = mic.Preferred
				remote.refresh()
			})
		}
	}()
}

func micModeDisplayLabel(mode string) string {
	switch mode {
	case "voiceIsolation":
		return "语音突显"
	case "wideSpectrum":
		return "宽谱"
	default:
		return "标准"
	}
}

func settingsCard(th remoteTheme, content func()) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(13, 14), s.Gap(9),
		s.Background(th.Surface),
		s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(content)
}

func imePackStatusMessage(status string) (text, tone string) {
	switch status {
	case "synced":
		return "已同步电脑个人词库", "success"
	case "syncing", "waiting":
		return "正在同步个人词库…", "pending"
	case "denied":
		return "请升级电脑端后重试", "warning"
	case "update":
		return "请更新应用以匹配词库版本", "warning"
	case "unavailable":
		return "电脑端词库暂不可用，请检查注音表", "danger"
	case "failed":
		return "同步失败，请稍后重试", "danger"
	default:
		return status, "muted"
	}
}

func imeStatusSemantic(status string, th remoteTheme) (fg, bg, border s.Color, hint string) {
	switch {
	case strings.HasPrefix(status, "已连通"):
		return th.SuccessText, th.SuccessSoft, th.Success.Alpha(0.28), ""
	case status == "测试中…":
		return th.TextMuted, cardControlBg(th), th.BorderSubtle, ""
	default:
		return th.DangerText, th.DangerSoft, th.Danger.Alpha(0.30), "可点「查找局域网电脑」刷新电脑局域网 IP 后重试"
	}
}

func imeHostDisplay(meta recentHost, computed imeConfig) (name, osLabel, ipLabel string) {
	name = strings.TrimSpace(meta.HostName)
	if name == "" {
		name = "未命名电脑"
	}
	osLabel = osDisplayLabel(normalizeHostOS(meta.OS, meta.HostName))
	ip := strings.TrimSpace(meta.ConnectedIP)
	if ip == "" {
		ip = strings.TrimSpace(computed.IP)
	}
	if ip == "" {
		ipLabel = "暂无局域网地址"
	} else {
		ipLabel = ip
	}
	return name, osLabel, ipLabel
}

func (remote *app) openLANDiscoveryFromSettings() {
	remote.settings = false
	remote.hostMenuOpen = false
	if remote.connected || remote.connecting {
		remote.disconnect()
	}
	remote.manualPair = false
	remote.startLANDiscovery()
}

func (remote *app) imeSettings() {
	th := remotePalette(ui.Current().Theme().Dark)
	ctrlBg := cardControlBg(th)

	// Card 1: 系统语音输入法
	settingsCard(th, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text("系统语音输入法").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.Text))
			if remote.keyboardKnown {
				badgeText := "尚未开启"
				badgeBg := th.WarningSoft
				badgeBorder := th.Warning.Alpha(0.32)
				badgeFg := th.WarningText
				if remote.keyboardEnabled {
					badgeText = "✓ 已启用"
					badgeBg = th.SuccessSoft
					badgeBorder = th.Success.Alpha(0.32)
					badgeFg = th.SuccessText
				}
				ui.Box().Style(
					s.Padding(3, 10), s.Background(badgeBg),
					s.BorderWidth(1), s.BorderColor(badgeBorder),
					s.Radius(radiusPill), s.NoShrink(true),
				).Children(func() {
					ui.Text(badgeText).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(badgeFg), s.MaxLines(1))
				})
			}
		})
		if remote.keyboardPlatform == "android" {
			ui.Text("1. 在系统输入法设置勾选「Mypeless 语音输入法」\n2. 切换到 Mypeless 即可调用电脑算力").Style(s.FontSize(13), s.TextColor(th.TextMuted), s.LineHeight(1.4))
		} else {
			ui.Text("1. 点下方按钮前往「设置 → Mypeless Remote → 键盘」\n2. 开启「Mypeless 键盘」与「允许完全访问」").Style(s.FontSize(13), s.TextColor(th.TextMuted), s.LineHeight(1.4))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			if remote.keyboardPlatform == "android" {
				if !remote.keyboardEnabled {
					button("前往开启输入法 →", func() { remote.openKeyboardSettings(false) }).Style(
						s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(14),
						s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
					)
					return
				}
				button("系统输入法设置", func() { remote.openKeyboardSettings(false) }).Style(
					s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
					s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
				)
				button("切换输入法", func() { remote.openKeyboardSettings(true) }).Style(
					s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
					s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
				)
				return
			}
			ctaLabel := "一键前往开启键盘 →"
			if remote.keyboardEnabled {
				ctaLabel = "检查键盘与完全访问设置"
			}
			btn := button(ctaLabel, func() { remote.openKeyboardSettings(false) }).Style(
				s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(14),
			)
			if !remote.keyboardEnabled {
				btn.Style(s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White))
			} else {
				btn.Style(s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text))
			}
		})
		remote.keyboardHeightPicker(th)
	})

	// Card 2: 个人拼音词库
	settingsCard(th, func() {
		ui.Text("个人拼音词库").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.Text))
		ui.Text("连接电脑后自动同步个人常用词到系统键盘，仅保存在本机。").Style(s.FontSize(13), s.TextColor(th.TextMuted), s.LineHeight(1.4))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			if remote.peer != nil && remote.peer.pack != nil && remote.hasControl() {
				button("立即同步", func() { remote.packRefresh(true) }).Style(
					s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
					s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText),
				)
			}
			button("清除个人词库", func() { remote.packJob(packJob{op: "remove"}) }).Style(
				s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
				s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.DangerText),
			)
		})
		if remote.packStatus != "" {
			msg, tone := imePackStatusMessage(remote.packStatus)
			fg, bg, border := th.TextMuted, ctrlBg, th.BorderSubtle
			switch tone {
			case "success":
				fg, bg, border = th.SuccessText, th.SuccessSoft, th.Success.Alpha(0.28)
			case "pending":
				fg, bg, border = th.AccentText, th.AccentSoft, th.Accent.Alpha(0.28)
			case "warning":
				fg, bg, border = th.WarningText, th.WarningSoft, th.Warning.Alpha(0.28)
			case "danger":
				fg, bg, border = th.DangerText, th.DangerSoft, th.Danger.Alpha(0.30)
			}
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(9, 12), s.Radius(radiusControl),
				s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.NoShrink(true),
			).Children(func() {
				ui.Text(msg).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(fg), s.LineHeight(1.35))
			})
		}
	})

	// Card 3: 输入法算力主机
	settingsCard(th, func() {
		lang := mobileLocale(ui.Current())
		imeMode := remote.imeSelectionMode()
		modeText := i18n.T(lang, "mobile.ime.mode.followHost")
		if imeMode == imeSelectionPinned {
			modeText = i18n.T(lang, "mobile.ime.mode.pinned")
		}
		restoreText := i18n.T(lang, "mobile.ime.mode.restoreFollow")
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text("输入法算力主机").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.Text))
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				badgeBg, badgeFg := ctrlBg, th.TextMuted
				if imeMode == imeSelectionFollowHost {
					badgeBg, badgeFg = th.AccentSoft, th.AccentText
				}
				ui.Box().Style(s.Padding(2, 8), s.Radius(radiusPill), s.Background(badgeBg), s.NoShrink(true)).Children(func() {
					ui.Text(modeText).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(badgeFg), s.MaxLines(1))
				})
				if imeMode == imeSelectionPinned {
					ui.Box().Role(ui.RoleButton).Label(restoreText).OnClick(func() {
						remote.ime.selected = ""
						remote.syncIME()
						remote.refresh()
					}).Style(s.Padding(2, 8), s.Radius(radiusPill), s.Background(th.AccentSoft), s.NoShrink(true)).Children(func() {
						ui.Text(restoreText).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
					})
				}
			})
		})
		selected := remote.imeHost()
		if len(remote.recent) > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
				for _, item := range remote.recent {
					link := item
					meta := remote.hostsMeta[link]
					computed := remote.computeHost(link)
					hostName, osLabel, ipLabel := imeHostDisplay(meta, computed)
					isSelected := selected == link
					accessibleLabel := hostName + " · " + osLabel + " · " + ipLabel
					if isSelected {
						accessibleLabel = "✓ " + accessibleLabel
					}
					rowBg, rowBorder := ctrlBg, th.BorderSubtle
					titleFg, subFg := th.Text, th.TextMuted
					if isSelected {
						rowBg = th.AccentSoft
						rowBorder = th.Accent.Alpha(0.35)
						titleFg = th.AccentText
						subFg = th.AccentText.Alpha(0.84)
					}
					ui.Row().Role(ui.RoleButton).Label(accessibleLabel).Disabled(computed.IP == "").OnClick(func() {
						remote.ime.selected = link
						remote.syncIME()
						remote.refresh()
					}).Style(
						s.Width(s.Fill), s.Padding(8, 12), s.Gap(8),
						s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder),
						s.Radius(radiusControl), s.Align(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.98)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(hostName).Style(
								s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(titleFg),
								s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
							)
							ui.Text(osLabel+" · "+ipLabel).Style(
								s.FontSize(12.5), s.TextColor(subFg),
								s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
							)
						})
						if isSelected {
							ui.Box().Style(
								s.Padding(3, 8), s.Radius(radiusPill),
								s.Background(th.Accent.Alpha(0.18)), s.NoShrink(true),
							).Children(func() {
								ui.Text("✓ 当前").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
							})
						}
					})
				}
			})
		}
		config := remote.computeHost(selected)
		if config.IP == "" {
			ui.Text("请先连接局域网内的电脑，或查找附近设备刷新地址").Style(s.FontSize(12.5), s.TextColor(th.TextMuted), s.LineHeight(1.4))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			button("测试算力连接", func() { remote.testIME(config) }).Style(
				s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
				s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			).Disabled(config.IP == "" || remote.ime.status == "测试中…")
			button("查找局域网电脑", func() { remote.openLANDiscoveryFromSettings() }).Style(
				s.Height(40), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13.5),
				s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText),
			)
		})
		if remote.ime.status != "" {
			fg, bg, border, hint := imeStatusSemantic(remote.ime.status, th)
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(3),
				s.Radius(radiusControl), s.Background(bg),
				s.BorderWidth(1), s.BorderColor(border), s.NoShrink(true),
			).Children(func() {
				ui.Text(remote.ime.status).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.LineHeight(1.35))
				if hint != "" {
					ui.Text(hint).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.LineHeight(1.35))
				}
			})
		}
		if remote.ime.warning != "" {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(radiusControl),
				s.Background(th.DangerSoft), s.BorderWidth(1), s.BorderColor(th.Danger.Alpha(0.30)), s.NoShrink(true),
			).Children(func() {
				ui.Text(remote.ime.warning).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(th.DangerText), s.LineHeight(1.35))
			})
		}
	})
}
