package stt

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	errSpeechFrameworkUnavailable = errors.New("Apple Speech framework is unavailable")
	errSpeechLocaleUnavailable    = fmt.Errorf("%w: Apple Speech recognizer is unavailable for this language", domain.ErrInvalidConfig)
	errSpeechServiceUnavailable   = errors.New("Apple Speech recognizer is currently unavailable")

	// ErrOnDeviceUnavailable means the selected Apple Speech locale cannot
	// satisfy the on-device requirement.
	ErrOnDeviceUnavailable = fmt.Errorf("%w: Apple Speech on-device recognition is unavailable for this language", domain.ErrInvalidConfig)
)

// AppleSpeech uses the system speech recognizer on macOS.
type AppleSpeech struct {
	daemon *speechDaemonClient
}

var _ domain.StreamingSTTEngine = (*AppleSpeech)(nil)

// NewAppleSpeech creates an Apple Speech engine without asking for permission.
func NewAppleSpeech() *AppleSpeech {
	return &AppleSpeech{daemon: newSpeechDaemonClient(defaultSpeechHelperPath)}
}

// Warm silently pre-warms the persistent SpeechAnalyzer helper when available.
// It never prompts for permission or returns an error.
func (e *AppleSpeech) Warm(ctx context.Context) {
	if e == nil || e.daemon == nil || !e.daemon.available() {
		return
	}
	_, _ = e.daemon.Warm(ctx, "")
}

// Close shuts down the persistent SpeechAnalyzer helper process if running.
func (e *AppleSpeech) Close() error {
	if e == nil || e.daemon == nil {
		return nil
	}
	return e.daemon.Close()
}

func (*AppleSpeech) ID() domain.STTProvider       { return domain.STTAppleSpeech }
func (*AppleSpeech) Name() string                 { return "Apple Speech" }
func (*AppleSpeech) RequiresAPIKey() bool         { return false }
func (*AppleSpeech) SupportedLanguages() []string { return nil }

func checkSpeechConfiguration(requireOnDevice, supportsOnDevice, available bool) error {
	if requireOnDevice && !supportsOnDevice {
		return ErrOnDeviceUnavailable
	}
	if !available {
		return errSpeechServiceUnavailable
	}
	return nil
}

// Apple expects a recognition locale even when the caller specifies only a language.
var appleDefaultLocales = map[string]string{
	"ar": "ar-SA", "ca": "ca-ES", "cs": "cs-CZ", "da": "da-DK", "de": "de-DE", "el": "el-GR",
	"en": "en-US", "es": "es-ES", "fi": "fi-FI", "fr": "fr-FR", "he": "he-IL", "hi": "hi-IN",
	"hr": "hr-HR", "hu": "hu-HU", "id": "id-ID", "it": "it-IT", "ja": "ja-JP", "ko": "ko-KR",
	"ms": "ms-MY", "nb": "nb-NO", "nl": "nl-NL", "pl": "pl-PL", "pt": "pt-BR", "ro": "ro-RO",
	"ru": "ru-RU", "sk": "sk-SK", "sv": "sv-SE", "th": "th-TH", "tr": "tr-TR", "uk": "uk-UA",
	"vi": "vi-VN", "wuu": "wuu-CN", "yue": "yue-CN", "zh": "zh-CN",
	"zh-hans": "zh-CN", "zh-hant": "zh-TW", "zh-hans-cn": "zh-CN", "zh-hant-tw": "zh-TW", "zh-hant-hk": "zh-HK",
}

func appleLocale(language string) string {
	language = strings.TrimSpace(language)
	return configValue(appleDefaultLocales[strings.ToLower(language)], language)
}

// SFSpeechRecognizer's macOS 27 SDK headers document one locale per recognizer.
// contextualStrings biases vocabulary, not languages. SpeechAnalyzer is a Swift
// actor, not an Objective-C extension to SFSpeechRecognitionRequest.
func appleRecognitionLocale(config domain.STTConfig) string {
	language := config.Language
	if automaticLanguage(language) && len(config.Languages) > 0 {
		language = config.Languages[0]
	}
	if automaticLanguage(language) {
		return ""
	}
	return appleLocale(language)
}
