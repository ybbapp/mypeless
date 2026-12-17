package domain

import (
	"context"
	"time"
)

const SetupVersion = 1

type SetupSession struct {
	SessionID string    `json:"sessionID"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type SetupTests struct {
	STT string `json:"stt"`
	LLM string `json:"llm"`
}

type SetupState struct {
	SessionID  string     `json:"sessionID"`
	Seq        uint64     `json:"seq"`
	Phase      string     `json:"phase"`
	PlanID     string     `json:"planId"`
	Tests      SetupTests `json:"tests"`
	ReasonKey  string     `json:"reasonKey"`
	NextAction string     `json:"nextAction"`
}

type SetupChange struct {
	Key      string `json:"key"`
	Before   any    `json:"before"`
	After    any    `json:"after"`
	Implicit bool   `json:"implicit"`
}

type SetupPlan struct {
	PlanID       string        `json:"planId"`
	BaseRevision uint64        `json:"baseRevision"`
	Changes      []SetupChange `json:"changes"`
	Dependencies []string      `json:"dependencies"`
	Risks        []string      `json:"risks"`
	Tests        SetupTests    `json:"tests"`
}

// SetupValues is native-only. It excludes unrelated settings and never carries
// secret values. A changed destination has an empty credential reference.
type SetupValues struct {
	STT            STTConfig `json:"-"`
	LLM            LLMConfig `json:"-"`
	AutoPolish     bool
	PolishMinChars int
	DefaultSceneID string
}

// SetupSnapshot is an in-memory, consistent view. Revision must cover settings
// and any resources used for the proposal, including scenes and model changes.
type SetupSnapshot struct {
	Revision          uint64
	Settings          Settings `json:"-"`
	SceneIDs          []string
	ModelCapabilities map[string]string
}

type SetupRollback string

const (
	SetupKeep       SetupRollback = "keep"
	SetupRestoreAll SetupRollback = "restore_all"
	SetupRestoreLLM SetupRollback = "restore_llm_and_polish"
)

// SetupExecutor is available exclusively to the native confirmation path.
// Apply must CAS the revision, verify exact endpoint bindings and credentials,
// and persist a recovery record atomically. Test checks the committed revision
// and target before each request. Finish conditionally restores matching values,
// approvals and staged keys and closes the record. ErrBusy means a conflict.
type SetupExecutor interface {
	Apply(ctx context.Context, plan SetupPlan, values SetupValues) (revision uint64, err error)
	Test(ctx context.Context, planID string, revision uint64, service string) error
	Finish(ctx context.Context, planID string, revision uint64, rollback SetupRollback) error
}

type SetupController interface {
	StartSession() (SetupSession, error)
	SubscribeSetup(context.Context) <-chan SetupState
	ReviewStep(sessionID, planID, phase string) bool
	Pending(sessionID, planID string) (SetupPlan, SetupValues, bool)
	Confirm(context.Context, string, string, SetupExecutor) SetupState
	Cancel(sessionID string)
}
