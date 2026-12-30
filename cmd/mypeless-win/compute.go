package main

import (
	"context"
	"log"
	"path/filepath"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

type computeHost struct {
	ctrl  *pipeline.Controller
	store *storage.SQLiteStore
}

func openCompute(ctx context.Context, dir string, secrets domain.SecretStore, bridge domain.NativeBridge, phone domain.AudioRecorder) (*computeHost, error) {
	store, err := storage.NewSQLiteStore(filepath.Join(dir, "mypeless.db"))
	if err != nil {
		return nil, err
	}
	deps := pipeline.Deps{
		Store: store, Usage: store, Secrets: secrets, Native: bridge,
		Audio: phone, TailDrainDelay: 150 * time.Millisecond,
		STT: stt.NewRegistry(secrets), LLM: llm.NewOpenAIClient(secrets),
	}
	ctrl, err := startCompute(ctx, dir, deps)
	if err != nil {
		store.Close()
		return nil, err
	}
	return &computeHost{ctrl: ctrl, store: store}, nil
}

func startCompute(ctx context.Context, dir string, deps pipeline.Deps) (*pipeline.Controller, error) {
	settings, err := deps.Store.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings.STT.Provider == domain.STTAppleSpeech || settings.STT.Provider == "" {
		settings.STT = domain.STTConfig{Provider: domain.STTOpenAI, Model: domain.DefaultSTTModel(domain.STTOpenAI), BaseURL: openAIBase}
		settings.AudioDeviceID = phonemic.DeviceID
		if err := deps.Store.SaveSettings(ctx, settings); err != nil {
			return nil, err
		}
	}
	words, err := stt.OpenVocabulary(filepath.Join(dir, "vocabulary.json"))
	if err != nil {
		return nil, err
	}
	rules, err := deps.Store.ListAppStyleRules(ctx)
	if err != nil {
		return nil, err
	}
	profiles := profile.NewStore(filepath.Join(dir, "profile"))
	if err := profiles.EnsureInitialized(settings.PolishInstructions, words, rules); err != nil {
		return nil, err
	}
	deps.Profile = profiles
	deps.Vocabulary = words
	if service, ok := deps.Audio.(*phonemic.Service); ok {
		service.EnableIME(dir, words.ExportSnapshot)
	}
	ctrl := pipeline.NewController(deps)
	if err := ctrl.Start(ctx); err != nil {
		return nil, err
	}
	return ctrl, nil
}

func (h *computeHost) close() {
	if err := h.ctrl.Stop(context.Background()); err != nil {
		log.Printf("stop compute: %v", err)
	}
	if err := h.store.Close(); err != nil {
		log.Printf("close compute store: %v", err)
	}
}

func phoneDictation(ctrl domain.Controller) func(context.Context, domain.RemoteDictationAction) error {
	return func(ctx context.Context, action domain.RemoteDictationAction) error {
		switch action {
		case domain.RemoteStart:
			return ctrl.StartRecording(ctx, domain.HotkeyPTT)
		case domain.RemoteStop, domain.RemoteQuickCommit:
			return ctrl.StopRecording(ctx)
		case domain.RemoteCancel:
			return ctrl.CancelRecording(ctx)
		case domain.RemoteSkipPolish:
			return ctrl.SkipPolish(ctx)
		default:
			return domain.ErrInvalidConfig
		}
	}
}

func streamPhoneCaptions(snapshots <-chan domain.AppSnapshot, phoneMic *phonemic.Service) {
	var previous phonemic.CaptionUpdate
	for snapshot := range snapshots {
		state := snapshot.Capsule
		update := phonemic.CaptionUpdate{
			Phase:              string(state.Phase),
			Mode:               string(state.Mode),
			PartialText:        state.PartialText,
			PolishedText:       state.PolishedText,
			AIModel:            state.AIModel,
			AIProvider:         state.AIProvider,
			STTModel:           state.STTModel,
			AutoPolish:         snapshot.Settings.AutoPolish,
			CanSkipPolish:      state.CanSkipPolish,
			PreparedChunks:     state.PreparedChunks,
			PreparedChunkPulse: state.PreparedChunkPulse,
		}
		if update != previous {
			_ = phoneMic.SendCaption(update)
			previous = update
		}
	}
}
