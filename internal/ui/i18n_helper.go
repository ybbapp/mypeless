package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// t translates key using Translator, falling back cleanly if tr is nil.
func t(tr *i18n.Translator, lang domain.Language, key string, args ...any) string {
	if tr == nil {
		var zero i18n.Translator
		return zero.T(lang, key, args...)
	}
	return tr.T(lang, key, args...)
}

// trBi returns the localized string when a key is not in the catalog,
// picking English or Simplified Chinese based on lang.
func trBi(lang domain.Language, en, zh string) string {
	if strings.HasPrefix(strings.ToLower(string(lang)), "zh") {
		return zh
	}
	return en
}

func formatMessage(tr *i18n.Translator, lang domain.Language, msg domain.Message) string {
	if msg.Key == "" {
		return ""
	}
	return t(tr, lang, msg.Key, msg.Args...)
}

func capsulePhaseLabel(tr *i18n.Translator, lang domain.Language, cs domain.CapsuleState) string {
	if cs.Phase == domain.CapsulePolishing && cs.Mode == domain.HotkeyTranslate &&
		(cs.Message.Key == "" || cs.Message.Key == "capsule.polishing") {
		return t(tr, lang, "capsule.translating")
	}
	if cs.Message.Key != "" {
		return formatMessage(tr, lang, cs.Message)
	}
	if cs.NeedsManualCopy && strings.TrimSpace(cs.ResultText) != "" {
		if cs.CopiedToClipboard {
			return t(tr, lang, "capsule.recoveryCopied")
		}
		return t(tr, lang, "capsule.recoveryPending")
	}
	switch cs.Phase {
	case domain.CapsuleListening:
		return t(tr, lang, "capsule.listening")
	case domain.CapsuleTranscribing:
		return t(tr, lang, "capsule.transcribing")
	case domain.CapsulePolishing:
		return t(tr, lang, "capsule.polishing")
	case domain.CapsuleInjecting:
		return t(tr, lang, "capsule.injecting")
	case domain.CapsuleSuccess:
		return t(tr, lang, "capsule.success")
	case domain.CapsuleError:
		return t(tr, lang, "capsule.error")
	case domain.CapsuleCancelled:
		return t(tr, lang, "capsule.cancelled")
	default:
		return t(tr, lang, "capsule.idle")
	}
}

func capsulePhaseTone(phase domain.CapsulePhase) badgeTone {
	switch phase {
	case domain.CapsuleListening:
		return toneDanger
	case domain.CapsuleTranscribing, domain.CapsulePolishing, domain.CapsuleInjecting:
		return toneInfo
	case domain.CapsuleSuccess:
		return toneSuccess
	case domain.CapsuleError:
		return toneDanger
	case domain.CapsuleCancelled:
		return toneWarning
	default:
		return toneNeutral
	}
}

func sttProviderName(tr *i18n.Translator, lang domain.Language, p domain.STTProvider) string {
	switch p {
	case domain.STTAppleSpeech:
		return t(tr, lang, "providers.stt.apple_speech")
	case domain.STTSGLangOmni:
		return t(tr, lang, "providers.stt.sglang_omni")
	case domain.STTOMLX:
		return t(tr, lang, "providers.stt.omlx")
	case domain.STTOpenAI:
		return t(tr, lang, "providers.stt.openai")
	case domain.STTDeepgram:
		return t(tr, lang, "providers.stt.deepgram")
	case domain.STTAssemblyAI:
		return t(tr, lang, "providers.stt.assemblyai")
	case domain.STTAliyun:
		return t(tr, lang, "providers.stt.aliyun")
	case domain.STTVolcengine:
		return t(tr, lang, "providers.stt.volcengine")
	default:
		if p == "" {
			return t(tr, lang, "providers.stt.apple_speech")
		}
		return string(p)
	}
}

func sttProviderShortName(tr *i18n.Translator, lang domain.Language, p domain.STTProvider) string {
	switch p {
	case domain.STTSGLangOmni:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.sglang_omni"))
	case domain.STTOMLX:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.omlx"))
	case domain.STTAppleSpeech:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.apple_speech"))
	case domain.STTOpenAI:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.openai"))
	case domain.STTDeepgram:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.deepgram"))
	case domain.STTAssemblyAI:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.assemblyai"))
	case domain.STTAliyun:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.aliyun"))
	case domain.STTVolcengine:
		return strings.TrimSpace(t(tr, lang, "providers.sttShort.volcengine"))
	default:
		return strings.TrimSpace(string(p))
	}
}

func outputMethodLabel(tr *i18n.Translator, lang domain.Language, m domain.OutputMethod) string {
	switch m {
	case domain.OutputKeyboard:
		return t(tr, lang, "settings.keyboardSimulation")
	case domain.OutputClipboardPaste:
		return t(tr, lang, "settings.clipboardPaste")
	case domain.OutputClipboardOnly:
		return t(tr, lang, "settings.clipboardOnly")
	default:
		return t(tr, lang, "settings.insertionStrategyAuto")
	}
}

func outputStatusLabel(tr *i18n.Translator, lang domain.Language, s domain.OutputStatus) (string, badgeTone) {
	switch s {
	case domain.OutputInserted:
		return t(tr, lang, "history.outputStatus.inserted"), toneSuccess
	case domain.OutputCopied:
		return t(tr, lang, "history.outputStatus.copied"), toneInfo
	case domain.OutputPartial:
		return t(tr, lang, "history.outputStatus.partial"), toneWarning
	case domain.OutputFailed:
		return t(tr, lang, "history.outputStatus.failed"), toneDanger
	default:
		return t(tr, lang, "history.outputStatus.skipped"), toneNeutral
	}
}

func permissionTitle(tr *i18n.Translator, lang domain.Language, p domain.Permission) string {
	switch p {
	case domain.PermissionMicrophone:
		return t(tr, lang, "permissions.microphone")
	case domain.PermissionAccessibility:
		return t(tr, lang, "permissions.accessibility")
	case domain.PermissionInputMonitoring:
		return t(tr, lang, "permissions.input_monitoring")
	case domain.PermissionSpeechRecognition:
		return t(tr, lang, "permissions.speech_recognition")
	case domain.PermissionScreenRecording:
		return t(tr, lang, "permissions.screenRecording")
	default:
		return string(p)
	}
}

func permissionDesc(tr *i18n.Translator, lang domain.Language, p domain.Permission) string {
	switch p {
	case domain.PermissionMicrophone:
		return t(tr, lang, "permissions.microphone.description")
	case domain.PermissionAccessibility:
		return t(tr, lang, "permissions.accessibility.description")
	case domain.PermissionInputMonitoring:
		return t(tr, lang, "permissions.input_monitoring.description")
	case domain.PermissionSpeechRecognition:
		return t(tr, lang, "permissions.speech_recognition.description")
	case domain.PermissionScreenRecording:
		return t(tr, lang, "permissions.screenRecording.description")
	default:
		return ""
	}
}

func permissionStateLabel(tr *i18n.Translator, lang domain.Language, st domain.PermissionState) (string, badgeTone) {
	switch st {
	case domain.PermissionGranted:
		return t(tr, lang, "permissions.status.granted"), toneSuccess
	case domain.PermissionDenied:
		return t(tr, lang, "permissions.status.denied"), toneDanger
	case domain.PermissionRestricted:
		return t(tr, lang, "permissions.status.restricted"), toneWarning
	case domain.PermissionUnavailable:
		return t(tr, lang, "permissions.status.unavailable"), toneNeutral
	case domain.PermissionNotDetermined:
		return t(tr, lang, "permissions.status.not_determined"), toneWarning
	default:
		return t(tr, lang, "permissions.status.unknown"), toneNeutral
	}
}

func sceneDisplayName(tr *i18n.Translator, lang domain.Language, sc domain.Scene) string {
	if sc.Builtin {
		switch sc.Kind {
		case domain.ScenePolish:
			return t(tr, lang, "scenes.builtin.polish")
		case domain.SceneEmail:
			return t(tr, lang, "scenes.builtin.email")
		case domain.SceneCodeComment:
			return t(tr, lang, "scenes.builtin.code_comment")
		case domain.SceneTranslation:
			return t(tr, lang, "scenes.builtin.translation")
		case domain.SceneMeetingNotes:
			return t(tr, lang, "scenes.builtin.meeting_notes")
		case domain.SceneSocialReply:
			return t(tr, lang, "scenes.builtin.social_reply")
		}
	}
	if sc.Name != "" {
		return sc.Name
	}
	return sc.ID
}

func sceneDisplayDesc(tr *i18n.Translator, lang domain.Language, sc domain.Scene) string {
	if sc.Builtin {
		switch sc.Kind {
		case domain.ScenePolish:
			return t(tr, lang, "scenes.builtin.polish.description")
		case domain.SceneEmail:
			return t(tr, lang, "scenes.builtin.email.description")
		case domain.SceneCodeComment:
			return t(tr, lang, "scenes.builtin.code_comment.description")
		case domain.SceneTranslation:
			return t(tr, lang, "scenes.builtin.translation.description")
		case domain.SceneMeetingNotes:
			return t(tr, lang, "scenes.builtin.meeting_notes.description")
		case domain.SceneSocialReply:
			return t(tr, lang, "scenes.builtin.social_reply.description")
		}
	}
	return sc.Description
}

func formatDurationShort(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	secs := int(d.Round(time.Second).Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	if mins < 60 {
		if rem == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, rem)
	}
	hrs := mins / 60
	remMins := mins % 60
	return fmt.Sprintf("%dh %dm", hrs, remMins)
}

func formatTimestamp(tr *i18n.Translator, lang domain.Language, at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	localAt := at.In(loc)
	localNow := now.In(loc)

	y1, m1, d1 := localAt.Date()
	y2, m2, d2 := localNow.Date()
	hm := localAt.Format("15:04")
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return fmt.Sprintf("%s %s", t(tr, lang, "history.today"), hm)
	}
	yesterday := localNow.AddDate(0, 0, -1)
	yy, ym, yd := yesterday.Date()
	if y1 == yy && m1 == ym && d1 == yd {
		return fmt.Sprintf("%s %s", t(tr, lang, "history.yesterday"), hm)
	}
	isZH := strings.HasPrefix(strings.ToLower(string(lang)), "zh")
	if y1 == y2 {
		if isZH {
			return t(tr, lang, "history.dateMonthDay", int(m1), d1, hm)
		}
		return t(tr, lang, "history.dateMonthDay", localAt.Format("Jan"), d1, hm)
	}
	if isZH {
		return t(tr, lang, "history.dateFull", y1, int(m1), d1, hm)
	}
	return t(tr, lang, "history.dateFull", y1, localAt.Format("Jan"), d1, hm)
}

func formatIntWithCommas(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func formatHotkeyKeyOnly(b domain.HotkeyBinding) string {
	if b.Key == "" && len(b.Modifiers) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(b.Modifiers)+1)
	for _, m := range b.Modifiers {
		switch m {
		case domain.ModifierFn:
			parts = append(parts, "Fn")
		case domain.ModifierCommand:
			parts = append(parts, "⌘")
		case domain.ModifierControl:
			parts = append(parts, "⌃")
		case domain.ModifierOption:
			parts = append(parts, "⌥")
		case domain.ModifierShift:
			parts = append(parts, "⇧")
		default:
			parts = append(parts, string(m))
		}
	}
	if b.Key != "" {
		switch b.Key {
		case "AltLeft":
			parts = append(parts, "Left ⌥")
		case "AltRight":
			parts = append(parts, "Right ⌥")
		case "MetaLeft":
			parts = append(parts, "Left ⌘")
		case "MetaRight":
			parts = append(parts, "Right ⌘")
		case "ControlLeft":
			parts = append(parts, "Left ⌃")
		case "ControlRight":
			parts = append(parts, "Right ⌃")
		case "ShiftLeft":
			parts = append(parts, "Left ⇧")
		case "ShiftRight":
			parts = append(parts, "Right ⇧")
		default:
			k := strings.TrimPrefix(b.Key, "Key")
			k = strings.TrimPrefix(k, "Digit")
			parts = append(parts, k)
		}
	}
	return strings.Join(parts, " + ")
}

func formatHotkeyBinding(b domain.HotkeyBinding) string {
	key := formatHotkeyKeyOnly(b)
	if key == "—" {
		return key
	}
	if b.DoubleTap {
		return "2× " + key
	}
	return key
}

func findHotkeyBinding(cfg domain.HotkeyConfig, mode domain.HotkeyMode) (domain.HotkeyBinding, bool) {
	for _, b := range cfg.Bindings {
		if b.Mode == mode {
			return b, true
		}
	}
	return domain.HotkeyBinding{Mode: mode}, false
}

func upsertHotkeyBinding(cfg domain.HotkeyConfig, binding domain.HotkeyBinding) domain.HotkeyConfig {
	out := make([]domain.HotkeyBinding, 0, len(cfg.Bindings)+1)
	replaced := false
	for _, b := range cfg.Bindings {
		if b.Mode == binding.Mode {
			if binding.Key != "" || len(binding.Modifiers) > 0 {
				out = append(out, binding)
			}
			replaced = true
		} else {
			out = append(out, b)
		}
	}
	if !replaced && (binding.Key != "" || len(binding.Modifiers) > 0) {
		out = append(out, binding)
	}
	cfg.Bindings = out
	return cfg
}
