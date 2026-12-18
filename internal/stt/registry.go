package stt

import (
	"net/http"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// TranscriptionTimeout bounds a complete transcription, including provider polling.
const TranscriptionTimeout = 2 * time.Minute

type options struct {
	client        *http.Client
	pollInterval  time.Duration
	omlxManager   *OMLXManager
	omniManager   *OmniManager
	omniInstaller *OmniInstaller
}

// Option configures cloud speech engines.
type Option func(*options)

// WithHTTPClient supplies the HTTP client used for cloud requests.
func WithHTTPClient(client *http.Client) Option {
	return func(opts *options) { opts.client = client }
}

// WithOMLXManager injects a shared managed oMLX lifecycle manager into the oMLX speech engine.
func WithOMLXManager(manager *OMLXManager) Option {
	return func(opts *options) { opts.omlxManager = manager }
}

// WithOmniManager injects a shared managed sglang-omni lifecycle manager into the omni speech engine.
func WithOmniManager(manager *OmniManager) Option {
	return func(opts *options) { opts.omniManager = manager }
}

// WithOmniInstaller injects a shared sglang-omni installer into the omni speech engine.
func WithOmniInstaller(installer *OmniInstaller) Option {
	return func(opts *options) { opts.omniInstaller = installer }
}

// WithAssemblyAIPollInterval sets the delay between AssemblyAI status checks.
// A non-positive interval selects the default.
func WithAssemblyAIPollInterval(interval time.Duration) Option {
	return func(opts *options) { opts.pollInterval = interval }
}

// Registry holds the built-in speech engines in display order.
type Registry struct {
	engines []domain.STTEngine
}

var _ domain.STTRegistry = (*Registry)(nil)

// NewRegistry registers the built-in speech engines in display order.
func NewRegistry(secrets domain.SecretStore, opts ...Option) *Registry {
	config := resolveOptions(opts)
	return &Registry{engines: []domain.STTEngine{
		NewAppleSpeech(),
		newOmni(secrets, config),
		newOMLX(secrets, config),
		newOpenAI(secrets, config),
		newDeepgram(secrets, config),
		newAssemblyAI(secrets, config),
		newAliyun(secrets, config),
		newVolcengine(secrets, config),
	}}
}

func (r *Registry) Engine(provider domain.STTProvider) (domain.STTEngine, error) {
	for _, engine := range r.engines {
		if engine.ID() == provider {
			return engine, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *Registry) Engines() []domain.STTEngine {
	return append([]domain.STTEngine(nil), r.engines...)
}

func resolveOptions(opts []Option) options {
	var config options
	for _, opt := range opts {
		opt(&config)
	}
	if config.client == nil {
		config.client = &http.Client{Timeout: 60 * time.Second}
	}
	client := *config.client
	// In particular, net/http does not strip provider-specific credential
	// headers on cross-host redirects.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	config.client = &client
	if config.pollInterval <= 0 {
		config.pollInterval = time.Second
	}
	return config
}
