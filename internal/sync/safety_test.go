package sync

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

type httpCounter struct{ calls atomic.Int32 }

func (counter *httpCounter) RoundTrip(*http.Request) (*http.Response, error) {
	counter.calls.Add(1)
	return nil, errors.New("unexpected network")
}

type silentAudio struct{ domain.AudioRecorder }

func (silentAudio) ListDevices(context.Context) ([]domain.AudioDevice, error) { return nil, nil }
func (silentAudio) Samples() <-chan domain.AudioChunk                         { return nil }

func (silentAudio) Start(context.Context, domain.RecordingOptions) error { return nil }
func (silentAudio) LevelsChannel() <-chan float32                        { return nil }
func (silentAudio) Stop(context.Context) (domain.AudioBuffer, error) {
	return domain.AudioBuffer{}, nil
}

func TestRemoteEndpointCannotUseLocalKey(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	transport := &httpCounter{}
	client := &http.Client{Transport: transport}
	ctrl := pipeline.NewController(pipeline.Deps{Store: right.store, Secrets: right.secrets, Audio: silentAudio{}, LLM: llm.NewOpenAIClient(right.secrets, llm.WithHTTPClient(client)), STT: stt.NewRegistry(right.secrets, stt.WithHTTPClient(client))}, pipeline.WithSyncEngine(right))
	for _, slot := range []string{"llm.api_key", "stt.openai"} {
		must(test, right.secrets.Set(ctx, slot, []byte("local-only")))
	}
	settings := config(test, left)
	settings.LLM = domain.LLMConfig{BaseURL: "https://other.example/v1", Provider: "openai", CredentialKey: "llm.api_key"}
	must(test, left.store.SaveSettings(ctx, settings))
	cycle(test, left, right)
	must(test, ctrl.StartRecording(ctx, domain.HotkeyPTT))
	must(test, ctrl.CancelRecording(ctx))
	settings.STT = domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "https://other.example/voice", CredentialKey: "stt." + string(domain.STTOpenAI)}
	must(test, left.store.SaveSettings(ctx, settings))
	cycle(test, left, right)
	got := ctrl.Snapshot()
	if !got.Sync.EndpointPending || got.Settings.STT.BaseURL != settings.STT.BaseURL {
		test.Fatal(got.Sync)
	}
	_, listErr := ctrl.ListLLMModels(ctx, got.Settings.LLM)
	for _, err := range []error{listErr, ctrl.TestLLMConnection(ctx, got.Settings.LLM), ctrl.TestSTTConnection(ctx, got.Settings.STT), ctrl.StartRecording(ctx, domain.HotkeyPTT)} {
		if !errors.Is(err, domain.ErrEndpointApprovalRequired) {
			test.Fatal(err)
		}
	}
	must(test, ctrl.Stop(ctx))
	if transport.calls.Load() != 0 {
		test.Fatal("sent a request to an unapproved endpoint")
	}
	must(test, ctrl.ApproveEndpoints(ctx, got.Settings))
	must(test, right.store.CheckEndpoints(ctx, got.Settings))
	got.Settings.LLM.BaseURL += "/other"
	if !errors.Is(right.store.CheckEndpoints(ctx, got.Settings), domain.ErrEndpointApprovalRequired) {
		test.Fatal("approval escaped its path")
	}
}

func TestFutureHistoryRequiresExplicitClear(test *testing.T) {
	ctx := test.Context()
	left, right := mac(test, test.TempDir()), mac(test, test.TempDir())
	cycle(test, left, right)
	must(test, os.MkdirAll(right.store.AudioDir(), 0700))
	path := filepath.Join(right.store.AudioDir(), "keep.m4a")
	must(test, os.WriteFile(path, []byte("audio"), 0600))
	_, err := right.store.CreateHistory(ctx, domain.HistoryEntry{AudioPath: path, RawText: "old"})
	must(test, err)
	must(test, left.store.ClearHistory(ctx))
	_, barrier, err := left.store.NextEvent(ctx)
	must(test, err)
	_, err = left.store.Receive(ctx, barrier.Device, 1, "clear", barrier, true)
	must(test, err)
	record(test, left, "future")
	_, future, err := left.store.NextEvent(ctx)
	must(test, err)
	_, err = right.store.Receive(ctx, future.Device, 2, "future", future, false)
	must(test, err)
	deletion := future
	deletion.Kind = "history_delete"
	deletion.Key = uuid.NewString()
	deletion.Counter++
	deletion.Data = nil
	_, err = right.store.Receive(ctx, future.Device, 3, "delete", deletion, false)
	must(test, err)
	if rows := history(test, right); len(rows) != 1 || rows[0].RawText != "old" {
		test.Fatal(rows)
	}
	_, err = os.Stat(path)
	must(test, err)
	_, err = right.store.Receive(ctx, barrier.Device, 1, "clear", barrier, false)
	must(test, err)
	if rows := history(test, right); len(rows) != 1 || rows[0].RawText != "future" {
		test.Fatal(rows)
	}
}

type stalledTransport struct {
	Transport
	entered, release chan struct{}
}

func (folder *stalledTransport) List(ctx context.Context) ([]string, error) {
	files, err := folder.Transport.List(ctx)
	close(folder.entered)
	<-folder.release
	return files, err
}

func TestDisableAndBoundedStop(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	record(test, left, "remote")
	cycle(test, left)
	folder := &stalledTransport{right.transport, make(chan struct{}), make(chan struct{})}
	right.transport = folder
	ctrl := pipeline.NewController(pipeline.Deps{Store: right.store}, pipeline.WithSyncEngine(right))
	finished := make(chan error, 1)
	go func() { finished <- ctrl.TriggerSyncNow(ctx) }()
	<-folder.entered
	must(test, ctrl.SetSyncEnabled(ctx, false))
	stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if !errors.Is(ctrl.Stop(stopCtx), context.DeadlineExceeded) {
		test.Fatal("manual job not tracked")
	}
	close(folder.release)
	if !errors.Is(<-finished, context.Canceled) {
		test.Fatal("stale cycle survived")
	}
	if infoOf(test, right).Vault != "" || len(history(test, right)) != 0 || ctrl.Snapshot().Sync.Enabled {
		test.Fatal("disabled sync imported data")
	}
}

type deniedHotkeys struct{ domain.HotkeyManager }

func (deniedHotkeys) Start(context.Context, domain.HotkeyConfig) error { return os.ErrPermission }
func (deniedHotkeys) UpdateConfig(context.Context, domain.HotkeyConfig) error {
	return os.ErrPermission
}

func TestHotkeyDenialDoesNotStopSync(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	record(test, left, "initial")
	cycle(test, left)
	ctrl := pipeline.NewController(pipeline.Deps{Store: right.store, Hotkeys: deniedHotkeys{}}, pipeline.WithSyncEngine(right))
	defer ctrl.Stop(ctx)
	for range 2 {
		if !errors.Is(ctrl.Start(ctx), os.ErrPermission) {
			test.Fatal("permission error missing")
		}
	}
	wait := func(count int) {
		test.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for len(history(test, right)) != count {
			if time.Now().After(deadline) {
				test.Fatal("background worker missing")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait(1)
	record(test, left, "wake")
	cycle(test, left)
	right.Wake()
	wait(2)
	settings := config(test, left)
	settings.Hotkeys.Bindings = []domain.HotkeyBinding{{Key: "KeyA", Mode: domain.HotkeyPTT}}
	must(test, left.store.SaveSettings(ctx, settings))
	cycle(test, left)
	if !errors.Is(ctrl.TriggerSyncNow(ctx), ErrInvalid) || !config(test, right).Hotkeys.Bindings[0].DoubleTap || infoOf(test, right).Pending != 0 {
		test.Fatal("failed hotkey persisted")
	}
	settings.Theme = domain.ThemeDark
	if ctrl.UpdateSettings(ctx, settings) == nil || infoOf(test, right).Pending != 0 {
		test.Fatal("failed settings leaked")
	}
	fresh := mac(test, root)
	cycle(test, fresh)
	binding := config(test, fresh).Hotkeys.Bindings[0]
	if binding.DoubleTap || len(binding.Modifiers) != 0 || binding.Key != "KeyA" {
		test.Fatal(binding)
	}
}

func TestDownloadRootAndCounterBounds(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	device := mac(test, root)
	folder := device.transport.(*FS)
	must(test, os.WriteFile(filepath.Join(root, ".v1.icloud"), nil, 0600))
	folder.download = func(path string) error {
		if path != filepath.Join(root, "v1") {
			test.Fatal(path)
		}
		return io.ErrUnexpectedEOF
	}
	if !errors.Is(device.TriggerSyncNow(ctx), domain.ErrSyncDownloadFailed) || device.Snapshot().LastErrorKey != "sync.downloadFailed" {
		test.Fatal(device.Snapshot())
	}
	if _, _, err := encode(Block{Event: storage.Event{Counter: storage.CounterLimit}}); !errors.Is(err, ErrInvalid) {
		test.Fatal(err)
	}
}

func TestOversizeDoesNotBlockAndRetentionIsLocal(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	cycle(test, left, right)
	record(test, left, strings.Repeat("x", maxBytes))
	must(test, left.store.ClearHistory(ctx))
	record(test, left, "one")
	record(test, left, "two")
	settings := config(test, right)
	settings.History.MaxEntries = 1
	must(test, right.store.SaveSettings(ctx, settings))
	if !errors.Is(left.TriggerSyncNow(ctx), ErrInvalid) || infoOf(test, left).Pending != 0 {
		test.Fatal("oversize blocked queue")
	}
	cycle(test, right)
	if len(history(test, right)) != 1 || infoOf(test, right).Pending != 0 || len(history(test, left)) != 2 {
		test.Fatal("retention propagated")
	}
}
