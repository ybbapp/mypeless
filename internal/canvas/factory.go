package canvas

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

const defaultCodexCooldown = 5 * time.Minute

// ErrNoDriverAvailable indicates neither Codex nor an API LLM configuration is usable.
var ErrNoDriverAvailable = errors.New("no live canvas driver available")

// FactoryConfig configures automatic/explicit driver selection and Codex cooldown.
type FactoryConfig struct {
	Driver        domain.CanvasDriver
	CodexPool     *CodexPool
	CodexConfig   CodexConfig
	LLMClient     ToolChatCaller
	LLMConfig     domain.LLMConfig
	FindBinary    func(provider string) string
	CodexCooldown time.Duration
	Now           func() time.Time
	OnFallback    func(from, to string, reason error)
}

// DriverResolver manages driver selection (auto / codex / api), Codex cooldown
// tracking (default 5 min after failure), and automatic fallback to API.
type DriverResolver struct {
	cfg           FactoryConfig
	pool          *CodexPool
	findBinary    func(provider string) string
	now           func() time.Time
	cooldown      time.Duration
	mu            sync.Mutex
	cooldownUntil time.Time
	lastCodexErr  error
}

// NewDriverResolver constructs a DriverResolver that also implements Factory() DriverFactory.
func NewDriverResolver(cfg FactoryConfig) *DriverResolver {
	finder := cfg.FindBinary
	if finder == nil {
		finder = agentcli.FindBinary
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	cooldown := cfg.CodexCooldown
	if cooldown <= 0 {
		cooldown = defaultCodexCooldown
	}
	pool := cfg.CodexPool
	if pool == nil {
		cc := cfg.CodexConfig
		if cc.FindBinary == nil {
			cc.FindBinary = finder
		}
		pool = NewCodexPool(cc)
	}
	return &DriverResolver{
		cfg:        cfg,
		pool:       pool,
		findBinary: finder,
		now:        now,
		cooldown:   cooldown,
	}
}

// NewDriverFactory returns a DriverFactory applying auto/codex/api resolution
// and automatic Codex-to-API fallback with a 5-minute cooldown on Codex failure.
func NewDriverFactory(cfg FactoryConfig) DriverFactory {
	return NewDriverResolver(cfg).Open
}

// Pool returns the underlying CodexPool so callers can Close it on shutdown.
func (r *DriverResolver) Pool() *CodexPool { return r.pool }

// CodexInCooldown reports whether Codex is currently suppressed due to a recent failure.
func (r *DriverResolver) CodexInCooldown() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now().Before(r.cooldownUntil)
}

// LastCodexError returns the error that triggered the most recent Codex cooldown.
func (r *DriverResolver) LastCodexError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastCodexErr
}

// Open resolves and opens a DriverSession according to the configured CanvasDriver.
func (r *DriverResolver) Open(ctx context.Context, init SessionInit) (DriverSession, error) {
	mode := r.cfg.Driver
	if mode == "" {
		mode = domain.CanvasDriverAuto
	}

	apiReady := r.cfg.LLMClient != nil && isLLMConfigReady(r.cfg.LLMConfig)

	switch mode {
	case domain.CanvasDriverAPI:
		if !apiReady {
			return nil, ErrNoDriverAvailable
		}
		return NewAPISession(r.cfg.LLMClient, r.cfg.LLMConfig, init), nil

	case domain.CanvasDriverCodex:
		model, effort := codexModelOverride(r.cfg.LLMConfig)
		sess, err := OpenCodexSessionWithOptions(ctx, r.pool, init, model, effort)
		if err != nil {
			r.markCodexCooldown(err)
			return nil, err
		}
		return sess, nil

	default: // auto
		if !r.CodexInCooldown() && r.codexBinaryPresent() {
			model, effort := codexModelOverride(r.cfg.LLMConfig)
			sess, err := OpenCodexSessionWithOptions(ctx, r.pool, init, model, effort)
			if err == nil {
				return sess, nil
			}
			r.markCodexCooldown(err)
			if apiReady {
				if r.cfg.OnFallback != nil {
					r.cfg.OnFallback("codex", "api", err)
				}
				return NewAPISession(r.cfg.LLMClient, r.cfg.LLMConfig, init), nil
			}
			return nil, err
		}
		if apiReady {
			return NewAPISession(r.cfg.LLMClient, r.cfg.LLMConfig, init), nil
		}
		if err := r.LastCodexError(); err != nil {
			return nil, err
		}
		return nil, ErrNoDriverAvailable
	}
}

func (r *DriverResolver) codexBinaryPresent() bool {
	if strings.TrimSpace(r.cfg.CodexConfig.BinaryPath) != "" {
		return true
	}
	return r.findBinary("codex") != ""
}

func (r *DriverResolver) markCodexCooldown(err error) {
	r.mu.Lock()
	r.cooldownUntil = r.now().Add(r.cooldown)
	r.lastCodexErr = err
	r.mu.Unlock()
}

func codexModelOverride(cfg domain.LLMConfig) (model, effort string) {
	if !cfg.IsCodex() {
		return "", ""
	}
	model = strings.TrimSpace(cfg.Model)
	if strings.EqualFold(model, string(domain.LLMCodex)) {
		model = ""
	}
	effort = strings.TrimSpace(cfg.ReasoningEffort)
	if strings.EqualFold(effort, "auto") {
		effort = ""
	}
	return model, effort
}

func isLLMConfigReady(cfg domain.LLMConfig) bool {
	hasModel := strings.TrimSpace(cfg.Model) != "" || strings.TrimSpace(cfg.CachedModel) != ""
	hasEndpoint := strings.TrimSpace(cfg.BaseURL) != "" || strings.EqualFold(strings.TrimSpace(cfg.Provider), "omlx")
	return hasModel && hasEndpoint
}
