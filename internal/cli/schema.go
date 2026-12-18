package cli

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

type setupField struct {
	Key       string   `json:"key"`
	Type      string   `json:"type"`
	Values    []string `json:"values,omitempty"`
	Providers []string `json:"providers,omitempty"`
	Min       *int     `json:"min,omitempty"`
	Max       *int     `json:"max,omitempty"`
}

// Apply in declaration order, independently of argv order. Ordinary config
// setters remain authoritative for shared enums, defaults and numeric bounds.
func setupFields() []setupField {
	var result []setupField
	add := func(key, kind, providers string, values ...string) {
		f := setupField{Key: key, Type: kind, Providers: strings.Fields(providers), Values: values}
		if kind == "" {
			base := lookup(key)
			f.Type, f.Values, f.Min, f.Max = base.Type, base.Values, base.Min, base.Max
		}
		result = append(result, f)
	}
	add("stt.provider", "", "")
	add("llm.provider", "enum", "", append(slices.Clone(lookup("llm.provider").Values), "custom")...)
	add("stt.omlxMode", "enum", "omlx", "managed", "external")
	add("stt.baseURL", "url", "openai omlx")
	add("llm.baseURL", "url", "custom ollama omlx")
	add("stt.region", "enum", "aliyun", "cn-beijing", "ap-southeast-1")
	add("stt.resourceID", "enum", "volcengine", "volc.seedasr.auc", "volc.bigasr.auc_turbo")
	add("stt.model", "model", speechProviders)
	add("llm.model", "model", "omlx ollama custom openai deepseek groq openrouter")
	add("stt.language", "", "")
	add("stt.languages", "csv", "", lookup("stt.language").Values[1:]...)
	add("stt.requireOnDevice", "boolean", "apple_speech")
	add("autoPolish", "", "")
	add("polishMinChars", "", "")
	add("defaultSceneID", "existing_scene", "")
	return result
}

var proposalFields = setupFields()

func setupSchema() any {
	models := make(map[string][]string)
	for _, provider := range strings.Fields(speechProviders) {
		models[provider] = domain.STTModelPresets(domain.STTProvider(provider))
	}
	return map[string]any{
		"version":              domain.SetupVersion,
		"actions":              []string{"doctor", "inventory", "plan", "submit", "status"},
		"fields":               proposalFields,
		"sttPresets":           models,
		"dryRunRequired":       true,
		"nativeReviewRequired": true,
		"requiresDesktop":      true,
		"limits": map[string]any{
			"argumentBytes": 512, "modelBytes": 128, "maxLanguages": 8,
			"remoteHTTPSOnly": true, "remotePort": 443, "httpLoopbackOnly": true,
			"paths": setupPaths, "externalOMLXRequiresURL": true,
			"sharedOMLXRoute": true, "autoPolishRequiresLLM": true,
			"managedChanges":    "separate_native_review",
			"modelTypes":        "match_provider_or_discovered_capability",
			"customRequiresURL": true, "ollamaLoopbackOnly": true,
		},
	}
}

var setupPaths = []string{"", "/v1", "/api/v1", "/openai/v1"}
var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var sceneID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

// URL validation is entirely lexical. DNS resolution, redirect policy and
// destination-specific key binding must be enforced by the native executor.
func setupURL(raw string) (string, bool) {
	if len(raw) > 320 || strings.ContainsAny(raw, "%?#@\\") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.RawPath != "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	ip := net.ParseIP(host)
	if strings.HasPrefix(u.Host, "[") && !strings.Contains(host, ":") {
		return "", false
	}
	loop := host == "localhost" || ip.IsLoopback()
	if u.Scheme != "https" && !(loop && u.Scheme == "http") {
		return "", false
	}
	if ip != nil {
		if !loop && (!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return "", false
		}
		host = ip.String()
	} else if !loop {
		labels := strings.Split(host, ".")
		if len(host) > 253 || len(labels) < 2 {
			return "", false
		}
		for _, label := range labels {
			if !hostLabel.MatchString(label) {
				return "", false
			}
		}
		last := labels[len(labels)-1]
		if last[0] < 'a' || strings.HasPrefix(last, "0x") || slices.Contains([]string{"local", "internal", "localhost", "lan", "home"}, last) || strings.HasPrefix(host, "metadata.") {
			return "", false
		}
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port || (!loop && n != 443) {
			return "", false
		}
		if u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80 {
			port = ""
		}
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if !slices.Contains(setupPaths, u.Path) {
		return "", false
	}
	return u.String(), true
}

func proposalArgs(args []string) (map[string]string, bool) {
	values := map[string]string{}
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		_, dup := values[k]
		if !ok || dup || len(arg) > 512 {
			return nil, false
		}
		index := slices.IndexFunc(proposalFields, func(f setupField) bool { return f.Key == k })
		if index < 0 {
			return nil, false
		}
		f := proposalFields[index]
		switch f.Type {
		case "enum":
			ok = slices.Contains(f.Values, v)
		case "boolean":
			ok = v == "true" || v == "false"
		case "integer":
			n, err := strconv.Atoi(v)
			ok = err == nil && n >= *f.Min && n <= *f.Max
		case "url":
			v, ok = setupURL(v)
		case "model":
			ok = stt.ValidModelID(v)
		case "existing_scene":
			ok = sceneID.MatchString(v)
		case "csv":
			if v != "" {
				parts := strings.Split(v, ",")
				ok = len(parts) <= 8
				for i, p := range parts {
					ok = ok && slices.Contains(f.Values, p) && !slices.Contains(parts[:i], p)
				}
			}
		default:
			ok = false
		}
		if !ok {
			return nil, false
		}
		values[k] = v
	}
	return values, len(values) > 0
}

func matchesCapability(discovered map[string]string, id, service string) bool {
	if capability := discovered[id]; capability != "" && capability != service {
		return false
	}
	switch service {
	case "stt":
		return !slices.Contains(lookup("llm.model").Values, id)
	case "llm":
		return !slices.Contains(lookup("stt.model").Values, id)
	}
	return false
}

func applyProposal(base domain.SetupSnapshot, values map[string]string) (settings, bool) {
	s := base.Settings
	for _, f := range proposalFields {
		v, ok := values[f.Key]
		if !ok {
			continue
		}
		provider := string(s.STT.Provider)
		if strings.HasPrefix(f.Key, "llm.") {
			provider = s.LLM.Provider
		}
		if len(f.Providers) > 0 && !slices.Contains(f.Providers, provider) {
			return s, false
		}
		switch f.Key {
		case "llm.provider":
			if s.LLM.Provider != v || (v != "custom" && proposalValue(s, "llm.provider") != v) {
				s.LLM, _ = domain.LLMPreset(v)
			}
		case "stt.omlxMode":
			s.STT.OMLXMode = v
			if v == "managed" {
				s.STT.BaseURL = ""
			}
		case "stt.baseURL":
			if s.STT.Provider == domain.STTOMLX && s.STT.EffectiveOMLXMode() != "external" {
				return s, false
			}
			s.STT.BaseURL = v
		case "llm.baseURL":
			s.LLM.BaseURL = v
		case "stt.requireOnDevice":
			s.STT.RequireOnDevice = v == "true"
		case "stt.region":
			s.STT.Region = v
		case "stt.resourceID":
			s.STT.ResourceID = v
		case "stt.languages":
			s.STT.Languages = nil
			if v != "" {
				s.STT.Languages = strings.Split(v, ",")
			}
		case "defaultSceneID":
			if !slices.Contains(base.SceneIDs, v) {
				return s, false
			}
			s.DefaultSceneID = v
		case "stt.model", "llm.model":
			service, _, _ := strings.Cut(f.Key, ".")
			v = blankAuto(v)
			if v != "" && !matchesCapability(base.ModelCapabilities, v, service) {
				return s, false
			}
			if service == "stt" {
				s.STT.Model = v
				discovered := provider == "omlx" && base.ModelCapabilities[v] == "stt"
				compatible := provider == "openai" && s.STT.BaseURL != "" && !slices.Contains(lookup("stt.model").Values, v)
				if !discovered && !compatible && validateEdit(&s, map[string]string{f.Key: v}) != "" {
					return s, false
				}
			} else {
				if provider == "omlx" && v != "" && base.ModelCapabilities[v] != "llm" {
					return s, false
				}
				s.LLM.Model = v
			}
		default:
			if !lookup(f.Key).set(&s, v) {
				return s, false
			}
		}
	}
	external := s.STT.EffectiveOMLXMode() == domain.OMLXModeExternal
	if s.STT.Provider == domain.STTOMLX && external != (s.STT.BaseURL != "") {
		return s, false
	}
	switch s.LLM.Provider {
	case string(domain.LLMCodex):
		// Local Codex uses no BaseURL.
	case "omlx":
		if external && (s.STT.Provider != domain.STTOMLX || s.LLM.BaseURL != s.STT.BaseURL) {
			return s, false
		}
		if !external && s.LLM.BaseURL != "" {
			return s, false
		}
	case "custom":
		if s.LLM.BaseURL == "" {
			return s, false
		}
	case "ollama":
		if llmEndpoint(s.LLM) != "loopback" {
			return s, false
		}
	}
	for _, raw := range []string{s.STT.BaseURL, s.LLM.BaseURL} {
		if raw != "" {
			if _, ok := setupURL(raw); !ok {
				return s, false
			}
		}
	}
	if llmProvider(&s) == "none" {
		if values["autoPolish"] == "true" {
			return s, false
		}
		if values["llm.provider"] == "none" {
			s.AutoPolish = false
		}
	}
	old := base.Settings
	modeChanged := old.STT.EffectiveOMLXMode() != s.STT.EffectiveOMLXMode()
	if old.STT.Provider != s.STT.Provider || old.STT.BaseURL != s.STT.BaseURL || modeChanged ||
		old.STT.Region != s.STT.Region || old.STT.ResourceID != s.STT.ResourceID {
		s.STT.CredentialKey = ""
	}
	if old.LLM.Provider != s.LLM.Provider || old.LLM.BaseURL != s.LLM.BaseURL || s.LLM.Provider == "omlx" && modeChanged {
		s.LLM.CredentialKey = ""
		s.LLM.CachedModel = ""
	}
	if old.LLM.Model != s.LLM.Model {
		s.LLM.CachedModel = ""
	}
	return s, true
}

func proposalValue(s settings, k string) any {
	switch k {
	case "stt.baseURL":
		return speechEndpoint(s.STT)
	case "llm.baseURL":
		return llmEndpoint(s.LLM)
	case "stt.region":
		return s.STT.Region
	case "stt.resourceID":
		return s.STT.ResourceID
	case "stt.languages":
		return strings.Join(s.STT.Languages, ",")
	case "stt.model":
		return auto(s.STT.Model)
	case "llm.model":
		return auto(s.LLM.Model)
	case "llm.provider":
		if s.LLM.Provider == "omlx" || s.LLM.Provider == "ollama" || s.LLM.IsCodex() {
			return s.LLM.Provider
		}
		return llmProvider(&s)
	case "defaultSceneID":
		return s.DefaultSceneID
	default:
		return lookup(k).read(&s)
	}
}

func preview(base domain.SetupSnapshot, next settings, values map[string]string) domain.SetupPlan {
	p := domain.SetupPlan{
		PlanID: randomID(), BaseRevision: base.Revision,
		Changes: []domain.SetupChange{}, Dependencies: []string{}, Risks: []string{},
		Tests: domain.SetupTests{STT: "pending", LLM: "skipped"},
	}
	old := base.Settings
	for _, f := range proposalFields {
		k := f.Key
		a, b := proposalValue(old, k), proposalValue(next, k)
		urlChanged := k == "stt.baseURL" && old.STT.BaseURL != next.STT.BaseURL || k == "llm.baseURL" && old.LLM.BaseURL != next.LLM.BaseURL
		if a == b && !urlChanged {
			continue
		}
		_, explicit := values[k]
		// Never echo legacy free text or endpoint paths to the agent. The desktop
		// receives exact values separately for endpoint review.
		switch k {
		case "stt.model", "llm.model":
			// A private legacy name can be a local path or contain credentials.
			a = lookup(k).read(&old)
			if !explicit {
				b = lookup(k).read(&next)
			}
		case "defaultSceneID":
			a = "existing_scene"
		case "stt.languages", "stt.region", "stt.resourceID":
			if _, valid := proposalArgs([]string{k + "=" + a.(string)}); !valid && a != "" {
				a = "custom"
			}
			if _, valid := proposalArgs([]string{k + "=" + b.(string)}); !valid && b != "" {
				b = "custom"
			}
		}
		p.Changes = append(p.Changes, domain.SetupChange{Key: k, Before: a, After: b, Implicit: !explicit})
		if urlChanged {
			p.Dependencies = append(p.Dependencies, "review_"+k)
		}
	}
	for _, key := range []string{"stt.credentialLinked", "llm.credentialLinked", "llm.cachedModelAvailable"} {
		f := lookup(key)
		a, b := f.read(&old), f.read(&next)
		if a != b {
			p.Changes = append(p.Changes, domain.SetupChange{Key: key, Before: a, After: b, Implicit: true})
		}
	}
	if llmProvider(&next) != "none" {
		p.Tests.LLM = "pending"
		if llmEndpoint(next.LLM) != "loopback" {
			p.Risks = append(p.Risks, "remote_text", "llm_test_may_charge")
			if next.LLM.CredentialKey == "" {
				p.Dependencies = append(p.Dependencies, "llm_key")
			}
		}
	}
	if next.STT.Provider == domain.STTAppleSpeech {
		if !next.STT.RequireOnDevice {
			p.Risks = append(p.Risks, "confirm_apple_network", "remote_audio")
		}
	} else if speechEndpoint(next.STT) != "loopback" {
		p.Risks = append(p.Risks, "remote_audio", "stt_test_may_charge")
		if next.STT.CredentialKey == "" {
			p.Dependencies = append(p.Dependencies, "stt_key")
		}
	}
	if next.STT.Provider == domain.STTOMLX || next.LLM.Provider == "omlx" {
		p.Dependencies = append(p.Dependencies, "verify_omlx_and_models")
	}
	return p
}
