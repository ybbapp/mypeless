package mobileapp

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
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
	"github.com/egoist/mygo/ui"
)

type imeConfig struct {
	HostName     string `json:"hostName"`
	IP           string `json:"ip"`
	ComputePort  int    `json:"computePort"`
	RoomCode     string `json:"roomCode"`
	ComputeToken string `json:"computeToken"`
	DeviceID     string `json:"deviceID"`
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
	if err != nil || normalizeHostOS(meta.OS, meta.HostName) != "macos" || !localIP(net.ParseIP(meta.ConnectedIP)) {
		return imeConfig{}
	}
	return imeConfig{HostName: meta.HostName, IP: meta.ConnectedIP, ComputePort: computePort(meta.ComputePort), RoomCode: room.code, ComputeToken: computeToken(room.code)}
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
	state.updates <- imeUpdate{state.selected, remote.computeHost(remote.imeHost())}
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

func pingCompute(config imeConfig, transport http.RoundTripper) string {
	client := http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	addr := net.JoinHostPort(config.IP, strconv.Itoa(config.ComputePort))
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/compute/ping", nil)
	if err != nil {
		return "主机地址无效"
	}
	req.Header.Set("Authorization", "Bearer "+config.ComputeToken)
	req.Header.Set("X-Mypeless-Device-ID", config.DeviceID)
	response, err := client.Do(req)
	if err != nil {
		return "连接失败，请检查局域网和算力服务"
	}
	defer response.Body.Close()
	var result struct {
		OK, AIEnabled bool
		STTEngine     string
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&result) != nil || !result.OK {
		return "算力服务未就绪，请检查配对"
	}
	ai := "关"
	if result.AIEnabled {
		ai = "开"
	}
	return "已连通 · STT " + result.STTEngine + " · AI " + ai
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

func (remote *app) imeSettings() {
	ui.Text("输入法算力主机")
	selected := remote.imeHost()
	for _, link := range remote.recent {
		meta := remote.hostsMeta[link]
		label := meta.HostName + " · " + meta.OS + " · " + meta.ConnectedIP
		if selected == link {
			label = "✓ " + label
		}
		row(func() {
			button(label, func() { remote.ime.selected = link; remote.syncIME(); remote.refresh() }).Disabled(remote.computeHost(link).IP == "")
		})
	}
	config := remote.computeHost(selected)
	if config.IP == "" {
		ui.Text("请先连接局域网内的 Mac")
	}
	row(func() {
		button("测试算力连接", func() { remote.testIME(config) }).Disabled(config.IP == "" || remote.ime.status == "测试中…")
	})
	if remote.ime.status != "" {
		ui.Text(remote.ime.status)
	}
	if remote.ime.warning != "" {
		ui.Text(remote.ime.warning)
	}
}
