package domain

import (
	"context"
	"errors"
)

var ErrRemoteDisabled = errors.New("remote control is disabled")

// SharedStream pins the recognizer and replay options for one keyboard capture.
type SharedStream struct {
	Engine  STTEngine
	Options TranscribeOptions
	Preview func() (text string, active bool)
	Finish  func(context.Context, AudioBuffer) (result Transcription, streamed, incremental bool)
	Cancel  func()
}

type ComputeTelemetry struct {
	STTProvider          STTProvider `json:"sttProvider,omitempty"`
	STTModel             string      `json:"sttModel,omitempty"`
	STTLabel             string      `json:"sttLabel,omitempty"`
	AIEnabled            bool        `json:"aiEnabled"`
	AIConfigured         bool        `json:"aiConfigured"`
	AIProvider           string      `json:"aiProvider,omitempty"`
	AIModel              string      `json:"aiModel,omitempty"`
	AIModelFull          string      `json:"aiModelFull,omitempty"`
	AISessionTurns       int         `json:"aiSessionTurns,omitempty"`
	AISessionInputTokens int         `json:"aiSessionInputTokens,omitempty"`
	AISessionCachePct    int         `json:"aiSessionCachePct"` // -1 = unknown, 0..100 = known pct
	CapsulePhase         string      `json:"capsulePhase,omitempty"`
	CapsuleStage         string      `json:"capsuleStage,omitempty"`
	CapsuleStageDetail   string      `json:"capsuleStageDetail,omitempty"`
}

type ComputeRequest struct {
	SharedStream   *SharedStream        `json:"-"`
	OnTranscribed  func(rawText string) `json:"-"`
	OnPolishing    func(aiModel string) `json:"-"`
	OnDelta        func(string)         `json:"-"`
	ExplicitPolish bool                 `json:"-"`
	SessionID      string               `json:"-"`
	Text           string               `json:"text"`
	Scene          string               `json:"scene"`
	AppName        string               `json:"appName"`
	DeviceName     string               `json:"deviceName"`
	SkipPolish     bool                 `json:"skipPolish"`
	Audio          *AudioBuffer         `json:"-"`
}

type ComputeResult struct {
	Polished     bool   `json:"polished"`
	RawText      string `json:"rawText"`
	PolishedText string `json:"polishedText"`
	FinalText    string `json:"finalText"`
	Scene        string `json:"scene"`
	STTModel     string `json:"sttModel,omitempty"`
	AIModel      string `json:"aiModel"`
}

type RemoteInjectOutcome struct {
	Injected bool
	Copied   bool
	Err      error
}
