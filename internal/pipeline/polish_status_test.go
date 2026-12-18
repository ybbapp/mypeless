package pipeline

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

func TestMapPolishErrorKey(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "empty response nil err", err: nil, want: "history.polishReason.empty"},
		{name: "deadline exceeded", err: context.DeadlineExceeded, want: "history.polishReason.timeout"},
		{name: "unauthorized", err: llm.ErrUnauthorized, want: "history.polishReason.unauthorized"},
		{name: "quota exceeded", err: llm.ErrQuotaExceeded, want: "history.polishReason.quota"},
		{name: "no model", err: errNoDictationModel, want: "history.polishReason.noModel"},
		{name: "endpoint unapproved", err: domain.ErrEndpointApprovalRequired, want: "history.polishReason.endpointUnapproved"},
		{name: "conn refused", err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, want: "history.polishReason.connection"},
		{name: "unknown upstream", err: errors.New("HTTP 503 service unavailable"), want: "history.polishReason.unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapPolishErrorKey(tc.err); got != tc.want {
				t.Fatalf("mapPolishErrorKey(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestDictationPersistsPolishStatusAndMessage(t *testing.T) {
	const longRaw = "Please check whether we have a push notification endpoint with parameters and let me know why if not found"

	t.Run("timeout records PolishFailed and timeout message", func(t *testing.T) {
		audio := new(fakeAudio)
		native := &fakeNative{}
		engine := &fakeSTTEngine{id: domain.STTOMLX, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: longRaw}, nil
		}}
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			return "", context.DeadlineExceeded
		}}
		ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native, LLM: client}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.DisablePolishFastPath = true
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-6-luna"}
		})
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("history = %+v, err = %v", page, err)
		}
		got := page.Entries[0]
		if got.PolishStatus != domain.PolishFailed || got.PolishMessage.Key != "history.polishReason.timeout" || len(got.PolishMessage.Args) != 0 {
			t.Fatalf("polish status/msg = %q / %+v", got.PolishStatus, got.PolishMessage)
		}
		if got.ProcessedText != longRaw || got.RawText != longRaw {
			t.Fatalf("expected raw fallback, got processed=%q raw=%q", got.ProcessedText, got.RawText)
		}
	})

	t.Run("pure dictation records PolishNone", func(t *testing.T) {
		audio := new(fakeAudio)
		native := &fakeNative{}
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: longRaw}, nil
		}}
		ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("history = %+v, err = %v", page, err)
		}
		if page.Entries[0].PolishStatus != domain.PolishNone || page.Entries[0].PolishMessage.Key != "" {
			t.Fatalf("got %q / %+v", page.Entries[0].PolishStatus, page.Entries[0].PolishMessage)
		}
	})

	t.Run("fast path records PolishFastPath", func(t *testing.T) {
		audio := new(fakeAudio)
		native := &fakeNative{}
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "好的"}, nil
		}}
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			t.Fatal("fast path should not call LLM")
			return "", nil
		}}
		ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native, LLM: client}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.DisablePolishFastPath = false
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-6-luna"}
		})
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("history = %+v, err = %v", page, err)
		}
		if page.Entries[0].PolishStatus != domain.PolishFastPath {
			t.Fatalf("got %q, want %q", page.Entries[0].PolishStatus, domain.PolishFastPath)
		}
	})

	t.Run("polish success records PolishDone", func(t *testing.T) {
		audio := new(fakeAudio)
		native := &fakeNative{}
		engine := &fakeSTTEngine{id: domain.STTOMLX, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: longRaw}, nil
		}}
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			return "Please check our push notification endpoint and its parameters.", nil
		}}
		ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native, LLM: client}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.DisablePolishFastPath = true
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-6-luna"}
		})
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("history = %+v, err = %v", page, err)
		}
		if page.Entries[0].PolishStatus != domain.PolishDone || page.Entries[0].PolishMessage.Key != "" {
			t.Fatalf("got %q / %+v", page.Entries[0].PolishStatus, page.Entries[0].PolishMessage)
		}
	})
}
