package llm

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	localIMEPredictPositiveTTL  = 60 * time.Second
	localIMEPredictNegativeTTL  = 30 * time.Second
	localIMEPredictProbeTimeout = 500 * time.Millisecond
	localIMEPredictInitialWait  = 150 * time.Millisecond
	localOMLXDefaultBaseURL     = "http://127.0.0.1:8000/v1"
	localOllamaDefaultBaseURL   = "http://127.0.0.1:11434/v1"
	maxLocalAPIKeyFileBytes     = 4096
	maxLocalIMEPredictParamsB   = 9.0
)

type localIMEProbeTarget struct {
	BaseURL        string
	Provider       string
	CredentialKey  string
	APIKeyFile     string
	FallbackNoAuth bool
}

type localIMEPredictConfig struct {
	endpointsOverride []localIMEProbeTarget
	useDefaultProbes  bool
	hasTimings        bool
	probeTimeout      time.Duration
	initialWait       time.Duration
}

type localFastModelCandidate struct {
	config  domain.LLMConfig
	apiKey  string
	modelID string
}

type localFastModelCache struct {
	mu          sync.Mutex
	initialized bool
	found       bool
	candidate   localFastModelCandidate
	key         string
	expiresAt   time.Time
	probing     bool
	probingKey  string
	probeDone   chan struct{}
}

type localModelsResponse struct {
	Data []localModelEntry `json:"data"`
}

type localModelEntry struct {
	ID        string `json:"id"`
	ModelType string `json:"model_type"`
}

// withLocalIMEProbeEndpoints overrides the local loopback discovery probe list
// for tests and benchmarks. Every endpoint is still strictly validated to be a
// loopback URL before any network call is attempted.
func withLocalIMEProbeEndpoints(targets ...localIMEProbeTarget) Option {
	return func(c *OpenAIClient) {
		if c.localIMEConfig == nil {
			c.localIMEConfig = &localIMEPredictConfig{}
		}
		cp := make([]localIMEProbeTarget, len(targets))
		copy(cp, targets)
		c.localIMEConfig.endpointsOverride = cp
	}
}

// withLocalIMEProbeTimings overrides probe timeout and initial wait for tests.
func withLocalIMEProbeTimings(probeTimeout, initialWait time.Duration) Option {
	return func(c *OpenAIClient) {
		if c.localIMEConfig == nil {
			c.localIMEConfig = &localIMEPredictConfig{}
		}
		c.localIMEConfig.hasTimings = true
		c.localIMEConfig.probeTimeout = probeTimeout
		c.localIMEConfig.initialWait = initialWait
	}
}

// withLocalIMEDefaultProbes enables the default well-known loopback probes
// (oMLX :8000, Ollama :11434) even when running under go test.
func withLocalIMEDefaultProbes() Option {
	return func(c *OpenAIClient) {
		if c.localIMEConfig == nil {
			c.localIMEConfig = &localIMEPredictConfig{}
		}
		c.localIMEConfig.useDefaultProbes = true
	}
}

// isStrictLoopbackURL reports whether rawURL is a well-formed http/https URL
// targeting strictly a local loopback host (127.0.0.0/8, ::1, or localhost)
// with no embedded userinfo.
func isStrictLoopbackURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func defaultOMLXAPIKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".omlx", ".api_key")
}

// readLocalAPIKeyFile reads an optional local API key file (e.g. ~/.omlx/.api_key).
// It refuses symlinks, oversized files, and group/world-readable files on Unix,
// and never logs or echoes key contents.
func readLocalAPIKeyFile(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxLocalAPIKeyFileBytes {
		return ""
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	key := strings.TrimSpace(string(raw))
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return ""
	}
	return key
}

func normalizeLoopbackProbeKey(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Host)
	path := strings.TrimRight(parsed.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	return scheme + "://" + host + path
}

func (c *OpenAIClient) localIMEProbeTimeout() time.Duration {
	if c != nil && c.localIMEConfig != nil && c.localIMEConfig.probeTimeout > 0 {
		return c.localIMEConfig.probeTimeout
	}
	return localIMEPredictProbeTimeout
}

func (c *OpenAIClient) localIMEInitialWait() time.Duration {
	if c != nil && c.localIMEConfig != nil && c.localIMEConfig.hasTimings {
		if c.localIMEConfig.initialWait < 0 {
			return 0
		}
		return c.localIMEConfig.initialWait
	}
	return localIMEPredictInitialWait
}

func (c *OpenAIClient) localIMEProbeTargets(cfg domain.Settings) []localIMEProbeTarget {
	var rawTargets []localIMEProbeTarget
	if c != nil && c.localIMEConfig != nil && c.localIMEConfig.endpointsOverride != nil {
		rawTargets = c.localIMEConfig.endpointsOverride
	} else {
		// 1. Configured STT loopback endpoint or Mypeless managed oMLX port.
		sttCfg := cfg.STT
		if resolved, err := cfg.ResolveSTT(cfg.STT); err == nil {
			sttCfg = resolved
		}
		if strings.TrimSpace(sttCfg.BaseURL) != "" && isStrictLoopbackURL(sttCfg.BaseURL) {
			provider := strings.TrimSpace(string(sttCfg.Provider))
			if provider == "" {
				provider = "local"
			}
			rawTargets = append(rawTargets, localIMEProbeTarget{
				BaseURL:        strings.TrimRight(strings.TrimSpace(sttCfg.BaseURL), "/"),
				Provider:       provider,
				CredentialKey:  strings.TrimSpace(sttCfg.CredentialKey),
				FallbackNoAuth: true,
			})
		}
		if sttCfg.Provider == domain.STTOMLX && sttCfg.EffectiveOMLXMode() == domain.OMLXModeManaged {
			port := strings.TrimSpace(buildinfo.OMLXDefaultPort)
			if port != "" {
				rawTargets = append(rawTargets, localIMEProbeTarget{
					BaseURL:        "http://127.0.0.1:" + port + "/v1",
					Provider:       "omlx",
					APIKeyFile:     defaultOMLXAPIKeyPath(),
					FallbackNoAuth: true,
				})
			}
		}

		// 2 & 3. Standard local oMLX (:8000) and Ollama (:11434) loopback servers.
		// During unit tests, skip probing the host machine's live ports unless
		// explicitly opted in so tests remain hermetic and deterministic.
		allowDefaults := !testing.Testing() || (c != nil && c.localIMEConfig != nil && c.localIMEConfig.useDefaultProbes)
		if allowDefaults {
			rawTargets = append(rawTargets,
				localIMEProbeTarget{
					BaseURL:        localOMLXDefaultBaseURL,
					Provider:       "omlx",
					APIKeyFile:     defaultOMLXAPIKeyPath(),
					FallbackNoAuth: true,
				},
				localIMEProbeTarget{
					BaseURL:        localOllamaDefaultBaseURL,
					Provider:       "ollama",
					FallbackNoAuth: true,
				},
			)
		}
	}

	out := make([]localIMEProbeTarget, 0, len(rawTargets))
	seen := make(map[string]struct{}, len(rawTargets))
	for _, target := range rawTargets {
		base := strings.TrimRight(strings.TrimSpace(target.BaseURL), "/")
		if !isStrictLoopbackURL(base) {
			continue
		}
		dedupKey := normalizeLoopbackProbeKey(base)
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		target.BaseURL = base
		if target.Provider == "" {
			target.Provider = "local"
		}
		out = append(out, target)
	}
	return out
}

func localIMEProbeCacheKey(targets []localIMEProbeTarget) string {
	if len(targets) == 0 {
		return ""
	}
	var b strings.Builder
	for i, t := range targets {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(t.BaseURL)
		b.WriteByte('|')
		b.WriteString(t.CredentialKey)
		b.WriteByte('|')
		b.WriteString(t.APIKeyFile)
	}
	return b.String()
}

func (c *OpenAIClient) localLoopbackHTTPClient() *http.Client {
	if c != nil && c.hasCustomHTTPClient && c.httpClient != nil {
		cp := *c.httpClient
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &cp
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil, // Never route loopback probes through an HTTP proxy.
			DialContext: (&net.Dialer{
				Timeout: 250 * time.Millisecond,
			}).DialContext,
			ResponseHeaderTimeout: c.localIMEProbeTimeout(),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *OpenAIClient) probeLocalEndpoint(ctx context.Context, target localIMEProbeTarget) (localFastModelCandidate, bool) {
	if !isStrictLoopbackURL(target.BaseURL) {
		return localFastModelCandidate{}, false
	}
	httpClient := c.localLoopbackHTTPClient()

	var (
		apiKey        string
		credentialKey string
	)
	if target.CredentialKey != "" && c.secrets != nil {
		if raw, err := c.secrets.Get(ctx, target.CredentialKey); err == nil {
			if k := strings.TrimSpace(string(raw)); k != "" {
				apiKey = k
				credentialKey = target.CredentialKey
			}
		}
	}
	if apiKey == "" && target.APIKeyFile != "" {
		apiKey = readLocalAPIKeyFile(target.APIKeyFile)
	}

	fetchModels := func(key string) ([]localModelEntry, int, error) {
		doGet := func(targetURL string) (*http.Response, error) {
			if !isStrictLoopbackURL(targetURL) {
				return nil, domain.ErrInvalidConfig
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Accept", "application/json")
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			return httpClient.Do(req)
		}

		resp, err := doGet(target.BaseURL + "/models")
		if err != nil {
			return nil, 0, err
		}
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && shouldTryV1Fallback(target.BaseURL) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
			_ = resp.Body.Close()
			resp, err = doGet(target.BaseURL + "/v1/models")
			if err != nil {
				return nil, 0, err
			}
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
			return nil, resp.StatusCode, ErrUpstream
		}
		var decoded localModelsResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&decoded); err != nil {
			return nil, resp.StatusCode, err
		}
		return decoded.Data, resp.StatusCode, nil
	}

	usedKey := apiKey
	entries, status, err := fetchModels(usedKey)
	if err != nil && usedKey != "" && target.FallbackNoAuth && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		usedKey = ""
		credentialKey = ""
		entries, _, err = fetchModels("")
	}
	if err != nil || len(entries) == 0 {
		return localFastModelCandidate{}, false
	}

	bestID, ok := selectBestLocalIMEPredictModel(entries)
	if !ok {
		return localFastModelCandidate{}, false
	}

	cand := localFastModelCandidate{
		config: domain.LLMConfig{
			Provider:      target.Provider,
			BaseURL:       target.BaseURL,
			Model:         bestID,
			CredentialKey: credentialKey,
		},
		modelID: bestID,
	}
	if credentialKey == "" && usedKey != "" {
		cand.apiKey = usedKey
	}
	return cand, true
}

func (c *OpenAIClient) runLocalIMEProbe(cacheKey string, targets []localIMEProbeTarget, done chan struct{}) {
	defer close(done)

	probeCtx, cancel := context.WithTimeout(context.Background(), c.localIMEProbeTimeout())
	defer cancel()

	var (
		foundCand localFastModelCandidate
		found     bool
	)
	for _, target := range targets {
		if probeCtx.Err() != nil {
			break
		}
		if cand, ok := c.probeLocalEndpoint(probeCtx, target); ok {
			foundCand = cand
			found = true
			break
		}
	}

	c.localIMECache.mu.Lock()
	now := c.clock()
	if c.localIMECache.probingKey == cacheKey {
		c.localIMECache.initialized = true
		c.localIMECache.key = cacheKey
		c.localIMECache.found = found
		c.localIMECache.candidate = foundCand
		if found {
			c.localIMECache.expiresAt = now.Add(localIMEPredictPositiveTTL)
		} else {
			c.localIMECache.expiresAt = now.Add(localIMEPredictNegativeTTL)
		}
		c.localIMECache.probing = false
		c.localIMECache.probeDone = nil
	}
	c.localIMECache.mu.Unlock()
}

func (c *OpenAIClient) startOrJoinLocalIMEProbeLocked(cacheKey string, targets []localIMEProbeTarget) chan struct{} {
	if c.localIMECache.probing && c.localIMECache.probingKey == cacheKey && c.localIMECache.probeDone != nil {
		return c.localIMECache.probeDone
	}
	done := make(chan struct{})
	c.localIMECache.probing = true
	c.localIMECache.probingKey = cacheKey
	c.localIMECache.probeDone = done
	go c.runLocalIMEProbe(cacheKey, targets, done)
	return done
}

func (c *OpenAIClient) invalidateLocalIMECache() {
	if c == nil {
		return
	}
	c.localIMECache.mu.Lock()
	c.localIMECache.expiresAt = time.Time{}
	c.localIMECache.mu.Unlock()
}

// canLocalIMEPredict performs O(1) cached local loopback fast-model discovery.
// On a valid cache hit it returns immediately. On a stale entry it triggers an
// async background refresh and returns the cached result immediately. On a cold
// start it triggers the bounded singleflight probe and waits up to 150ms so
// initial /api/compute/ping calls can already advertise "ime_predict" on
// responsive loopback servers without ever stalling.
func (c *OpenAIClient) canLocalIMEPredict(cfg domain.Settings) (localFastModelCandidate, bool) {
	if c == nil {
		return localFastModelCandidate{}, false
	}
	targets := c.localIMEProbeTargets(cfg)
	if len(targets) == 0 {
		return localFastModelCandidate{}, false
	}
	cacheKey := localIMEProbeCacheKey(targets)

	c.localIMECache.mu.Lock()
	now := c.clock()
	if c.localIMECache.initialized && c.localIMECache.key == cacheKey {
		if now.Before(c.localIMECache.expiresAt) {
			cand, ok := c.localIMECache.candidate, c.localIMECache.found
			c.localIMECache.mu.Unlock()
			return cand, ok
		}
		// Stale entry: trigger non-blocking background refresh and return cached state.
		cand, ok := c.localIMECache.candidate, c.localIMECache.found
		c.startOrJoinLocalIMEProbeLocked(cacheKey, targets)
		c.localIMECache.mu.Unlock()
		return cand, ok
	}

	done := c.startOrJoinLocalIMEProbeLocked(cacheKey, targets)
	c.localIMECache.mu.Unlock()

	wait := c.localIMEInitialWait()
	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
		}
	}

	c.localIMECache.mu.Lock()
	defer c.localIMECache.mu.Unlock()
	if c.localIMECache.initialized && c.localIMECache.key == cacheKey {
		return c.localIMECache.candidate, c.localIMECache.found
	}
	return localFastModelCandidate{}, false
}

// resolveLocalIMEPredictCandidate returns a cached local loopback fast model,
// or waits (bounded by ctx and probe timeout) when the cache is uninitialized
// or expired.
func (c *OpenAIClient) resolveLocalIMEPredictCandidate(ctx context.Context, cfg domain.Settings) (localFastModelCandidate, bool) {
	if c == nil {
		return localFastModelCandidate{}, false
	}
	targets := c.localIMEProbeTargets(cfg)
	if len(targets) == 0 {
		return localFastModelCandidate{}, false
	}
	cacheKey := localIMEProbeCacheKey(targets)

	c.localIMECache.mu.Lock()
	now := c.clock()
	if c.localIMECache.initialized && c.localIMECache.key == cacheKey && now.Before(c.localIMECache.expiresAt) {
		cand, ok := c.localIMECache.candidate, c.localIMECache.found
		c.localIMECache.mu.Unlock()
		return cand, ok
	}
	done := c.startOrJoinLocalIMEProbeLocked(cacheKey, targets)
	c.localIMECache.mu.Unlock()

	if ctx == nil {
		<-done
	} else {
		select {
		case <-done:
		case <-ctx.Done():
			return localFastModelCandidate{}, false
		}
	}

	c.localIMECache.mu.Lock()
	defer c.localIMECache.mu.Unlock()
	if c.localIMECache.initialized && c.localIMECache.key == cacheKey {
		return c.localIMECache.candidate, c.localIMECache.found
	}
	return localFastModelCandidate{}, false
}

// WarmIMEPredict proactively probes local loopback endpoints (bounded by ctx
// and 500ms) so subsequent CanIMEPredict calls hit the O(1) cache immediately.
func (c *OpenAIClient) WarmIMEPredict(ctx context.Context, cfg domain.Settings) bool {
	if c == nil {
		return false
	}
	if hasConfiguredFastIMECandidate(cfg) {
		return true
	}
	_, ok := c.resolveLocalIMEPredictCandidate(ctx, cfg)
	return ok
}

// WarmIMEPredict proactively warms the local loopback fast-model discovery
// cache on the underlying OpenAI-compatible client.
func (r *RouterClient) WarmIMEPredict(ctx context.Context, cfg domain.Settings) bool {
	if r == nil || r.openai == nil {
		return false
	}
	return r.openai.WarmIMEPredict(ctx, cfg)
}

var (
	excludedLocalModelTypes = []string{
		"audio", "stt", "asr", "tts", "embed", "rerank", "whisper", "speech", "diffusion", "image", "ocr",
	}
	excludedLocalModelSubstrings = []string{
		"asr", "whisper", "sensevoice", "fun-asr", "glm-asr",
		"tts", "kokoro", "cosyvoice", "parakeet", "moonshine",
		"embed", "rerank", "bge", "clip", "vl-", "-vl", "vision", "ocr",
		"reasoner", "thinking", "qwq",
		"70b", "72b", "32b", "35b", "30b", "27b", "24b", "14b", "12b",
	}
	excludedLocalModelExactTokens = map[string]struct{}{
		"r1":  {},
		"o1":  {},
		"o3":  {},
		"vl":  {},
		"asr": {},
		"tts": {},
		"stt": {},
		"ocr": {},
	}
)

func isExcludedLocalIMEPredictModel(entry localModelEntry) bool {
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		return true
	}
	if mt := strings.ToLower(strings.TrimSpace(entry.ModelType)); mt != "" {
		for _, bad := range excludedLocalModelTypes {
			if strings.Contains(mt, bad) {
				return true
			}
		}
	}
	lower := strings.ToLower(id)
	for _, bad := range excludedLocalModelSubstrings {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return r == '-' || r == '_' || r == ':' || r == '/' || r == ' '
	})
	for _, tok := range tokens {
		if _, bad := excludedLocalModelExactTokens[tok]; bad {
			return true
		}
		if len(tok) >= 2 && tok[len(tok)-1] == 'b' {
			if params, err := strconv.ParseFloat(tok[:len(tok)-1], 64); err == nil && params > maxLocalIMEPredictParamsB {
				return true
			}
		}
	}
	return false
}

type localModelRankRule struct {
	pattern string
	score   int
}

// localIMEPredictRankRules orders compact Chinese-strong 1.5B–4B models first,
// preferring 2B/1.7B/3B sweet-spot models over 0.8B and 4B, followed by other
// small <= 8B instruct/chat models.
var localIMEPredictRankRules = []localModelRankRule{
	// Tier 1: compact Chinese-strong Qwen models (1.5B-4B sweet spot first).
	{pattern: "qwen3.5-2b", score: 10},
	{pattern: "qwen3-1.7b", score: 20},
	{pattern: "qwen2.5-3b", score: 30},
	{pattern: "qwen3.5-4b", score: 40},
	{pattern: "qwen3-4b", score: 50},
	{pattern: "qwen3.5-0.8b", score: 60},
	{pattern: "qwen3-0.6b", score: 70},
	{pattern: "qwen2.5-1.5b", score: 80},
	{pattern: "qwen3.5-", score: 90},
	{pattern: "qwen3-", score: 95},
	{pattern: "qwen2.5-", score: 100},
	// Tier 2: other compact small chat/instruct models (<= 8B).
	{pattern: "llama-3.2-3b", score: 110},
	{pattern: "llama3.2-3b", score: 110},
	{pattern: "gemma-3-4b", score: 115},
	{pattern: "gemma3-4b", score: 115},
	{pattern: "gemma-2-2b", score: 120},
	{pattern: "gemma2-2b", score: 120},
	{pattern: "llama-3.2-1b", score: 125},
	{pattern: "llama3.2-1b", score: 125},
	{pattern: "gemma-3-1b", score: 130},
	{pattern: "gemma3-1b", score: 130},
	{pattern: "inkling-2-mini", score: 140},
	{pattern: "phi-4-mini", score: 145},
	{pattern: "phi4-mini", score: 145},
}

func normalizeModelForRank(id string) string {
	r := strings.NewReplacer(":", "-", "_", "-", "/", "-")
	return r.Replace(strings.ToLower(strings.TrimSpace(id)))
}

func scoreLocalIMEPredictModel(id string) int {
	norm := normalizeModelForRank(id)
	baseScore := 200
	for _, rule := range localIMEPredictRankRules {
		if strings.Contains(norm, rule.pattern) {
			baseScore = rule.score
			break
		}
	}
	// Prefer fast 4-bit quantizations over heavier 8-bit/fp16 variants within the same model family.
	quantTieBreak := 3
	switch {
	case strings.Contains(norm, "4bit") || strings.Contains(norm, "q4") || strings.Contains(norm, "oq4"):
		quantTieBreak = 0
	case strings.Contains(norm, "3bit") || strings.Contains(norm, "q3") || strings.Contains(norm, "oq3") ||
		strings.Contains(norm, "2bit") || strings.Contains(norm, "q2") || strings.Contains(norm, "oq2"):
		quantTieBreak = 1
	case strings.Contains(norm, "6bit") || strings.Contains(norm, "q6") ||
		strings.Contains(norm, "8bit") || strings.Contains(norm, "q8"):
		quantTieBreak = 2
	}
	return baseScore*10 + quantTieBreak
}

func selectBestLocalIMEPredictModel(entries []localModelEntry) (string, bool) {
	var (
		bestID    string
		bestScore int
		found     bool
	)
	for _, entry := range entries {
		if isExcludedLocalIMEPredictModel(entry) {
			continue
		}
		id := strings.TrimSpace(entry.ID)
		score := scoreLocalIMEPredictModel(id)
		if !found || score < bestScore || (score == bestScore && id < bestID) {
			bestID = id
			bestScore = score
			found = true
		}
	}
	return bestID, found
}
