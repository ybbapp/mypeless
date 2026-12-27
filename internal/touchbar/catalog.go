package touchbar

import (
	"slices"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	ProfileBrowser  = "browser"
	ProfileIDE      = "ide"
	ProfileTerminal = "terminal"
	ProfileFinder   = "finder"
	ProfileChat     = "chat"
	ProfileMedia    = "media"
	ProfileGeneral  = "general"
)

func keyItem(id, label, short, icon, key string, mods ...domain.RemoteModifier) domain.TouchBarItem {
	return domain.TouchBarItem{
		ID:        id,
		Label:     label,
		Short:     short,
		Icon:      icon,
		Kind:      domain.TouchBarKindKey,
		Key:       key,
		Modifiers: mods,
		Group:     domain.TouchBarGroupApp,
	}
}

func mediaItem(id, label, short, icon, action string) domain.TouchBarItem {
	return domain.TouchBarItem{
		ID:     id,
		Label:  label,
		Short:  short,
		Icon:   icon,
		Kind:   domain.TouchBarKindMedia,
		Action: action,
		Group:  domain.TouchBarGroupApp,
	}
}

func aiItem(id, label, short, icon, action string) domain.TouchBarItem {
	return domain.TouchBarItem{
		ID:     id,
		Label:  label,
		Short:  short,
		Icon:   icon,
		Kind:   domain.TouchBarKindAI,
		Action: action,
		Accent: true,
		Group:  domain.TouchBarGroupApp,
	}
}

var xcodeMatchApps = []string{
	"com.apple.dt.xcode",
	"xcode",
}

var xcodeIDEItems = []domain.TouchBarItem{
	keyItem("xcode.open_quickly", "快速打开", "快开", "file-search", "o", domain.RemoteCmd, domain.RemoteShift),
	keyItem("xcode.run", "运行", "运行", "play", "r", domain.RemoteCmd),
	keyItem("xcode.stop", "停止", "停止", "square-stop", ".", domain.RemoteCmd),
	keyItem("xcode.comment", "注释", "注释", "code", "/", domain.RemoteCmd),
	keyItem("xcode.navigator", "导航栏", "导航", "panel-left", "0", domain.RemoteCmd),
}

var jetbrainsMatchApps = []string{
	"com.jetbrains.",
	"com.google.android.studio",
	"intellij",
	"intellij idea",
	"idea",
	"idea64",
	"goland",
	"goland64",
	"webstorm",
	"webstorm64",
	"pycharm",
	"pycharm64",
	"clion",
	"clion64",
	"rustrover",
	"rider",
	"phpstorm",
	"android studio",
}

var jetbrainsIDEItems = []domain.TouchBarItem{
	keyItem("jetbrains.find_file", "找文件", "文件", "file-search", "o", domain.RemoteCmd, domain.RemoteShift),
	keyItem("jetbrains.find_action", "搜动作", "动作", "command", "a", domain.RemoteCmd, domain.RemoteShift),
	keyItem("jetbrains.comment", "注释", "注释", "code", "/", domain.RemoteCmd),
	keyItem("jetbrains.search_in_files", "全局搜", "全局搜", "search", "f", domain.RemoteCmd, domain.RemoteShift),
	keyItem("jetbrains.recent_files", "最近文件", "最近", "folder", "e", domain.RemoteCmd),
}

var builtinCatalog = []domain.TouchBarProfile{
	{
		ID:   ProfileBrowser,
		Name: "浏览器",
		MatchApps: []string{
			// macOS bundle IDs
			"com.apple.safari",
			"com.google.chrome",
			"company.thebrowser.browser",
			"company.thebrowser.dia",
			"app.zen-browser.",
			"io.github.zen-browser.",
			"org.mozilla.firefox",
			"com.microsoft.edgemac",
			"com.brave.browser",
			"com.kagi.kagimacos",
			"com.operasoftware.opera",
			"com.vivaldi.vivaldi",
			// App & Windows process names
			"safari",
			"chrome",
			"google chrome",
			"chromium",
			"arc",
			"zen",
			"zen browser",
			"firefox",
			"mozilla firefox",
			"edge",
			"msedge",
			"microsoft edge",
			"brave",
			"brave browser",
			"dia",
			"orion",
			"opera",
			"vivaldi",
		},
		Items: []domain.TouchBarItem{
			keyItem("browser.back", "后退", "后退", "arrow-left", "[", domain.RemoteCmd),
			keyItem("browser.forward", "前进", "前进", "arrow-right", "]", domain.RemoteCmd),
			keyItem("browser.address_bar", "地址栏", "地址栏", "globe", "l", domain.RemoteCmd),
			keyItem("browser.find", "查找", "查找", "search", "f", domain.RemoteCmd),
			keyItem("browser.reopen_tab", "恢复标签", "恢复", "rotate-ccw", "t", domain.RemoteCmd, domain.RemoteShift),
		},
	},
	{
		ID:   ProfileIDE,
		Name: "代码编辑器",
		MatchApps: []string{
			// macOS bundle IDs
			"com.microsoft.vscode",
			"com.todesktop.230313mzl4w4u92",
			"com.apple.dt.xcode",
			"dev.zed.zed",
			"com.exafunction.windsurf",
			"com.codeium.windsurf",
			"com.jetbrains.",
			"com.google.android.studio",
			"com.sublimetext.",
			"com.vscodium",
			// App & Windows process names
			"code",
			"vscode",
			"vs code",
			"visual studio code",
			"cursor",
			"xcode",
			"zed",
			"zed preview",
			"windsurf",
			"intellij",
			"intellij idea",
			"idea",
			"idea64",
			"goland",
			"goland64",
			"webstorm",
			"webstorm64",
			"pycharm",
			"pycharm64",
			"clion",
			"clion64",
			"rustrover",
			"rider",
			"phpstorm",
			"android studio",
			"sublime text",
			"sublime_text",
			"vscodium",
			"trae",
			"kiro",
			"antigravity",
		},
		Items: []domain.TouchBarItem{
			keyItem("ide.find_file", "找文件", "文件", "file-search", "p", domain.RemoteCmd),
			keyItem("ide.command_palette", "命令面板", "命令", "command", "p", domain.RemoteCmd, domain.RemoteShift),
			keyItem("ide.comment", "注释", "注释", "code", "/", domain.RemoteCmd),
			keyItem("ide.toggle_sidebar", "侧栏", "侧栏", "panel-left", "b", domain.RemoteCmd),
			keyItem("ide.toggle_terminal", "终端", "终端", "terminal", "`", domain.RemoteCtrl),
		},
	},
	{
		ID:   ProfileTerminal,
		Name: "终端",
		MatchApps: []string{
			// macOS bundle IDs
			"dev.herdr.app",
			"com.herdr.app",
			"com.apple.terminal",
			"com.googlecode.iterm2",
			"com.mitchellh.ghostty",
			"dev.warp.warp-stable",
			"com.github.wez.wezterm",
			"org.alacritty",
			"io.alacritty",
			"net.kovidgoyal.kitty",
			"co.zeit.hyper",
			// App & Windows process names
			"herdr",
			"terminal",
			"iterm",
			"iterm2",
			"ghostty",
			"warp",
			"warp-stable",
			"wezterm",
			"wezterm-gui",
			"alacritty",
			"kitty",
			"windows terminal",
			"windowsterminal",
			"wt",
			"powershell",
			"pwsh",
			"cmd",
			"conemu",
			"cmux",
			"tabby",
			"hyper",
		},
		Items: []domain.TouchBarItem{
			keyItem("terminal.interrupt", "中断", "⌃C", "square-stop", "c", domain.RemoteCtrl),
			keyItem("terminal.clear", "清屏", "清屏", "eraser", "l", domain.RemoteCtrl),
			keyItem("terminal.history", "搜历史", "历史", "search", "r", domain.RemoteCtrl),
			keyItem("terminal.split", "分屏", "分屏", "panel-left", "d", domain.RemoteCmd),
			keyItem("terminal.clear_line", "清行", "⌃U", "delete", "u", domain.RemoteCtrl),
		},
	},
	{
		ID:   ProfileFinder,
		Name: "文件管理",
		MatchApps: []string{
			// macOS bundle IDs
			"com.apple.finder",
			"com.cocoatech.pathfinder",
			"com.binarynights.forklift",
			// App & Windows process names
			"finder",
			"访达",
			"explorer",
			"file explorer",
			"windows explorer",
			"path finder",
			"forklift",
		},
		Items: []domain.TouchBarItem{
			keyItem("finder.quick_look", "预览", "预览", "eye", "space"),
			keyItem("finder.parent_dir", "上级", "上级", "arrow-up", "up", domain.RemoteCmd),
			keyItem("finder.new_folder", "新文件夹", "新建", "folder-plus", "n", domain.RemoteCmd, domain.RemoteShift),
			keyItem("finder.rename", "重命名", "改名", "pencil", "enter"),
			keyItem("finder.trash", "废纸篓", "删除", "trash", "backspace", domain.RemoteCmd),
		},
	},
	{
		ID:   ProfileChat,
		Name: "聊天沟通",
		MatchApps: []string{
			// macOS bundle IDs
			"com.tencent.xinwechat",
			"com.tencent.wechat",
			"com.electron.lark",
			"com.bytedance.lark",
			"com.larksuite.",
			"com.tinyspeck.slackmacgap",
			"com.hnc.discord",
			"com.apple.mobilesms",
			"ru.keepcoder.telegram",
			"org.telegram.desktop",
			"net.whatsapp.whatsapp",
			"desktop.whatsapp",
			"com.tencent.qq",
			"com.alibaba.dingtalk",
			"org.whispersystems.signal-desktop",
			// App & Windows process names
			"wechat",
			"微信",
			"weixin",
			"wechatappex",
			"feishu",
			"飞书",
			"lark",
			"larkdesktop",
			"slack",
			"discord",
			"messages",
			"信息",
			"imessage",
			"telegram",
			"telegramdesktop",
			"whatsapp",
			"dingtalk",
			"钉钉",
			"qq",
			"signal",
		},
		Items: []domain.TouchBarItem{
			keyItem("chat.search", "搜索", "搜索", "search", "f", domain.RemoteCmd),
			keyItem("chat.newline", "换行", "换行", "corner-down-left", "enter", domain.RemoteShift),
			aiItem("chat.ai_polish", "AI 润色", "润色", "sparkles", domain.TouchBarAIPolishSelection),
			aiItem("chat.ai_translate", "AI 翻译", "翻译", "languages", domain.TouchBarAITranslateSelection),
			keyItem("chat.select_all", "全选", "全选", "check-square", "a", domain.RemoteCmd),
		},
	},
	{
		ID:   ProfileMedia,
		Name: "影音播放",
		MatchApps: []string{
			// macOS bundle IDs
			"com.apple.music",
			"com.spotify.client",
			"com.colliderli.iina",
			"org.videolan.vlc",
			"com.apple.quicktimeplayerx",
			"com.apple.podcasts",
			"com.apple.tv",
			"com.netease.163music",
			"com.tencent.qqmusic",
			// App & Windows process names
			"music",
			"音乐",
			"apple music",
			"spotify",
			"iina",
			"vlc",
			"vlc media player",
			"quicktime",
			"quicktime player",
			"podcasts",
			"播客",
			"neteasemusic",
			"网易云音乐",
			"qqmusic",
			"mpv",
			"potplayer",
			"foobar2000",
		},
		Items: []domain.TouchBarItem{
			keyItem("media.fullscreen", "全屏", "全屏", "maximize", "f", domain.RemoteCmd, domain.RemoteCtrl),
			keyItem("media.seek_back", "快退", "快退", "rewind", "left"),
			keyItem("media.seek_forward", "快进", "快进", "fast-forward", "right"),
			keyItem("media.search", "搜索", "搜索", "search", "f", domain.RemoteCmd),
		},
	},
	{
		ID:   ProfileGeneral,
		Name: "通用",
		Items: []domain.TouchBarItem{
			keyItem("general.spotlight", "聚焦", "聚焦", "search", "space", domain.RemoteCmd),
			keyItem("general.find", "查找", "查找", "file-search", "f", domain.RemoteCmd),
			keyItem("general.save", "保存", "保存", "save", "s", domain.RemoteCmd),
			aiItem("general.ai_polish", "AI 润色", "润色", "sparkles", domain.TouchBarAIPolishSelection),
			aiItem("general.ai_translate", "AI 翻译", "翻译", "languages", domain.TouchBarAITranslateSelection),
		},
	},
}

var defaultMypelessCatalog = []domain.TouchBarItem{
	{
		ID:     "mypeless.voice",
		Label:  "语音听写",
		Short:  "语音",
		Icon:   "mic",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionVoice,
		Accent: true,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "mypeless.polish",
		Label:  "AI 润色选中",
		Short:  "润色",
		Icon:   "sparkles",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAIPolishSelection,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "mypeless.translate",
		Label:  "AI 翻译选中",
		Short:  "翻译",
		Icon:   "languages",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAITranslateSelection,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "mypeless.clipboard",
		Label:  "剪贴板同步",
		Short:  "剪贴板",
		Icon:   "clipboard",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionClipboardSync,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "mypeless.screen",
		Label:  "远程看屏",
		Short:  "看屏",
		Icon:   "monitor",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionScreen,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "mypeless.file_drop",
		Label:  "传图/文件",
		Short:  "传文件",
		Icon:   "upload",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionFileDrop,
		Group:  domain.TouchBarGroupMypeless,
	},
}

func cloneItem(item domain.TouchBarItem) domain.TouchBarItem {
	cp := item
	if len(item.Modifiers) > 0 {
		cp.Modifiers = slices.Clone(item.Modifiers)
	} else {
		cp.Modifiers = nil
	}
	return cp
}

func cloneItems(items []domain.TouchBarItem) []domain.TouchBarItem {
	out := make([]domain.TouchBarItem, len(items))
	for i, item := range items {
		out[i] = cloneItem(item)
	}
	return out
}

func cloneProfile(p domain.TouchBarProfile) domain.TouchBarProfile {
	return domain.TouchBarProfile{
		ID:        p.ID,
		Name:      p.Name,
		MatchApps: slices.Clone(p.MatchApps),
		Items:     cloneItems(p.Items),
	}
}

// BuiltinProfiles returns a defensive copy of the 7 built-in scene profiles.
func BuiltinProfiles() []domain.TouchBarProfile {
	out := make([]domain.TouchBarProfile, len(builtinCatalog))
	for i, p := range builtinCatalog {
		out[i] = cloneProfile(p)
	}
	return out
}

// IDEVariantItems returns defensive copies of specialized IDE shortcut sets
// (Xcode and JetBrains) that refine the default VS Code-oriented IDE scene.
func IDEVariantItems() map[string][]domain.TouchBarItem {
	return map[string][]domain.TouchBarItem{
		"xcode":     cloneItems(xcodeIDEItems),
		"jetbrains": cloneItems(jetbrainsIDEItems),
	}
}

func specializedIDEProfile(base domain.TouchBarProfile, normBundle, normApp string) domain.TouchBarProfile {
	if matchesAnyApp(xcodeMatchApps, normBundle, normApp) {
		out := cloneProfile(base)
		out.Name = "Xcode"
		out.Items = cloneItems(xcodeIDEItems)
		return out
	}
	if matchesAnyApp(jetbrainsMatchApps, normBundle, normApp) {
		out := cloneProfile(base)
		out.Name = "JetBrains"
		out.Items = cloneItems(jetbrainsIDEItems)
		return out
	}
	return base
}

// DefaultMypelessItems returns a defensive copy of the Mypeless AI/remote capability row.
func DefaultMypelessItems() []domain.TouchBarItem {
	return cloneItems(defaultMypelessCatalog)
}
