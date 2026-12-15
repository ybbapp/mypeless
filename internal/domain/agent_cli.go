package domain

type AgentCLIConfig struct {
	Provider  string `json:"provider,omitempty"`
	Command   string `json:"command,omitempty"`
	ExtraArgs string `json:"extraArgs,omitempty"`
	Terminal  string `json:"terminal,omitempty"`
}
