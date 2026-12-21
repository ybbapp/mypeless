package pipeline

import (
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

func TestProviderProfileLifecycle(t *testing.T) {
	ctx := t.Context()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := &fakeSTTEngine{id: domain.STTOpenAI}
	ctrl := NewController(Deps{Store: store, STT: &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{engine.ID(): engine}}})
	defer ctrl.Stop(ctx)
	p := domain.ProviderProfile{ID: "relay", Name: "Relay", Protocol: domain.ProtocolOpenAICompatible, Capabilities: []string{"stt"}, BaseURL: "https://example.org/v1", Enabled: true, CustomHeaders: map[string]string{"X-Team": "original"}}
	if err := ctrl.UpsertProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.TestProvider(ctx, p.ID, "stt"); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.TestProvider(ctx, p.ID, "llm"); err == nil {
		t.Fatal("accepted wrong capability")
	}
	s := ctrl.Snapshot().Settings
	s.STT = domain.STTConfig{ProviderID: p.ID}
	if err := ctrl.UpdateSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.DeleteProvider(ctx, p.ID); err == nil {
		t.Fatal("removed active provider")
	}
	p.Name = "New"
	p.CustomHeaders["X-Team"] = "new"
	if err := ctrl.UpsertProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	ctrl.ListProviders()[0].CustomHeaders["X-Team"] = "corrupt"
	got := ctrl.Snapshot().Settings
	if got.STT.Provider != engine.ID() || got.STT.CustomHeaders["X-Team"] != "new" || got.Providers[0].CustomHeaders["X-Team"] != "new" {
		t.Fatal(got)
	}
	got.STT = domain.DesktopSTT()
	if err := ctrl.UpdateSettings(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if len(ctrl.ListProviders()) != 0 {
		t.Fatal("deletion failed")
	}
}
