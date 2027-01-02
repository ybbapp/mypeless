package mobiledeploy

import (
	"context"
	"time"

	appdomain "github.com/ybbapp/mypeless/internal/domain"
)

type Service interface {
	Start(context.Context)
	Close()
	Snapshot() Snapshot
	Watch(context.Context) <-chan struct{}
	Discover(context.Context) error
	SetManaged(platform, id string, managed bool) error
	SetSchedule(ScheduleConfig) error
	SetChannel(Channel) error
	BindIdentity(platform, id string, binding *IOSBinding) error
	RunNow(context.Context, []string) error
	EnsureHelper(context.Context) error
	StartHeadlessLogin(context.Context, HeadlessLoginRequest) error
	SubmitHeadless2FA(context.Context, TwoFactorSubmission) error
	CancelHeadlessLogin() error
	LogoutHeadless(context.Context) error
	SetAnisetteURL(string) error
	SetSaveHeadlessCredentials(context.Context, bool, string) error
}

type HeadlessLoginRequest struct {
	Email, Password, AnisetteURL           string
	SaveCredentials, AcknowledgedAltIDRisk bool
}

type TwoFactorSubmission struct {
	Action   string `json:"action"`
	Code     string `json:"code,omitempty"`
	NumberID uint32 `json:"numberId,omitempty"`
}

type Options struct {
	Path         string
	Now          func() time.Time
	SessionState func() (bool, bool)
	Backend      Backend
	Source       Source
	Secrets      appdomain.SecretStore
	HelperSource HelperSource
	USBMuxProbe  func(context.Context) USBMuxStatus
}

type Backend interface {
	Discover(context.Context, Channel) ([]Device, error)
	Deploy(context.Context, Job) (Receipt, error)
}

type Job struct {
	Device       Device
	Companion    *Device
	Schedule     ScheduleConfig
	Channel      Channel
	Manual       bool
	Authorize    func(bool) error
	Reserve      func(string) error
	Now          func() time.Time
	Source       Source
	SessionState func() (bool, bool)
}

type Source interface {
	Fetch(context.Context, string, Channel, Receipt) (Artifact, error)
}

type Artifact struct {
	Path, Version, SHA256 string
	Build                 int
	Components            []Component
}
