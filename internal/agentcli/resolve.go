package agentcli

import (
	"slices"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ResolveAgent keeps a locally installed choice. A preferred agent that is not
// installed on this Mac falls back to another installed agent without an error.
func ResolveAgent(cfg domain.AgentCLIConfig, syncedPreferred string, installed []string) domain.AgentCLIConfig {
	if cfg.Provider == "custom" || len(installed) == 0 {
		return cfg
	}
	next := cfg
	if next.Provider == "" && slices.Contains(installed, syncedPreferred) {
		next.Provider = syncedPreferred
		return next
	}
	if next.Provider == "" || next.Provider == "auto" || slices.Contains(installed, next.Provider) {
		return next
	}
	if syncedPreferred != "" && syncedPreferred != next.Provider && slices.Contains(installed, syncedPreferred) {
		next.Provider = syncedPreferred
		return next
	}
	next.Provider = installed[0]
	return next
}
