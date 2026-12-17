//go:build darwin || linux || freebsd

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestSetupBridge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PRIVATE.db")
	opts := options("")
	opts.DatabasePath = func() (string, error) { t.Fatal("setup used default DB"); return "", nil }
	s := domain.DefaultSettings()
	s.LLM = domain.LLMConfig{Provider: "custom", CredentialKey: "PRIVATE", BaseURL: "https://example.org/v1", CachedModel: "PRIVATE"}
	s.AgentCLI.Command = "PRIVATE"
	s.STT.CredentialKey = "PRIVATE"
	var revision atomic.Uint64
	revision.Store(12)
	q, err := NewSetupCoordinator(path, func() domain.SetupSnapshot { return domain.SetupSnapshot{Settings: s, Revision: revision.Load()} })
	if err != nil {
		t.Fatal(err)
	}
	q.inventory = func(context.Context, settings) stt.LocalInventory { return stt.LocalInventory{Architecture: "fake"} }
	var elapsed atomic.Int64
	q.now = func() time.Time { return time.Unix(elapsed.Load(), 0) }
	session, _ := q.StartSession()
	sid := session.SessionID
	mustContain(t, runCLI(t, opts, 0, "schema", "--json"), `"setup":`, `"key":"stt.baseURL"`, `"nativeReviewRequired":true`)
	call := func(code int, action string, args ...string) string {
		t.Helper()
		out := runCLI(t, opts, code, append([]string{"setup", action, sid, "--json"}, args...)...)
		noPrivateData(t, out)
		return out
	}
	mustContain(t, call(1, "status"), "desktop_required")
	srv, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ctrl := &testDesktop{}
	srv.Serve(t.Context(), Desktop{Setup: q, Controller: ctrl, Version: "1.0"})
	mustContain(t, call(0, "doctor"), "custom_slot", "checking")
	mustContain(t, call(0, "inventory"), "fake")
	plan := func() string {
		raw := call(0, "plan", "--dry-run", "llm.model=foo:8b", "llm.baseURL=https://EXAMPLE.com:443/v1/", "llm.provider=custom", "stt.languages=en,zh")
		mustContain(t, raw, `"baseRevision":12`, `"implicit":true`, "llm_key", "remote_text")
		var result struct{ Data domain.SetupPlan }
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data.PlanID
	}
	first := plan()
	id := plan()
	mustContain(t, call(0, "submit", first), "stale")
	a := call(0, "submit", id)
	if a != call(0, "submit", id) {
		t.Fatal("duplicate submit")
	}
	mustContain(t, a, "waiting_user")
	p, v, ok := q.Pending(sid, id)
	if !ok || v.LLM.CredentialKey != "" || v.LLM.CachedModel != "" || v.LLM.BaseURL != "https://example.com/v1" {
		t.Fatal(v)
	}
	p.Changes[0].Key = "modified"
	v.STT.Languages[0] = "modified"
	p, v, _ = q.Pending(sid, id)
	if p.Changes[0].Key == "modified" || v.STT.Languages[0] != "en" {
		t.Fatal("mutable plan")
	}
	mustContain(t, call(0, "status"), "waiting_user")
	if !q.ReviewStep(sid, id, "needs_key") || q.ReviewStep(sid, id, "approved") {
		t.Fatal("review transition")
	}
	mustContain(t, call(0, "status"), "enter_key_in_app")
	if !q.ReviewStep(sid, id, "waiting_user") {
		t.Fatal("review reset")
	}
	revision.Add(1)
	if state := q.Confirm(t.Context(), sid, id, &fakeSetup{}); state.Phase != "stale" {
		t.Fatal(state)
	}
	revision.Store(12)
	id = plan()
	revision.Add(1)
	mustContain(t, call(0, "submit", id), "stale")
	elapsed.Store(900)
	mustContain(t, call(1, "submit", id), "expired")
	mustContain(t, call(1, "status"), "expired")
	sid = sid[:33] + randomID()
	call(1, "doctor")
	sid = "bad"
	call(2, "inventory")
	if ctrl.keyCalls.Load() != 0 || ctrl.testCalls.Load() != 0 {
		t.Fatal("unexpected provider or secret access")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("setup created DB")
	}
}

func TestSetupBoundaries(t *testing.T) {
	sid := randomID() + "." + randomID()
	opts := options("")
	for _, k := range strings.Fields("stt.credentialKey llm.credentialKey secret key permissions approval onboardingComplete autoInject agentCli.command sync.enabled history.enabled costSafety stt.endpoint stt.candidateCount useSelectedText") {
		noPrivateData(t, runCLI(t, opts, 2, "setup", "plan", sid, "--json", "--dry-run", k+"=PRIVATE"))
	}
	for _, addr := range []string{"http://example.org", "https://user@example.org", "https://example.org?PRIVATE", "https://example.org#PRIVATE", "https://example.org/../v1", "https://example.org/%2e%2e", "https://169.254.169.254", "https://192.168.1.1", "https://[fe80::1]", "https://example.org:65536", "https://metadata.google.internal", "http://127.0.0.1:0", "https://example.org/PRIVATE"} {
		if _, ok := setupURL(addr); ok {
			t.Errorf("allowed %q", addr)
		}
	}
	for _, addr := range []string{"http://127.0.0.1:1234/v1", "http://[::1]:11434/v1", "https://api.example.org/v1"} {
		if _, ok := setupURL(addr); !ok {
			t.Error(addr)
		}
	}
	for _, args := range [][]string{{"llm.model=../bad"}, {"llm.model=x\nbad"}, {"stt.model=bad\x00"}, {"stt.language=en", "stt.language=zh"}, {"stt.languages=zh,zh"}, {"stt.model=" + strings.Repeat("x", 513)}} {
		if _, ok := proposalArgs(args); ok {
			t.Error(args)
		}
	}
	for _, args := range [][]string{{"approve", sid}, {"apply", sid}, {"plan", sid, "llm.provider=none"}, {"submit", sid, randomID(), "--approve"}} {
		runCLI(t, opts, 2, append([]string{"setup", "--json"}, args...)...)
	}
	base := domain.SetupSnapshot{Settings: domain.DefaultSettings(), ModelCapabilities: map[string]string{"speech": "stt", "chat": "llm"}}
	for _, args := range []string{"stt.provider=omlx stt.model=chat", "llm.provider=ollama llm.model=speech", "stt.omlxMode=external stt.provider=omlx", "stt.provider=apple_speech stt.baseURL=https://example.com", "llm.provider=custom", "llm.provider=none autoPolish=true", "defaultSceneID=missing", "stt.provider=deepgram stt.model=whisper-1"} {
		values, ok := proposalArgs(strings.Fields(args))
		if !ok {
			t.Fatal(args)
		}
		if _, valid := applyProposal(base, values); valid {
			t.Error(args)
		}
	}
}

type fakeSetup struct {
	fail     string
	rollback domain.SetupRollback
	calls    int
}

func (f *fakeSetup) Apply(ctx context.Context, p domain.SetupPlan, v domain.SetupValues) (uint64, error) {
	if f.fail == "cas" {
		return 0, domain.ErrBusy
	}
	return p.BaseRevision + 1, nil
}

func (f *fakeSetup) Test(ctx context.Context, id string, rev uint64, service string) error {
	f.calls++
	if f.fail == service {
		return errors.New("PRIVATE")
	}
	return nil
}

func (f *fakeSetup) Finish(ctx context.Context, id string, rev uint64, rollback domain.SetupRollback) error {
	f.rollback = rollback
	if f.fail == "finish" {
		return domain.ErrBusy
	}
	return nil
}

func TestSetupNativeOnly(t *testing.T) {
	for _, tc := range []struct {
		fail, phase string
		rollback    domain.SetupRollback
		calls       int
	}{{"cas", "stale", "", 0}, {"stt", "rolled_back", domain.SetupRestoreAll, 1}, {"llm", "partial", domain.SetupRestoreLLM, 2}, {"", "completed", domain.SetupKeep, 2}, {"finish", "conflict", domain.SetupKeep, 2}} {
		q, _ := NewSetupCoordinator("app.db", func() domain.SetupSnapshot { return domain.SetupSnapshot{Settings: domain.DefaultSettings()} })
		session, _ := q.StartSession()
		sid := session.SessionID
		ch := q.SubscribeSetup(t.Context())
		d := Desktop{Setup: q}
		c, _ := parse([]string{"setup", "plan", sid, "--json", "--dry-run", "llm.provider=ollama"}, "en", "1")
		if out := c.execute(t.Context(), d, ""); out.Exit != 0 {
			t.Fatal(out)
		}
		id := q.plan.PlanID
		c, _ = parse([]string{"setup", "submit", sid, id, "--json"}, "en", "1")
		c.execute(t.Context(), d, "")
		f := &fakeSetup{fail: tc.fail}
		state := q.Confirm(t.Context(), sid, id, f)
		q.Confirm(t.Context(), sid, id, f)
		if state.Phase != tc.phase || f.rollback != tc.rollback || f.calls != tc.calls || <-ch != state {
			t.Fatal(state, f)
		}
		noPrivateData(t, c.execute(t.Context(), d, "").Body)
	}
}

func TestSetupWireRequest(t *testing.T) {
	for _, raw := range []string{
		`{"protocol":1,"args":[],"args":["setup"]}`,
		`{"protocol":1,"args":[],"approval":true}`,
		`{"protocol":1,"args":[],"setupVersion":2,"setupVersion":1}`,
		`{"protocol":1,"args":["` + strings.Repeat("x", 32<<10) + `"]}`,
	} {
		if readRequest(strings.NewReader(raw), &request{}) {
			t.Fatal("invalid request accepted")
		}
	}
}

func TestSetupRoutesAndImplicitChanges(t *testing.T) {
	s := domain.DefaultSettings()
	s.STT = domain.STTConfig{Provider: domain.STTOMLX, BaseURL: "http://127.0.0.1:7777/v1", CredentialKey: "PRIVATE", Model: "PRIVATE"}
	s.LLM = domain.LLMConfig{Provider: "omlx", BaseURL: s.STT.BaseURL, CredentialKey: "PRIVATE", CachedModel: "PRIVATE"}
	s.AutoPolish = true
	base := domain.SetupSnapshot{Settings: s, SceneIDs: []string{"polish", "email"}, ModelCapabilities: map[string]string{"speech": "stt", "chat": "llm"}}
	for _, args := range []string{
		"stt.provider=apple_speech llm.provider=none",
		"stt.model=speech stt.omlxMode=managed llm.provider=none",
		"stt.model=speech llm.model=chat defaultSceneID=email",
		"stt.region=ap-southeast-1 stt.provider=aliyun llm.provider=none",
		"stt.requireOnDevice=false stt.provider=apple_speech llm.provider=none",
	} {
		values, valid := proposalArgs(strings.Fields(args))
		next, ok := applyProposal(base, values)
		if !valid || !ok {
			t.Fatal(args)
		}
		if next.LLM.Provider == "" && (next.AutoPolish || next.LLM.CredentialKey != "" || next.STT.CredentialKey != "" || next.STT.BaseURL != "") {
			t.Fatal("old route retained")
		}
		plan := preview(base, next, values)
		raw, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		noPrivateData(t, string(raw))
		if values["stt.requireOnDevice"] == "false" {
			mustContain(t, string(raw), "confirm_apple_network")
		}
	}
}
