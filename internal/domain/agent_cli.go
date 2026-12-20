package domain

type AgentCLIConfig struct {
	PricingSourceURL string   `json:"pricingSourceUrl,omitempty"`
	LaunchMode       string   `json:"launchMode,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	PriorityOrder    []string `json:"priorityOrder,omitempty"`
	FallbackEnabled  *bool    `json:"fallbackEnabled,omitempty"`
	Command          string   `json:"command,omitempty"`
	ExtraArgs        string   `json:"extraArgs,omitempty"`
	Terminal         string   `json:"terminal,omitempty"`
}

func (config AgentCLIConfig) AutoFallback() bool {
	return config.FallbackEnabled == nil || *config.FallbackEnabled
}

type ProfileMaintenanceConfig struct {
	PopupOnSchedule *bool  `json:"popupOnSchedule,omitempty"`
	Enabled         bool   `json:"enabled,omitempty"`
	Interval        string `json:"interval,omitempty"`
	ScheduleTime    string `json:"scheduleTime,omitempty"`
	Weekday         int    `json:"weekday,omitempty"`
	MinNewEntries   int    `json:"minNewEntries,omitempty"`
	LastRunAt       int64  `json:"lastRunAt,omitempty"`
	LastRunSummary  string `json:"lastRunSummary,omitempty"`
}

func (config ProfileMaintenanceConfig) ShouldPopupOnSchedule() bool {
	return config.PopupOnSchedule == nil || *config.PopupOnSchedule
}
