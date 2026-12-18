package domain

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrTrialBudget = errors.New("trial cloud budget reached")

const MaxTrialDuration = 15 * time.Second

type TrialOptions struct {
	Config            STTConfig
	DeviceID          string
	PhoneControllerID string
	MaxDuration       time.Duration
	ConfirmedTarget   string
}

// TrialTarget binds a user's confirmation to the exact non-Apple draft.
func TrialTarget(config STTConfig) string {
	data, _ := json.Marshal(config)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type TrialPhase string

const (
	TrialIdle         TrialPhase = ""
	TrialStarting     TrialPhase = "starting"
	TrialListening    TrialPhase = "listening"
	TrialTranscribing TrialPhase = "transcribing"
	TrialResult       TrialPhase = "result"
	TrialError        TrialPhase = "error"
)

type TrialState struct {
	ID     uint64
	Phase  TrialPhase
	Levels []float32
	Text   string
	Err    error
}

// StartTrial's context follows the page lifetime. StopTrial requests batch
// recognition. CancelTrial waits for release and discards any retained result.
type TrialController interface {
	StartTrial(context.Context, TrialOptions) (uint64, error)
	StopTrial(context.Context, uint64) error
	CancelTrial(context.Context, uint64) error
	TrialState(uint64) TrialState
	SubscribeTrial(context.Context, uint64) <-chan TrialState
}
