package mobiledeploy

import "time"

type Channel string

const (
	Release  Channel = "release"
	Dev      Channel = "dev"
	IOS              = "ios"
	Android          = "android"
	official         = "com.ybbapp.mypeless.remote"
)

func (c Channel) packageID() string {
	if c == Dev {
		return official + ".beta"
	}
	return official
}

type ScheduleConfig struct {
	Enabled        bool   `json:"enabled"`
	Start          string `json:"start"`
	End            string `json:"end"`
	Zone           string `json:"zone"`
	SkipSGHolidays bool   `json:"skipSGHolidays"`
	SkipWeekends   bool   `json:"skipWeekends"`
}

type IOSBinding struct {
	TeamID       string `json:"team"`
	CertSHA1     string `json:"certSHA1"`
	Prefix       string `json:"prefix"`
	BaseBundleID string `json:"baseBundleID"`
	Storage      string `json:"storage"`
}

type Receipt struct {
	Storage         string               `json:"storage"`
	Version         string               `json:"version"`
	AppID           string               `json:"appID"`
	SHA256          string               `json:"sha256"`
	Build           int                  `json:"build"`
	VerifiedAt      time.Time            `json:"verifiedAt"`
	ProfileExpiry   time.Time            `json:"profileExpiry"`
	EffectiveExpiry time.Time            `json:"effectiveExpiry"`
	ProfileUUIDs    map[string]string    `json:"profileUUIDs,omitempty"`
	Components      map[string]time.Time `json:"components"`
}

type Device struct {
	Platform      string      `json:"platform"`
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Transport     string      `json:"transport"`
	OSVersion     string      `json:"osVersion"`
	Role          string      `json:"role"`
	PairedPhoneID string      `json:"pairedPhoneID"`
	Online        bool        `json:"online"`
	Managed       bool        `json:"managed"`
	Binding       *IOSBinding `json:"binding"`
	Candidates    []Candidate `json:"candidates"`
	Installed     Receipt     `json:"installed"`
	Status        string      `json:"status"`
	ErrorKey      string      `json:"errorKey"`
}

type Snapshot struct {
	History  map[string]Receipt   `json:"history,omitempty"`
	Schema   int                  `json:"schema"`
	Revision uint64               `json:"revision"`
	Channel  Channel              `json:"channel"`
	Schedule ScheduleConfig       `json:"schedule"`
	Devices  []Device             `json:"devices"`
	Attempts map[string]time.Time `json:"attempts"`
	Busy     bool                 `json:"busy"`
	ErrorKey string               `json:"errorKey"`
}

func (d Device) key() string { return d.Platform + ":" + d.ID }
