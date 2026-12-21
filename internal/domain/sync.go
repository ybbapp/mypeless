package domain

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"time"
)

var (
	ErrEndpointApprovalRequired = errors.New("local endpoint approval required")
	ErrSyncPassphrase           = errors.New("incorrect sync passphrase")
	ErrSyncUnavailable          = errors.New("sync unavailable")
	ErrSyncInvalidData          = errors.New("invalid sync data")
	ErrSyncDownloading          = errors.New("iCloud download pending")
	ErrSyncDownloadFailed       = errors.New("iCloud download failed")
)

func RecoveryCode() string {
	var data [24]byte
	rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

type SyncSettings struct {
	LANPeerID string `json:"lanPeerID,omitempty"`
	Enabled   bool   `json:"enabled"`
}

type SyncState string
type CredentialSyncState string

const (
	SyncDisabled                SyncState           = "disabled"
	SyncIdle                    SyncState           = "idle"
	SyncRunning                 SyncState           = "running"
	SyncUnavailable             SyncState           = "unavailable"
	SyncDownloading             SyncState           = "downloading"
	SyncError                   SyncState           = "error"
	CredentialSyncNotConfigured CredentialSyncState = "not_configured"
	CredentialSyncNeedsUnlock   CredentialSyncState = "needs_unlock"
	CredentialSyncUnlocked      CredentialSyncState = "unlocked"
)

type SyncSnapshot struct {
	Joined                                            bool
	EndpointPending                                   bool
	Enabled                                           bool
	State                                             SyncState
	LastSyncAt                                        time.Time
	PeerDeviceCount, PendingUploads, PendingDownloads int
	CredentialState                                   CredentialSyncState
	LastErrorKey, RootPath                            string
	LastErrorArgs                                     []any
}

type SyncCommands interface {
	SetSyncEnabled(context.Context, bool) error
	TriggerSyncNow(context.Context) error
	SetSyncPassphrase(context.Context, string) error
	UnlockSyncSecrets(context.Context, string) error
	LockSyncSecrets(context.Context) error
}
