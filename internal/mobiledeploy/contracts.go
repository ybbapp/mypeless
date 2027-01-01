package mobiledeploy

import (
	"context"
	"time"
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
}

type Options struct {
	Path         string
	Now          func() time.Time
	SessionState func() (bool, bool)
	Backend      Backend
	Source       Source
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
