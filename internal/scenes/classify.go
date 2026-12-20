package scenes

import (
	"regexp"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

var appKinds = func() map[string]domain.SceneKind {
	names := map[string]domain.SceneKind{
		"visual studio code": domain.SceneCodeComment, "vs code": domain.SceneCodeComment,
		"sublime text": domain.SceneCodeComment, "windows terminal": domain.SceneCodeComment,
		"claude code": domain.SceneCodeComment, "intellij idea": domain.SceneCodeComment,
		"zed preview": domain.SceneCodeComment, "android studio": domain.SceneCodeComment,
		"agent speed": domain.SceneCodeComment,
		"apple mail":  domain.SceneEmail, "apple notes": domain.SceneMeetingNotes,
		"microsoft outlook": domain.SceneEmail, "google docs": domain.SceneMeetingNotes,
	}
	for kind, aliases := range map[domain.SceneKind]string{
		domain.SceneCodeComment: `code vscode vscodeinsiders cursor windsurf xcode goland goland64 idea idea64 intellij pycharm pycharm64 webstorm webstorm64 rustrover rustrover64 clion clion64 rider rider64 phpstorm phpstorm64 datagrip rubymine zed sublime_text sublimetext ghostty terminal windowsterminal iterm iterm2 warp warp-stable wezterm wezterm-gui alacritty herdr antigravity
			dev.herdr.app com.herdr.app dev.zed.zed-preview opencode com.google.android.studio trae kiro vscodium kitty tabby hyper neovide cmux io.github.zoefix.agentspeed
			codex github gitlab linear jira com.todesktop.230313mzl4w4u92 dev.warp.warp-stable com.sublimetext.4 com.sublimetext.3`,
		domain.SceneSocialReply:  `微信 wechat weixin wechatappex wechatmac 飞书 feishu lark larkdesktop slack slackmacgap discord telegram telegramdesktop 钉钉 dingtalk qq messages imessage ichat whatsapp signal x twitter com.tencent.xinwechat com.electron.lark com.tencent.qq com.apple.mobilesms`,
		domain.SceneEmail:        `mail outlook spark mimestream gmail com.readdle.smartemail`,
		domain.SceneMeetingNotes: `notion obsidian notes bear craft typora net.shinyfrog.bear com.lukilabs.lukiapp`,
	} {
		for _, alias := range strings.Fields(aliases) {
			names[alias] = kind
		}
	}
	return names
}()

var titleBrand = regexp.MustCompile(`(?i)\b(github|gitlab|linear|jira|codex|claude code|visual studio code|vs code|cursor|xcode|slack|discord|telegram|wechat|whatsapp|twitter|gmail|outlook|notion|google docs)\b|微信|飞书|钉钉`)

func Classify(app domain.ActiveAppContext) domain.SceneKind {
	for _, value := range []string{app.BundleID, app.AppName} {
		name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".exe")
		if strings.HasPrefix(name, "com.jetbrains.") {
			return domain.SceneCodeComment
		}
		if kind := appKinds[name]; kind != "" {
			return kind
		}
		if index := strings.LastIndexAny(name, `.\/`); index >= 0 {
			if kind := appKinds[name[index+1:]]; kind != "" {
				return kind
			}
		}
	}
	if kind := appKinds[strings.ToLower(titleBrand.FindString(app.WindowTitle))]; kind != "" {
		return kind
	}
	return domain.ScenePolish
}
