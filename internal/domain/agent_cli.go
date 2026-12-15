package domain

type AgentCLIConfig struct {
	PricingSourceURL string `json:"pricingSourceUrl,omitempty"`
	LaunchMode       string `json:"launchMode,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Command          string `json:"command,omitempty"`
	ExtraArgs        string `json:"extraArgs,omitempty"`
	Terminal         string `json:"terminal,omitempty"`
}

type ProfileMaintenanceConfig struct {
	Enabled        bool   `json:"enabled,omitempty"`
	Interval       string `json:"interval,omitempty"`
	ScheduleTime   string `json:"scheduleTime,omitempty"`
	Weekday        int    `json:"weekday,omitempty"`
	MinNewEntries  int    `json:"minNewEntries,omitempty"`
	LastRunAt      int64  `json:"lastRunAt,omitempty"`
	LastRunSummary string `json:"lastRunSummary,omitempty"`
}
