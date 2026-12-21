package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

func options(path string) Options {
	return Options{Version: "1.2.3", Language: domain.LanguageEnglish, DatabasePath: func() (string, error) { return path, nil }}
}

func runCLI(t *testing.T, opts Options, want int, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), opts, args, &stdout, &stderr)
	if code != want {
		t.Fatalf("%v: exit %d, want %d, stdout %s stderr %s", args, code, want, stdout.String(), stderr.String())
	}
	if slices.Contains(args, "--json") {
		var reply envelope
		if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil || reply.SchemaVersion != protocol || reply.OK != (want == 0) || (reply.Error == nil) != (want == 0) || reply.Version == "" || strings.Count(stdout.String(), "\n") != 1 || stderr.Len() > 0 {
			t.Fatalf("invalid JSON contract for %v: %s stderr=%s err=%v", args, stdout.String(), stderr.String(), err)
		}
	} else if code == 0 && stderr.Len() > 0 || stdout.Len() > 0 && stderr.Len() > 0 {
		t.Fatalf("unexpected streams: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, "%!") || strings.Contains(out, "cli.check.") || strings.Contains(out, "cli.error.") || strings.Contains(out, "cli.field.") || strings.Contains(out, "cli.command.") {
		t.Fatalf("bad translation: %s", out)
	}
	return strings.TrimSpace(out)
}
func mustContain(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Fatalf("missing %q in %s", p, s)
		}
	}
}
func noPrivateData(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, "PRIVATE") {
		t.Fatalf("personal data disclosed in %s", text)
	}
}
func newStore(t *testing.T, path string, s settings) *storage.SQLiteStore {
	t.Helper()
	db, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.SaveSettings(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return db
}
func readStore(t *testing.T, path string) settings {
	t.Helper()
	db, err := storage.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := db.LoadSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDiscoveryAndUsageWithoutStorage(t *testing.T) {
	opts := options("")
	opts.DatabasePath = func() (string, error) { t.Fatal("discovery touched storage"); return "", nil }
	for _, lang := range []domain.Language{"zh", "en"} {
		opts.Language = lang
		for _, flag := range []string{"-v", "--version", "version"} {
			if s := runCLI(t, opts, 0, flag); s != "Mypeless v1.2.3" {
				t.Fatal(s)
			}
			mustContain(t, runCLI(t, opts, 0, "--json", flag), `"command":"version"`)
		}
		mustContain(t, runCLI(t, opts, 0, "--help"), "doctor", "schema", "--dry-run")
		mustContain(t, runCLI(t, opts, 0, "config", "--help"), "hotkeys.ptt", "polishMinChars")
		mustContain(t, runCLI(t, opts, 0, "help", "permissions", "--json"), "permissions open", "input_monitoring")
		raw := runCLI(t, opts, 0, "schema", "--json")
		mustContain(t, raw, `"effect":"provider_request"`, `"writable":false`, `"min":-1`, `"max":200`, `"requiresDesktop":true`)
		for _, f := range fields {
			mustContain(t, raw, `"key":"`+f.Key+`"`)
		}
		for _, args := range [][]string{{"unknown"}, {"help", "PRIVATE"}, {"config", "get"}, {"config", "set"}, {"--dry-run", "doctor"}, {"doctor", "PRIVATE"}, {"schema", "--bad"}, {"test", "invalid"}, {"permissions", "open", "invalid"}, {"permissions", "open"}, {"devices", "--version"}, {"doctor", "--help", "extra"}, {"--json"}} {
			msg := runCLI(t, opts, 2, append(args, "--json")...)
			mustContain(t, msg, `"code":"usage"`)
			noPrivateData(t, msg)
		}
	}
}

func TestFirstLaunchAndPreviewDontCreateStorage(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "中文 空格 #20", "mypeless.db")
	opts := options(path)
	opts.Language = domain.LanguageChinese
	for _, args := range [][]string{{"status"}, {"config", "get", "language"}, {"config", "show"}, {"doctor"}, {"config", "set", "theme=light", "--dry-run"}, {"config", "reset", "language", "--dry-run"}} {
		mustContain(t, runCLI(t, opts, 0, append(args, "--json")...), `"source":"defaults"`)
	}
	if s := runCLI(t, opts, 0, "config", "get", "language"); s != "zh" {
		t.Fatal(s)
	}
	mustContain(t, runCLI(t, opts, 0, "doctor"), "本地数据库", "未连接")
	for _, args := range [][]string{{"permissions"}, {"devices"}, {"test", "stt"}, {"test", "llm"}, {"permissions", "open", "microphone"}} {
		mustContain(t, runCLI(t, opts, 1, append(args, "--json")...), "desktop_required")
	}
	for _, values := range [][]string{{"autoPolish=TRUE"}, {"theme=dark", "theme=light"}, {"theme=light", "polishMinChars=201"}, {"sync.enabled=false"}, {"llm.apiKey=PRIVATE"}, {"theme=PRIVATE"}, {"stt.model=nova-3"}, {"polishMinChars=-2"}, {"llm.model=gpt-4o"}, {"theme="}, {"agentCli.command=PRIVATE"}, {"stt.baseUrl=https://PRIVATE"}} {
		noPrivateData(t, runCLI(t, opts, 2, append([]string{"config", "set", "--json"}, values...)...))
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	mustContain(t, runCLI(t, opts, 0, "config", "set", "theme=dark", "hotkeys.ptt=control_double", "--json"), `"dryRun":false`)
	if s := readStore(t, path); s.Language != "zh" || s.Theme != "dark" || dictationPreset(&s) != "control_double" {
		t.Fatalf("unexpected settings %+v", s)
	}
}

func TestAtomicEditsAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "configuration.db")
	opts := options(path)
	s := domain.DefaultSettings()
	s.PolishInstructions = "PRIVATE"
	s.LLM = domain.LLMConfig{Provider: "custom", Model: "PRIVATE", CredentialKey: "llm.api_key", CachedModel: "PRIVATE", BaseURL: "https://PRIVATE"}
	s.STT = domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "https://PRIVATE/path", CredentialKey: "stt.openai", Model: "PRIVATE"}
	s.Hotkeys.Bindings = append(s.Hotkeys.Bindings, domain.HotkeyBinding{Mode: domain.HotkeyTranslate, Modifiers: []domain.HotkeyModifier{domain.ModifierControl}, DoubleTap: true})
	db := newStore(t, path, s)
	if err := db.Join(t.Context(), "test-vault"); err != nil {
		t.Fatal(err)
	}
	before, err := db.SyncInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"config", "set", "theme=light", "hotkeys.ptt=control_double"}, {"config", "set", "stt.provider=deepgram", "stt.model=whisper-1"}, {"config", "reset", "theme", "sync.enabled"}, {"config", "reset", "theme=dark"}, {"config", "set", "theme=light", "polishMinChars=9999999999999999999999"}} {
		runCLI(t, opts, 2, append(args, "--json")...)
	}
	args := []string{"config", "set", "--json", "stt.model=nova-2", "stt.provider=deepgram", "llm.provider=ollama", "theme=dark", "polishMinChars=-1"}
	preview := runCLI(t, opts, 0, append(args, "--dry-run")...)
	noPrivateData(t, preview)
	mustContain(t, preview, "nova-2", "ollama", "llm.cachedModelAvailable", `"dryRun":true`)
	after, err := db.SyncInfo(t.Context())
	if err != nil || after != before || !reflect.DeepEqual(readStore(t, path), s) {
		t.Fatal("preview or invalid edit wrote to storage", err)
	}
	result := runCLI(t, opts, 0, args...)
	noPrivateData(t, result)
	if strings.Replace(preview, `"dryRun":true`, `"dryRun":false`, 1) != result {
		t.Fatal("preview differed from applied edit", result)
	}
	got := readStore(t, path)
	if got.STT.Provider != "deepgram" || got.STT.Model != "nova-2" || got.STT.BaseURL != "" || got.STT.CredentialKey != "stt.deepgram" || got.LLM.CredentialKey != "" || got.LLM.CachedModel != "" || got.PolishInstructions != "PRIVATE" || got.PolishMinChars != -1 || got.Theme != "dark" || !reflect.DeepEqual(got.Hotkeys, s.Hotkeys) {
		t.Fatalf("unexpected settings %+v", got)
	}
	later, err := db.SyncInfo(t.Context())
	if err != nil || later.Seq <= before.Seq {
		t.Fatal("sync change not enqueued", err)
	}
	mustContain(t, runCLI(t, opts, 0, args...), `"changes":[]`)
	runCLI(t, opts, 0, "config", "reset", "theme", "polishMinChars")
	if got = readStore(t, path); got.Theme != domain.ThemeSystem || got.PolishMinChars != domain.DefaultPolishMinChars || got.STT.Provider != domain.STTDeepgram {
		t.Fatal(got)
	}
	runCLI(t, opts, 0, "config", "set", "theme", "light")
	if got := runCLI(t, opts, 0, "config", "get", "theme"); got != "light" {
		t.Fatal(got)
	}
}

func TestSavedSettingsAreRedacted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PRIVATE.db")
	opts := options(path)
	s := domain.DefaultSettings()
	s.AudioDeviceID = "PRIVATE-device"
	s.AgentCLI = domain.AgentCLIConfig{Provider: "PRIVATE", Command: "PRIVATE", ExtraArgs: "PRIVATE", PricingSourceURL: "https://PRIVATE"}
	s.PolishInstructions = "PRIVATE"
	s.ProfileMaintenance.LastRunSummary = "PRIVATE"
	s.STT = domain.STTConfig{Provider: domain.STTOpenAI, CredentialKey: "PRIVATE", BaseURL: "https://user:PRIVATE@secret.test/?token=PRIVATE", Model: "PRIVATE", Language: "PRIVATE"}
	s.LLM = domain.LLMConfig{Provider: "PRIVATE", CredentialKey: "PRIVATE", BaseURL: "https://PRIVATE/path", Model: "PRIVATE", CachedModel: "PRIVATE"}
	s.Hotkeys.Bindings[0].Key = "PRIVATE"
	db := newStore(t, path, s)
	if _, err := db.CreateHistory(t.Context(), domain.HistoryEntry{RawText: "PRIVATE", ProcessedText: "PRIVATE"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"doctor"}, {"config", "show"}, {"status"}, {"config", "get", "llm.provider"}, {"config", "set", "llm.provider=openai", "stt.provider=deepgram", "--dry-run"}} {
		exit := 0
		if args[0] == "doctor" {
			exit = 1
		}
		noPrivateData(t, runCLI(t, opts, exit, args...))
		raw := runCLI(t, opts, exit, append(args, "--json")...)
		noPrivateData(t, raw)
		if exit == 1 {
			mustContain(t, raw, "hotkeys_invalid", "invalid_endpoint", "checks_failed", "custom_slot")
		}
	}
	for _, key := range []string{"stt.credentialKey", "llm.baseUrl", "polishInstructions", "agentCli.extraArgs", "PRIVATE"} {
		noPrivateData(t, runCLI(t, opts, 2, "config", "get", key, "--json"))
	}
}

func TestOfflineFailureAndSchemaGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PRIVATE.db")
	opts := options(path)
	if err := os.WriteFile(path, []byte("PRIVATE invalid data"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"config", "set", "theme=dark"}, {"doctor"}, {"config", "show"}} {
		res := runCLI(t, opts, 1, append(args, "--json")...)
		noPrivateData(t, res)
		mustContain(t, res, `"code":"database"`)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "PRIVATE invalid data" {
		t.Fatal("invalid database overwritten", err)
	}
	path = filepath.Join(t.TempDir(), "test.db")
	opts = options(path)
	db := newStore(t, path, domain.DefaultSettings())
	_ = db.Close()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.Exec("INSERT INTO schema_migrations VALUES(999,1)"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, runCLI(t, opts, 1, "config", "set", "theme=dark", "--json"), "schema_mismatch")
	if readStore(t, path).Theme != domain.ThemeSystem {
		t.Fatal("incompatible database changed")
	}
	if _, err = conn.Exec("DELETE FROM schema_migrations WHERE version=999; UPDATE settings SET data='invalid PRIVATE'"); err != nil {
		t.Fatal(err)
	}
	noPrivateData(t, runCLI(t, opts, 1, "config", "set", "theme=light", "--json"))
	opts.DatabasePath = func() (string, error) { return "", errors.New("PRIVATE") }
	noPrivateData(t, runCLI(t, opts, 1, "doctor", "--json"))
}

func TestReadOnlyStoreAndLostUpdateGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "read only.db")
	old := domain.DefaultSettings()
	db := newStore(t, path, old)
	ro, err := storage.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	next := old
	next.Theme = domain.ThemeLight
	if ro.SaveSettings(t.Context(), next) == nil {
		t.Fatal("read-only handle saved a change")
	}
	if err = db.SaveSettings(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if err = storage.SaveOfflineSettings(context.Background(), path, old, old); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("stale write accepted, err %v", err)
	}
	if readStore(t, path).Theme != domain.ThemeLight {
		t.Fatal("another writer's settings were lost")
	}
}

func TestSpeechPresetsAndMismatchDiagnosis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.db")
	opts := options(path)
	s := domain.DefaultSettings()
	setSpeechProvider(&s, string(domain.STTDeepgram))
	s.STT.Model = "whisper-1" // Deliberately mismatched provider and model.
	s.Hotkeys.Bindings = nil
	newStore(t, path, s)
	mustContain(t, runCLI(t, opts, 1, "doctor", "--json"), "model_mismatch", "hotkeys_invalid")
	runCLI(t, opts, 0, "config", "reset", "stt.model", "hotkeys.ptt")
	for _, p := range strings.Fields(speechProviders) {
		runCLI(t, opts, 0, "config", "set", "stt.provider="+p, "language=zh")
		got := readStore(t, path)
		if string(got.STT.Provider) != p || got.STT.Model != domain.DefaultSTTModel(got.STT.Provider) || got.STT.BaseURL != "" {
			t.Fatalf("preset %s: %+v", p, got.STT)
		}
		if p == "apple_speech" && (got.STT.CredentialKey != "" || got.STT.Language != "zh-CN" || !got.STT.RequireOnDevice) {
			t.Fatal(got.STT)
		}
		if p != "apple_speech" && p != "sglang_omni" && got.STT.CredentialKey != "stt."+p {
			t.Fatal(got.STT)
		}
		for _, m := range domain.STTModelPresets(got.STT.Provider) {
			runCLI(t, opts, 0, "config", "set", "stt.model="+m, "--dry-run", "--json")
		}
	}
	mustContain(t, runCLI(t, opts, 0, "schema", "--json"), "valuesByProvider")
}
