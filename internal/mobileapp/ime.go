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
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type imeConfig struct {
	Hosts        []imeConfig `json:"hosts,omitempty"`
	HostName     string      `json:"hostName"`
	IP           string      `json:"ip"`
	IPs          []string    `json:"ips,omitempty"`
	ComputePort  int         `json:"computePort"`
	RoomCode     string      `json:"roomCode"`
	ComputeToken string      `json:"computeToken"`
	DeviceID     string      `json:"deviceID"`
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

func (remote *app) computeHost(link string) imeConfig {
	meta := remote.hostsMeta[link]
	room, err := parsePairing(link)
	ips := mergeLocalIPs(meta.ConnectedIP, meta.LocalIPs, nil)
	if err != nil || len(ips) == 0 {
		return imeConfig{}
	}
	return imeConfig{HostName: meta.HostName, IP: ips[0], IPs: ips, ComputePort: computePort(meta.ComputePort), RoomCode: room.code, ComputeToken: computeToken(room.code)}
}

func (remote *app) imeHost() string {
	if slices.Contains(remote.recent, remote.ime.selected) {
		return remote.ime.selected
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
	config := remote.computeHost(remote.imeHost())
	for _, link := range remote.recent {
		candidate := remote.computeHost(link)
		if candidate.IP == "" {
			continue
		}
		if config.IP == "" {
			config = candidate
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
	client := http.Client{Timeout: 1500 * time.Millisecond, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/compute/route", nil)
	if err != nil {
		return false
	}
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

func pingOne(ctx context.Context, config imeConfig, transport http.RoundTripper) (string, bool) {
	client := http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	addr := net.JoinHostPort(config.IP, strconv.Itoa(config.ComputePort))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/compute/ping", nil)
	if err != nil {
		return "主机地址无效", false
	}
	req.Header.Set("Authorization", "Bearer "+config.ComputeToken)
	req.Header.Set("X-Mypeless-Device-ID", config.DeviceID)
	response, err := client.Do(req)
	if err != nil {
		return "连接失败，请检查局域网和算力服务", false
	}
	defer response.Body.Close()
	var result struct {
		OK, AIEnabled bool
		STTEngine     string
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&result) != nil || !result.OK {
		return "算力服务未就绪，请检查配对", false
	}
	ai := "关"
	if result.AIEnabled {
		ai = "开"
	}
	return "已连通 · STT " + result.STTEngine + " · AI " + ai, true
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

func (remote *app) imeSettings() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Background(s.Palette.Surface), s.Radius(18), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("系统语音输入法").Style(s.FontSize(16), s.FontWeight(s.Bold))
			if remote.keyboardKnown {
				badgeText := "尚未开启"
				badgeBg := s.Hex("#d97706")
				if remote.keyboardEnabled {
					badgeText = "✓ 已启用"
					badgeBg = s.Hex("#16a34a")
				}
				ui.Box().Style(s.Padding(3, 9), s.Background(badgeBg), s.Radius(9)).Children(func() {
					ui.Text(badgeText).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.RGB(255, 255, 255)))
				})
			}
		})
		if remote.keyboardPlatform == "android" {
			ui.Text("1. 前往系统输入法设置勾选「Mypeless 语音输入法」\n2. 在任意输入框切换到 Mypeless 即可调用电脑算力").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.4))
		} else {
			ui.Text("1. 点下方按钮直达「设置 → Mypeless Remote → 键盘」\n2. 打开「Mypeless 键盘」与「允许完全访问」即可在任意 App 调用电脑算力").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.4))
		}
		ctaLabel := "一键前往开启键盘 →"
		if remote.keyboardEnabled {
			ctaLabel = "检查键盘与完全访问设置"
		}
		row(func() {
			btn := button(ctaLabel, func() { remote.openKeyboardSettings(false) })
			if !remote.keyboardEnabled {
				btn.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
			} else {
				btn.Style(s.Background(s.Palette.Background))
			}
			if remote.keyboardPlatform == "android" && remote.keyboardEnabled {
				button("切换输入法", func() { remote.openKeyboardSettings(true) }).Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
			}
		})
		tr := func(key string, args ...any) string { return i18n.T(i18n.DetectUILanguage(), "ime."+key, args...) }
		ui.Text(tr("title")).Style(s.FontWeight(s.Semibold))
		if remote.peer != nil && remote.peer.pack != nil && remote.peer.pack.code != "" && remote.hasControl() {
			ui.Text(tr("code", remote.peer.pack.code))
			button(tr("select"), func() { remote.packRefresh(true) })
		}
		button(tr("remove"), func() { remote.packJob(packJob{op: "remove"}) })
		if remote.packStatus != "" {
			ui.Text(tr(remote.packStatus))
		}
		ui.Text("输入法算力主机（仅用于系统键盘）").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
		selected := remote.imeHost()
		for _, link := range remote.recent {
			meta := remote.hostsMeta[link]
			label := meta.HostName + " · " + meta.OS + " · " + meta.ConnectedIP
			if selected == link {
				label = "✓ " + label
			}
			row(func() {
				button(label, func() { remote.ime.selected = link; remote.syncIME(); remote.refresh() }).Style(s.Background(s.Palette.Background)).Disabled(remote.computeHost(link).IP == "")
			})
		}
		config := remote.computeHost(selected)
		if config.IP == "" {
			ui.Text("请先连接局域网内的电脑").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		}
		row(func() {
			button("测试算力连接", func() { remote.testIME(config) }).Style(s.Background(s.Palette.Background)).Disabled(config.IP == "" || remote.ime.status == "测试中…")
		})
		if remote.ime.status != "" {
			ui.Text(remote.ime.status).Style(s.FontSize(13), s.TextColor(accent))
		}
		if remote.ime.warning != "" {
			ui.Text(remote.ime.warning).Style(s.FontSize(13), s.TextColor(s.Hex("#dc2626")))
		}
	})
}
