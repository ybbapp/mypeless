package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type fakePeerSync struct {
	SyncEngine
	dismissed string
	request   domain.PeerReuseRequest
	stopped   bool
}

func (f *fakePeerSync) DiscoverPeerConfigs(context.Context) ([]domain.PeerConfigSummary, error) {
	return []domain.PeerConfigSummary{{DeviceID: "mac"}}, nil
}
func (f *fakePeerSync) ReusePeerConfig(_ context.Context, req domain.PeerReuseRequest) (domain.PeerReuseResult, error) {
	f.request = req
	var result domain.PeerReuseResult
	result.Settings.Sync.Enabled = req.KeepSynced
	return result, nil
}
func (f *fakePeerSync) DismissPeerPrompt(id string) error { f.dismissed = id; return nil }
func (f *fakePeerSync) StartLANShare(context.Context) (string, time.Time, func(), error) {
	return "123456", time.Unix(123, 0), func() { f.stopped = true }, nil
}
func (f *fakePeerSync) DetectLocalDepGaps(_ context.Context, s domain.Settings) []domain.LocalDepGap {
	if !s.Sync.Enabled {
		return nil
	}
	return []domain.LocalDepGap{{Kind: domain.GapCodexCLI}}
}

func TestPeerSyncCommands(t *testing.T) {
	ctx := t.Context()
	fake := new(fakePeerSync)
	c := &Controller{lifeCtx: ctx, syncEngine: fake}
	peers, err := c.DiscoverPeerConfigs(ctx)
	if err != nil || len(peers) != 1 || peers[0].DeviceID != "mac" {
		t.Fatal(peers, err)
	}
	req := domain.NewPeerReuseRequest(peers[0])
	result, err := c.ReusePeerConfig(ctx, req)
	if err != nil || !result.Settings.Sync.Enabled || fake.request != req {
		t.Fatal(result, err)
	}
	if err := c.DismissPeerPrompt("mac"); err != nil || fake.dismissed != "mac" {
		t.Fatal(fake.dismissed, err)
	}
	code, expires, stop, err := c.StartLANShare(ctx)
	if err != nil || code != "123456" || !expires.Equal(time.Unix(123, 0)) || stop == nil {
		t.Fatal(code, expires, err)
	}
	stop()
	if !fake.stopped {
		t.Fatal("share still active")
	}
	if gaps := c.DetectLocalDepGaps(ctx); len(gaps) != 1 || gaps[0].Kind != domain.GapCodexCLI {
		t.Fatal(gaps)
	}
}

func TestPeerSyncUnavailable(t *testing.T) {
	ctx := t.Context()
	c := new(Controller)
	if _, err := c.DiscoverPeerConfigs(ctx); err != domain.ErrInvalidConfig {
		t.Fatal(err)
	}
	if _, err := c.ReusePeerConfig(ctx, domain.PeerReuseRequest{}); err != domain.ErrInvalidConfig {
		t.Fatal(err)
	}
	if err := c.DismissPeerPrompt("mac"); err != domain.ErrInvalidConfig {
		t.Fatal(err)
	}
	if _, _, stop, err := c.StartLANShare(ctx); err != domain.ErrInvalidConfig || stop != nil {
		t.Fatal(err)
	}
	if gaps := c.DetectLocalDepGaps(ctx); len(gaps) != 0 {
		t.Fatal(gaps)
	}
}
