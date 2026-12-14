package domain

import (
	"context"
	"time"
)

type SyncSettings struct {
	Enabled bool `json:"enabled"`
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
