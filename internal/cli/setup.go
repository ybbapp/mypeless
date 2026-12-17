package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

var setupSID = regexp.MustCompile(`^[a-f0-9]{32}\.[a-f0-9]{32}$`)
var setupID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func setupSocket(sid string) string { return filepath.Join(runtimeDir(), sid[:32]+".sock") }

func randomID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func setupDescription(lang domain.Language, name string) string {
	descriptions := map[string][2]string{
		"setup doctor":    {"Check setup readiness", "检查配置状态"},
		"setup inventory": {"Inspect local models", "查看本机模型"},
		"setup plan":      {"Preview changes", "预览变更"},
		"setup submit":    {"Request review in Mypeless", "交给 Mypeless 审核"},
		"setup status":    {"Show task status", "查看配置进度"},
	}
	if lang == domain.LanguageChinese {
		return descriptions[name][1]
	}
	return descriptions[name][0]
}

func (c invocation) validSetup() bool {
	if !c.json || len(c.args) == 0 || !setupSID.MatchString(c.args[0]) || c.dryRun != (c.Name == "setup plan") {
		return false
	}
	switch c.Name {
	case "setup plan":
		if len(c.args) > len(proposalFields)+1 {
			return false
		}
		_, ok := proposalArgs(c.args[1:])
		return ok
	case "setup submit":
		return len(c.args) == 2 && setupID.MatchString(c.args[1])
	default:
		return len(c.args) == 1
	}
}

const setupTTL = 15 * time.Minute

// A coordinator belongs to one desktop socket. Snapshot is a pure in-memory
// read, including the revision used by the native executor for CAS.
type SetupCoordinator struct {
	mu        sync.Mutex
	instance  string
	now       func() time.Time
	snapshot  func() domain.SetupSnapshot
	inventory func(context.Context, settings) stt.LocalInventory
	state     domain.SetupState
	deadline  time.Time
	timer     *time.Timer
	window    time.Time
	calls     int
	plan      domain.SetupPlan
	values    domain.SetupValues
	listeners map[chan domain.SetupState]struct{}
}

var _ domain.SetupController = (*SetupCoordinator)(nil)

func NewSetupCoordinator(dbPath string, snapshot func() domain.SetupSnapshot) (*SetupCoordinator, error) {
	if snapshot == nil || dbPath == "" {
		return nil, domain.ErrInvalidConfig
	}
	path, err := endpoint(dbPath)
	if err != nil {
		return nil, err
	}
	return &SetupCoordinator{
		instance:  strings.TrimSuffix(filepath.Base(path), ".sock"),
		snapshot:  snapshot,
		now:       time.Now,
		inventory: stt.InspectLocalInventory,
		listeners: make(map[chan domain.SetupState]struct{}),
	}, nil
}

func (q *SetupCoordinator) SubscribeSetup(ctx context.Context) <-chan domain.SetupState {
	ch := make(chan domain.SetupState, 1)
	q.mu.Lock()
	q.listeners[ch] = struct{}{}
	ch <- q.state
	q.mu.Unlock()
	context.AfterFunc(ctx, func() { q.mu.Lock(); defer q.mu.Unlock(); delete(q.listeners, ch); close(ch) })
	return ch
}

func (q *SetupCoordinator) publish(phase, reason, next string) {
	q.state.Seq++
	q.state.Phase = phase
	q.state.ReasonKey = reason
	q.state.NextAction = next
	for ch := range q.listeners {
		select {
		case <-ch:
		default:
		}
		ch <- q.state
	}
}

func (q *SetupCoordinator) active() bool {
	return q.state.Phase == "applying" || q.state.Phase == "testing" || q.state.Phase == "restoring"
}

func (q *SetupCoordinator) discard(phase, reason, next string) {
	q.plan = domain.SetupPlan{}
	q.values = domain.SetupValues{}
	q.publish(phase, reason, next)
}

func (q *SetupCoordinator) expire() {
	if !q.active() && q.state.Phase != "expired" && !q.now().Before(q.deadline) {
		q.discard("expired", "expired", "return_to_app")
	}
}

func (q *SetupCoordinator) touch() {
	q.deadline = q.now().Add(setupTTL)
	if q.timer != nil {
		q.timer.Stop()
	}
	q.timer = time.AfterFunc(setupTTL, func() { q.mu.Lock(); defer q.mu.Unlock(); q.expire() })
}

func (q *SetupCoordinator) StartSession() (domain.SetupSession, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.active() {
		return domain.SetupSession{}, domain.ErrBusy
	}
	q.state = domain.SetupState{SessionID: q.instance + "." + randomID()}
	q.calls = 0
	q.touch()
	q.discard("waiting_agent", "", "connect")
	return domain.SetupSession{SessionID: q.state.SessionID, ExpiresAt: q.deadline}, nil
}

func (q *SetupCoordinator) Cancel(sid string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.SessionID == sid && !q.active() && q.state.SessionID != "" {
		q.discard("cancelled", "cancelled", "return_to_app")
	}
}

func (q *SetupCoordinator) checkRevision(rev uint64) bool {
	if q.plan.BaseRevision != rev {
		q.discard("stale", "revision_changed", "replan")
		return false
	}
	return true
}

func (q *SetupCoordinator) inReview() bool {
	switch q.state.Phase {
	case "waiting_user", "needs_key", "needs_model":
		return true
	}
	return false
}

// ReviewStep lets only the native card request a credential or model. A model
// installation invalidates the preview and requires a fresh inventory and plan.
func (q *SetupCoordinator) ReviewStep(sid, id, phase string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire()
	if sid != q.state.SessionID || id != q.plan.PlanID || !q.inReview() {
		return false
	}
	switch phase {
	case "needs_key":
		q.publish(phase, "", "enter_key_in_app")
	case "needs_model":
		q.publish(phase, "", "install_in_app")
	case "waiting_user":
		q.publish(phase, "", "review_in_app")
	case "replan":
		q.discard("stale", "resources_changed", "replan")
	default:
		return false
	}
	q.touch()
	return true
}

func (q *SetupCoordinator) Pending(sid, id string) (domain.SetupPlan, domain.SetupValues, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire()
	if q.state.SessionID != sid || !q.inReview() || q.plan.PlanID != id {
		return domain.SetupPlan{}, domain.SetupValues{}, false
	}
	p, v := q.plan, q.values
	p.Changes = slices.Clone(p.Changes)
	p.Dependencies = slices.Clone(p.Dependencies)
	p.Risks = slices.Clone(p.Risks)
	v.STT.Languages = slices.Clone(v.STT.Languages)
	return p, v, true
}

// Confirm is called only by the app, with its own lifecycle context. No socket
// command has access to the executor. Never hold the mutex across I/O.
func (q *SetupCoordinator) Confirm(ctx context.Context, sid, id string, executor domain.SetupExecutor) domain.SetupState {
	q.mu.Lock()
	q.expire()
	if executor == nil || ctx.Err() != nil || sid != q.state.SessionID || q.state.Phase != "waiting_user" ||
		id != q.plan.PlanID || !q.checkRevision(q.snapshot().Revision) {
		state := q.state
		q.mu.Unlock()
		return state
	}
	p, v := q.plan, q.values
	q.state.Tests = p.Tests
	q.publish("applying", "", "")
	q.mu.Unlock()
	rev, err := executor.Apply(ctx, p, v)
	q.mu.Lock()
	defer q.mu.Unlock()
	if err != nil {
		if errors.Is(err, domain.ErrBusy) {
			q.discard("stale", "revision_changed", "replan")
		} else {
			q.discard("failed", "save_failed", "return_to_app")
		}
		return q.state
	}
	q.publish("testing", "", "")
	rollback := domain.SetupKeep
	for _, service := range []string{"stt", "llm"} {
		if service == "llm" && p.Tests.LLM == "skipped" {
			break
		}
		q.mu.Unlock()
		testCtx, cancel := context.WithTimeout(ctx, timeout)
		err = executor.Test(testCtx, id, rev, service)
		cancel()
		q.mu.Lock()
		status := &q.state.Tests.STT
		if service == "llm" {
			status = &q.state.Tests.LLM
		}
		*status = "passed"
		if err != nil {
			*status = "failed"
			rollback = domain.SetupRestoreAll
			if service == "stt" {
				q.state.Tests.LLM = "skipped"
			} else if v.STT.Provider != domain.STTOMLX || v.LLM.Provider != "omlx" {
				rollback = domain.SetupRestoreLLM
			}
			q.publish("restoring", "test_failed", "")
			break
		}
		q.publish("testing", "", "")
	}
	q.mu.Unlock()
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	err = executor.Finish(cleanup, id, rev, rollback)
	stop()
	q.mu.Lock()
	switch {
	case err != nil:
		q.discard("conflict", "recovery_required", "return_to_app")
	case rollback == domain.SetupRestoreAll:
		q.discard("rolled_back", "stt_or_shared_failed", "return_to_app")
	case rollback == domain.SetupRestoreLLM:
		q.discard("partial", "llm_failed", "try_speech")
	default:
		q.discard("completed", "", "try_speech")
	}
	q.touch()
	return q.state
}

func (c invocation) executeSetup(ctx context.Context, d Desktop) output {
	q := d.Setup
	if q == nil {
		return c.fail("desktop_required")
	}
	if !c.validSetup() {
		return c.fail("usage")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.SessionID != c.args[0] {
		return c.fail("connection")
	}
	q.expire()
	if q.state.Phase == "expired" || q.state.Phase == "cancelled" {
		return c.result(q.state, "", &problem{Code: "expired", Message: c.t("error.connection")})
	}
	if q.now().Sub(q.window) >= time.Second {
		q.window = q.now()
		q.calls = 0
	}
	q.calls++
	if q.calls > 24 {
		return c.fail("busy")
	}
	q.touch()
	if q.state.Phase == "waiting_agent" {
		q.publish("checking", "", "plan")
	}
	switch c.Name {
	case "setup status":
		return c.result(q.state, "", nil)
	case "setup submit":
		if q.state.PlanID != c.args[1] {
			return c.result(map[string]string{"phase": "stale"}, "", nil)
		}
		if (q.state.Phase == "preview" || q.inReview()) && !q.checkRevision(q.snapshot().Revision) {
			return c.result(q.state, "", nil)
		}
		if q.state.Phase == "preview" {
			q.publish("waiting_user", "", "review_in_app")
		}
		return c.result(q.state, "", nil)
	case "setup plan":
		if !slices.Contains([]string{"checking", "preview", "stale"}, q.state.Phase) {
			return c.fail("busy")
		}
		base := q.snapshot()
		values, _ := proposalArgs(c.args[1:])
		next, ok := applyProposal(base, values)
		if !ok {
			return c.fail("usage")
		}
		q.plan = preview(base, next, values)
		q.values = domain.SetupValues{
			STT: next.STT, LLM: next.LLM,
			AutoPolish: next.AutoPolish, PolishMinChars: next.PolishMinChars,
			DefaultSceneID: next.DefaultSceneID,
		}
		q.values.STT.Languages = slices.Clone(next.STT.Languages)
		q.state.Tests = domain.SetupTests{}
		q.state.PlanID = q.plan.PlanID
		q.publish("preview", "", "submit")
		return c.result(q.plan, "", nil)
	default:
		s := q.snapshot().Settings
		state := q.state
		q.mu.Unlock()
		var data any
		if c.Name == "setup inventory" {
			inventory := q.inventory(ctx, s)
			if d.VerifiedOMLX != nil {
				if healthy, models, known := d.VerifiedOMLX(); known {
					inventory.MergeVerifiedModels(healthy, models)
				}
			}
			data = inventory
		} else {
			data = c.setupDoctor(ctx, d, s, state, q.instance)
		}
		q.mu.Lock()
		q.expire()
		if q.state.SessionID != state.SessionID || q.state.Phase == "expired" || q.state.Phase == "cancelled" {
			return c.fail("connection")
		}
		return c.result(data, "", nil)
	}
}

func (c invocation) setupDoctor(ctx context.Context, d Desktop, s settings, state domain.SetupState, instance string) any {
	r := report{invocation: c, Counts: map[string]int{}}
	r.providers(ctx, s, d)
	for i := range r.Checks {
		r.Checks[i].Next = nil
	}
	summary := map[string]any{}
	for _, key := range []string{"stt.provider", "stt.language", "stt.requireOnDevice", "stt.endpoint", "stt.omlxMode", "stt.model",
		"llm.provider", "llm.endpoint", "llm.model", "autoPolish"} {
		summary[key] = lookup(key).read(&s)
	}
	credentials := map[string]string{"stt": "unknown", "llm": "unknown"}
	for _, check := range r.Checks {
		service, credential := strings.CutSuffix(check.ID, ".credential")
		if !credential {
			continue
		}
		switch check.Code {
		case "key_present":
			credentials[service] = "present"
		case "missing_key":
			credentials[service] = "needs_key"
		case "key_unavailable":
			credentials[service] = "unavailable"
		case "optional_key":
			credentials[service] = "optional"
		}
	}
	return map[string]any{
		"version": domain.SetupVersion, "instance": instance, "state": state,
		"summary": summary, "checks": r.Checks, "credentials": credentials,
	}
}
