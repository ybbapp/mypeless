package domain

import "time"

type PeerSource string

const (
	PeerICloud PeerSource = "icloud"
	PeerLAN    PeerSource = "lan"
)

// PeerConfigSummary is public discovery metadata. Never embed Settings here.
type PeerConfigSummary struct {
	DeviceID, DeviceName, OS, Arch               string
	UpdatedAt                                    time.Time
	Transport                                    PeerSource
	STTProvider, STTModel, LLMProvider, LLMModel string
	FallbackCount                                int
	ProviderNames                                []string
	SceneCount, VocabCount                       int
	HasEncryptedSecrets                          bool
	Address                                      string
}

type PeerReuseRequest struct {
	Source                                    PeerSource
	PeerDeviceID, PairingCode, SyncPassphrase string
	KeepSynced                                bool
}

// NewPeerReuseRequest supplies the onboarding default. Explicit false copies once.
func NewPeerReuseRequest(peer PeerConfigSummary) PeerReuseRequest {
	return PeerReuseRequest{Source: peer.Transport, PeerDeviceID: peer.DeviceID, KeepSynced: true}
}

type PeerReuseResult struct {
	Snapshot SyncSnapshot
	Settings Settings
	Gaps     []LocalDepGap
}

type LocalEnvProbe interface {
	Platform() (os, arch string)
	MemoryGB() int
	HasOmniRuntime() bool
	HasOmniModel(model string) bool
	CodexReady() bool // installed and authenticated
	HasAPIKey(slot string) bool
}

type LocalDepKind string

const (
	GapOmniPlatform  LocalDepKind = "omni_platform"
	GapOmniRuntime   LocalDepKind = "omni_runtime"
	GapOmniModel     LocalDepKind = "omni_model"
	GapCodexCLI      LocalDepKind = "codex_cli"
	GapMissingAPIKey LocalDepKind = "missing_api_key"
)

type LocalDepGap struct {
	Kind                                            LocalDepKind
	Provider, CredentialKey, SuggestedModel, Action string
}
