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
