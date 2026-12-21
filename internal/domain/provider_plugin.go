package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type ProviderProtocol string

const (
	ProtocolOpenAICompatible ProviderProtocol = "openai-compatible"
	ProtocolAnthropic        ProviderProtocol = "anthropic"
	ProtocolDeepgram         ProviderProtocol = "deepgram"
	ProtocolAssemblyAI       ProviderProtocol = "assemblyai"
	ProtocolAliyun           ProviderProtocol = "aliyun"
	ProtocolVolcengine       ProviderProtocol = "volcengine"
)

type ProviderPluginManifest struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Protocol        ProviderProtocol `json:"protocol"`
	BaseURL         string           `json:"baseUrl"`
	Capabilities    []string         `json:"capabilities"`
	RequiresAPIKey  bool             `json:"requiresApiKey"`
	DefaultLLMModel string           `json:"defaultLLMModel,omitempty"`
	DefaultSTTModel string           `json:"defaultSTTModel,omitempty"`
	ModelsEndpoint  string           `json:"modelsEndpoint,omitempty"`
	DocsURL         string           `json:"docsUrl,omitempty"`
	Builtin         bool             `json:"builtin"`
	SourcePath      string           `json:"sourcePath,omitempty"`
}

// Profiles snapshot template defaults so edits on disk never redirect a saved credential.
type ProviderProfile struct {
	ID              string            `json:"id"`
	PluginID        string            `json:"pluginId"`
	Name            string            `json:"name"`
	Protocol        ProviderProtocol  `json:"protocol"`
	BaseURL         string            `json:"baseUrl"`
	CredentialKey   string            `json:"credentialKey,omitempty"`
	Capabilities    []string          `json:"capabilities"`
	Enabled         bool              `json:"enabled"`
	RequiresAPIKey  bool              `json:"requiresApiKey"`
	DefaultLLMModel string            `json:"defaultLLMModel,omitempty"`
	DefaultSTTModel string            `json:"defaultSTTModel,omitempty"`
	ModelsEndpoint  string            `json:"modelsEndpoint,omitempty"`
	CustomHeaders   map[string]string `json:"customHeaders,omitempty"`
}

// ProviderOptions are derived from the bound profile and never serialized twice.
type ProviderOptions struct {
	Protocol       ProviderProtocol
	RequiresAPIKey bool
	ModelsEndpoint string
	CustomHeaders  map[string]string
}

func (m ProviderPluginManifest) Profile(id string) ProviderProfile {
	return ProviderProfile{ID: id, PluginID: m.ID, Name: m.Name, Protocol: m.Protocol, BaseURL: m.BaseURL, Capabilities: slices.Clone(m.Capabilities), Enabled: true, RequiresAPIKey: m.RequiresAPIKey, DefaultLLMModel: m.DefaultLLMModel, DefaultSTTModel: m.DefaultSTTModel, ModelsEndpoint: m.ModelsEndpoint}
}

func BuiltinProviderPlugins() []ProviderPluginManifest {
	var out []ProviderPluginManifest
	add := func(id, name string, protocol ProviderProtocol, base, llm, stt string, key bool, caps ...string) {
		m := ProviderPluginManifest{ID: id, Name: name, Protocol: protocol, BaseURL: base, Capabilities: caps, RequiresAPIKey: key, DefaultLLMModel: llm, DefaultSTTModel: stt, Builtin: true}
		if protocol == ProtocolOpenAICompatible || protocol == ProtocolAnthropic {
			m.ModelsEndpoint = "/models"
		}
		out = append(out, m)
	}
	add("openai", "OpenAI", ProtocolOpenAICompatible, "https://api.openai.com/v1", "gpt-4o-mini", "whisper-1", true, "llm", "stt")
	add("openrouter", "OpenRouter", ProtocolOpenAICompatible, "https://openrouter.ai/api/v1", "openai/gpt-4o-mini", "", true, "llm")
	add("deepseek", "DeepSeek", ProtocolOpenAICompatible, "https://api.deepseek.com/v1", "deepseek-chat", "", true, "llm")
	add("groq", "Groq", ProtocolOpenAICompatible, "https://api.groq.com/openai/v1", "llama-3.3-70b-versatile", "whisper-large-v3-turbo", true, "llm", "stt")
	add("gemini", "Google Gemini", ProtocolOpenAICompatible, "https://generativelanguage.googleapis.com/v1beta/openai", "gemini-2.5-flash", "", true, "llm")
	add("anthropic", "Anthropic", ProtocolAnthropic, "https://api.anthropic.com/v1", "claude-sonnet-4-6", "", true, "llm")
	add("ollama", "Ollama", ProtocolOpenAICompatible, "http://127.0.0.1:11434/v1", "llama3.2", "", false, "llm")
	add("lmstudio", "LM Studio", ProtocolOpenAICompatible, "http://127.0.0.1:1234/v1", "", "", false, "llm")
	add("custom", "Custom OpenAI Compatible", ProtocolOpenAICompatible, "", "", "", false, "llm", "stt")
	add("deepgram", "Deepgram", ProtocolDeepgram, "https://api.deepgram.com", "", "nova-3", true, "stt")
	add("assemblyai", "AssemblyAI", ProtocolAssemblyAI, "https://api.assemblyai.com", "", "universal", true, "stt")
	add("aliyun", "Aliyun", ProtocolAliyun, "https://dashscope.aliyuncs.com", "", "qwen3-asr-flash", true, "stt")
	add("volcengine", "Volcengine", ProtocolVolcengine, "https://openspeech.bytedance.com", "", "", true, "stt")
	return out
}

var providerID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$")
var headerName = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func validProviderURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == ""
}

func (p ProviderProfile) Validate() error {
	if !providerID.MatchString(p.ID) || strings.TrimSpace(p.Name) == "" || !validProviderURL(p.BaseURL) || len(p.Capabilities) == 0 {
		return ErrInvalidConfig
	}
	if path := p.ModelsEndpoint; path != "" && (!strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#\r\n")) {
		return ErrInvalidConfig
	}
	for i, cap := range p.Capabilities {
		if slices.Contains(p.Capabilities[:i], cap) {
			return ErrInvalidConfig
		}
		switch p.Protocol {
		case ProtocolOpenAICompatible:
			if cap != "llm" && cap != "stt" {
				return ErrInvalidConfig
			}
		case ProtocolAnthropic:
			if cap != "llm" {
				return ErrInvalidConfig
			}
		case ProtocolDeepgram, ProtocolAssemblyAI, ProtocolAliyun, ProtocolVolcengine:
			if cap != "stt" {
				return ErrInvalidConfig
			}
		default:
			return ErrInvalidConfig
		}
	}
	for k, v := range p.CustomHeaders {
		name := strings.ToLower(k)
		if !headerName.MatchString(k) || strings.ContainsAny(v, "\r\n") || strings.Contains(name, "authorization") || strings.Contains(name, "key") || strings.Contains(name, "token") || strings.Contains(name, "cookie") || name == "host" {
			return ErrInvalidConfig
		}
	}
	return nil
}

// LoadProviderPlugins rereads the directory on each listing. Valid templates survive bad siblings.

func LoadProviderPlugins(dir string) ([]ProviderPluginManifest, error) {
	out := BuiltinProviderPlugins()
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return out, err
		}
		dir = filepath.Join(home, ".config", "mypeless", "providers")
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	for _, m := range out {
		seen[m.ID] = true
	}
	var problems []error
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			problems = append(problems, fmt.Errorf("%s: invalid plugin file", path))
			continue
		}
		raw, err := os.ReadFile(path)
		var m ProviderPluginManifest
		if err != nil || json.Unmarshal(raw, &m) != nil || seen[m.ID] || m.Profile(m.ID).Validate() != nil || m.DocsURL != "" && !validProviderURL(m.DocsURL) {
			problems = append(problems, fmt.Errorf("%s: invalid or duplicate provider", path))
			continue
		}
		m.Builtin = false
		m.SourcePath = path
		seen[m.ID] = true
		out = append(out, m)
	}
	return out, errors.Join(problems...)
}

func CloneProviders(in []ProviderProfile) []ProviderProfile {
	out := slices.Clone(in)
	for i := range out {
		out[i].Capabilities = slices.Clone(out[i].Capabilities)
		out[i].CustomHeaders = maps.Clone(out[i].CustomHeaders)
	}
	return out
}

func (s Settings) Provider(id, capability string) (ProviderProfile, error) {
	for _, p := range s.Providers {
		if p.ID == id && p.Enabled && slices.Contains(p.Capabilities, capability) {
			return p, p.Validate()
		}
	}
	return ProviderProfile{}, ErrNotFound
}

func (p ProviderProfile) options() ProviderOptions {
	return ProviderOptions{Protocol: p.Protocol, RequiresAPIKey: p.RequiresAPIKey, ModelsEndpoint: p.ModelsEndpoint, CustomHeaders: maps.Clone(p.CustomHeaders)}
}

func (s Settings) ResolveSTT(cfg STTConfig) (STTConfig, error) {
	if cfg.ProviderID == "" {
		cfg.ProviderOptions = ProviderOptions{}
		return cfg, nil
	}
	p, err := s.Provider(cfg.ProviderID, "stt")
	if err != nil {
		return STTConfig{}, err
	}
	cfg.Provider = STTProvider(p.Protocol)
	if p.Protocol == ProtocolOpenAICompatible {
		cfg.Provider = STTOpenAI
	}
	cfg.ProviderOptions = p.options()
	cfg.BaseURL = p.BaseURL
	cfg.CredentialKey = p.CredentialKey
	if cfg.Model == "" {
		cfg.Model = p.DefaultSTTModel
	}
	return cfg, nil
}

func (s Settings) ResolveLLM(cfg LLMConfig) (LLMConfig, error) {
	cfg.Fallbacks = slices.Clone(cfg.Fallbacks)
	if cfg.ProviderID != "" {
		p, err := s.Provider(cfg.ProviderID, "llm")
		if err != nil {
			return LLMConfig{}, err
		}
		cfg.Provider = "custom"
		if p.Protocol == ProtocolAnthropic {
			cfg.Provider = "anthropic"
		}
		cfg.ProviderOptions = p.options()
		cfg.BaseURL = p.BaseURL
		cfg.CredentialKey = p.CredentialKey
		if cfg.Model == "" {
			cfg.Model = p.DefaultLLMModel
		}
	} else {
		cfg.ProviderOptions = ProviderOptions{}
	}
	for i, fb := range cfg.Fallbacks {
		resolved, err := s.ResolveLLM(fb)
		if err != nil {
			return LLMConfig{}, err
		}
		cfg.Fallbacks[i] = resolved
	}
	return cfg, nil
}

func (s *Settings) ResolveProviders() error {
	seen := map[string]bool{}
	for _, p := range s.Providers {
		if seen[p.ID] || p.Validate() != nil {
			return ErrInvalidConfig
		}
		seen[p.ID] = true
	}
	speech, err := s.ResolveSTT(s.STT)
	if err != nil {
		return err
	}
	llm, err := s.ResolveLLM(s.LLM)
	if err != nil {
		return err
	}
	s.STT, s.LLM = speech, llm
	return nil
}

type ProviderCommands interface {
	ProviderPlugins() ([]ProviderPluginManifest, error)
	ListProviders() []ProviderProfile
	UpsertProvider(context.Context, ProviderProfile) error
	DeleteProvider(context.Context, string) error
	TestProvider(context.Context, string, string) error
}
