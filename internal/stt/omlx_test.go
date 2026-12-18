package stt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestOMLXTranscribeAndAutoKey(t *testing.T) {
	home := t.TempDir()
	omlxDir := filepath.Join(home, ".omlx")
	if err := os.MkdirAll(omlxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(omlxDir, ".api_key"), []byte("local-omlx-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotModel, gotPrompt, gotLang string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		gotModel = r.FormValue("model")
		gotPrompt = r.FormValue("prompt")
		gotLang = r.FormValue("language")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"测试 update progress 入库","language":"zh"}`))
	}))
	defer server.Close()
	writeSystemPort(t, home, server)

	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	engine.homeDir = func() (string, error) { return home, nil }

	// 1. Qwen3-ASR receives compact custom prompt (custom words prioritized over seeds) and auto-reads ~/.omlx/.api_key.
	res, err := engine.Transcribe(context.Background(), testAudio(), domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTOMLX,
			BaseURL:  server.URL + "/v1",
			Model:    "Qwen3-ASR-1.7B-4bit",
		},
		ContextualStrings: append([]string{"WDGT", "Antigravity", "CLI"}, seeds...),
	})
	if err != nil {
		t.Fatalf("Transcribe failed: %v", err)
	}
	if res.Text != "测试 update progress 入库" {
		t.Errorf("text = %q", res.Text)
	}
	if gotAuth != "Bearer local-omlx-secret" {
		t.Errorf("Authorization = %q, want Bearer local-omlx-secret", gotAuth)
	}
	if gotModel != "Qwen3-ASR-1.7B-4bit" {
		t.Errorf("model = %q", gotModel)
	}
	if !strings.Contains(gotPrompt, "WDGT") || !strings.Contains(gotPrompt, "Antigravity") || !strings.Contains(gotPrompt, "CLI") {
		t.Errorf("prompt missing custom terms: %q", gotPrompt)
	}
	if gotLang != "" {
		t.Errorf("expected empty language for auto CN-EN, got %q", gotLang)
	}

	// 2. SenseVoiceSmall does not support prompt biasing -> prompt must be omitted.
	gotPrompt = "stale"
	_, err = engine.Transcribe(context.Background(), testAudio(), domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTOMLX,
			BaseURL:  server.URL + "/v1",
			Model:    "SenseVoiceSmall",
			Language: "zh",
		},
		ContextualStrings: []string{"WDGT", "CLI"},
	})
	if err != nil {
		t.Fatalf("SenseVoice Transcribe failed: %v", err)
	}
	if gotPrompt != "" {
		t.Errorf("SenseVoiceSmall should not receive prompt, got %q", gotPrompt)
	}
	if gotLang != "zh" {
		t.Errorf("language = %q, want zh", gotLang)
	}
}

func writeSystemPort(t *testing.T, home string, server *httptest.Server) {
	t.Helper()
	dir := filepath.Join(home, ".omlx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"server":{"port":%d}}`, server.Listener.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestOMLXTestConnectionVerifiesModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"Qwen3-ASR-1.7B-4bit","model_type":"audio_stt"}]}`))
		case "/v1/audio/transcriptions":
			// 1s silence returns empty text -> ErrNoSpeech -> treated as healthy connection.
			_, _ = w.Write([]byte(`{"text":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	engine.homeDir = func() (string, error) { return t.TempDir(), nil }

	// Installed model succeeds
	if err := engine.TestConnection(context.Background(), domain.STTConfig{
		Provider: domain.STTOMLX,
		BaseURL:  server.URL + "/v1",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}); err != nil {
		t.Fatalf("expected installed model to succeed, got: %v", err)
	}

	// Missing model returns ErrInvalidConfig instead of false green light
	err := engine.TestConnection(context.Background(), domain.STTConfig{
		Provider: domain.STTOMLX,
		BaseURL:  server.URL + "/v1",
		Model:    "NonExistent-Model",
	})
	if !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("missing model err = %v, want ErrInvalidConfig", err)
	}
}

func TestOMLXManagerDetectAndDownload(t *testing.T) {
	var downloadedRepo string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"Qwen3.5-4B-MLX-4bit","model_type":"vlm"},
				{"id":"Qwen3-ASR-1.7B-4bit","model_type":"audio_stt"},
				{"id":"GLM-ASR-Nano-2512-8bit","model_type":"audio_stt"}
			]}`))
		case "/admin/api/hf/tasks":
			_, _ = w.Write([]byte(`{"tasks":[{"task_id":"t1","repo_id":"mlx-community/SenseVoiceSmall","status":"downloading","progress":42.5}]}`))
		case "/admin/api/hf/download":
			var body struct {
				RepoID string `json:"repo_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			downloadedRepo = body.RepoID
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	mgr := NewOMLXManager(nil, WithHTTPClient(server.Client()))
	home := t.TempDir()
	writeSystemPort(t, home, server)
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return "/Applications/oMLX.app" }

	st := mgr.Detect(context.Background(), server.URL+"/v1", "")
	if !st.Installed || !st.Running {
		t.Fatalf("expected installed+running, got %+v", st)
	}
	if len(st.STTModels) != 2 {
		t.Fatalf("STTModels = %v, want 2 audio_stt models", st.STTModels)
	}
	if len(st.Downloads) != 1 || st.Downloads[0].Progress != 42.5 {
		t.Fatalf("Downloads = %+v", st.Downloads)
	}
	if err := mgr.DownloadModel(context.Background(), server.URL+"/v1", "", "mlx-community/Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatalf("DownloadModel failed: %v", err)
	}
	if downloadedRepo != "mlx-community/Qwen3-ASR-0.6B-8bit" {
		t.Errorf("downloadedRepo = %q", downloadedRepo)
	}
}

func TestOMLXDetectRejectsNonOMLXHTMLServer(t *testing.T) {
	// Simulates another app (e.g. Casdoor SPA) occupying port 8000 and returning HTML 200 OK.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Casdoor</title></head><body></body></html>`))
	}))
	defer server.Close()

	mgr := NewOMLXManager(nil, WithHTTPClient(server.Client()))
	home := t.TempDir()
	writeSystemPort(t, home, server)
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return "" }

	st := mgr.Detect(context.Background(), server.URL+"/v1", "")
	if st.Running || st.Installed {
		t.Fatalf("HTML server must not be detected as running/installed oMLX: %+v", st)
	}
	if !st.PortConflict || !st.SystemOMLXPortConflict {
		t.Fatalf("expected PortConflict=true when another service answers on port: %+v", st)
	}
	if err := mgr.DownloadModel(context.Background(), server.URL+"/v1", "", "mlx-community/Qwen3-ASR-1.7B-4bit"); err == nil {
		t.Fatalf("expected DownloadModel to reject HTML 200 response from non-oMLX server")
	}
}

func TestOMLXFakeCLI(t *testing.T) {
	if os.Getenv("MYPELESS_TEST_CLI") != "yes" {
		return
	}
	args := os.Args[3:]
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "args"), []byte(strings.Join(args, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	flags := map[string]string{}
	for index := 2; index+1 < len(args); index += 2 {
		flags[args[index]] = args[index+1]
	}
	if info, err := os.Stat(flags["--model-dir"]); err != nil || !info.IsDir() {
		t.Fatal("model directory missing at launch", err)
	}
	t.Fatal(http.ListenAndServe("127.0.0.1:"+flags["--port"], http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+flags["--api-key"] {
			writer.WriteHeader(401)
			return
		}
		fmt.Fprint(writer, `{"data":[{"id":"speech","model_type":"audio_stt"}]}`)
	})))
}

func TestOMLXManaged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MYPELESS_TEST_CLI", "yes")
	t.Setenv("TEST_BINARY", os.Args[0])
	cli := filepath.Join(home, "omlx-cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexec \"$TEST_BINARY\" -test.run=^TestOMLXFakeCLI$ -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	mgr := NewOMLXManager(nil)
	mgr.detectInstall = func(string) string { return cli }
	defer mgr.Close()
	cfg := mgr.ManagedConfig()
	if cfg.Port < 18765 || len(cfg.APIKey) != 32 || cfg.ModelDir != filepath.Join(home, ".omlx/models") || !cfg.AutoStart || cfg.IdleTimeoutSeconds != 60 {
		t.Fatal("bad defaults")
	}
	// Keep the fallback port out of the ephemeral range. On macOS the
	// next outgoing connection can claim the port after freePort releases it.
	var busy net.Listener
	for port := cfg.Port; port < cfg.Port+100; port++ {
		if listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			busy = listener
			break
		}
	}
	if busy == nil {
		t.Fatal("could not reserve test port")
	}
	defer busy.Close()
	cfg.Port = busy.Addr().(*net.TCPAddr).Port
	cfg.HTTPProxy = "http://localhost:8080"
	cfg.HFEndpoint = "https://mirror.invalid"
	cfg.IdleTimeoutSeconds = 17
	if _, err := mgr.SaveManagedConfig(cfg); err != nil || mgr.ManagedConfig() != cfg {
		t.Fatal("save", err)
	}
	next, err := mgr.RegenerateManagedAPIKey()
	if err != nil || next.APIKey == cfg.APIKey {
		t.Fatal("rotate", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, err := mgr.StartManagedServer(ctx)
	if err != nil || started.Port == cfg.Port {
		logData, _ := os.ReadFile(mgr.ManagedLogPath())
		t.Fatal("start", err, string(logData))
	}
	raw, _ := os.ReadFile(filepath.Join(home, "args"))
	base := filepath.Join(home, "Library/Application Support/Mypeless/omlx")
	for _, pair := range []string{"serve\n--headless", "--base-path\n" + base, "--model-dir\n" + cfg.ModelDir, "--api-key\n" + next.APIKey, "--port\n" + fmt.Sprint(started.Port), "--hf-endpoint\n" + cfg.HFEndpoint, "--http-proxy\n" + cfg.HTTPProxy, "--https-proxy\n" + cfg.HTTPProxy} {
		if !strings.Contains(string(raw), pair) {
			t.Fatal("missing CLI argument", strings.Split(pair, "\n")[0])
		}
	}
	settings, _ := os.ReadFile(filepath.Join(base, "settings.json"))
	if !strings.Contains(string(settings), `"idle_timeout_seconds": 17`) {
		t.Fatal("idle timeout")
	}
	pid := mgr.managedPID()
	if pid <= 1 {
		t.Fatal("missing managed PID")
	}
	other := NewOMLXManager(nil)
	other.detectInstall = mgr.detectInstall
	if reused, err := other.StartManagedServer(ctx); err != nil || reused != started || other.managedPID() != pid {
		t.Fatal("reuse failed", err)
	}
	if _, err = mgr.RestartManagedServer(ctx); err != nil {
		t.Fatal(err)
	}
	if mgr.managedPID() == pid {
		t.Fatal("restart reused original PID")
	}
	if err = mgr.StopManagedServer(ctx); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", started.Port))
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	if _, err = os.Stat(mgr.pidPath()); !os.IsNotExist(err) {
		t.Fatal("stale PID file")
	}
	if err = writePrivateJSON(mgr.pidPath(), os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if mgr.managedPID() != 0 {
		t.Fatal("unrelated process accepted")
	}
	if _, err = os.Stat(filepath.Join(home, ".omlx/settings.json")); !os.IsNotExist(err) {
		t.Fatal("system settings touched")
	}
}

func TestOMLXRefusesAliasedSystemDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mgr := NewOMLXManager(nil)
	private := managedDir(home)
	system := filepath.Join(home, ".omlx")
	for _, dir := range []string{system, filepath.Dir(private)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(system, private); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RegenerateManagedAPIKey(); err == nil {
		t.Fatal("accepted aliased directory")
	}
	mgr.Close()
	if files, err := os.ReadDir(system); err != nil || len(files) != 0 {
		t.Fatal("system directory changed", err)
	}
}

func TestOMLXAdminAndImport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	system := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer external" {
			t.Error("wrong external key")
		}
		fmt.Fprint(writer, `{"data":[{"id":"other","owned_by":"omlx"}]}`)
	}))
	defer system.Close()
	writeSystemPort(t, home, system)
	if err := os.WriteFile(filepath.Join(home, ".omlx/.api_key"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr := NewOMLXManager(nil)
	ctx := t.Context()
	base, key, err := mgr.ImportSystemOMLX(ctx)
	if err != nil || base != system.URL+"/v1" || key != "external" {
		t.Fatal("import", err)
	}
	cfg := mgr.ManagedConfig()
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+cfg.APIKey {
			t.Error("wrong managed key")
		}
		if strings.HasPrefix(req.URL.Path, "/admin/api/") {
			if req.URL.Path == "/admin/api/hf/download" {
				if req.Header.Get("Content-Type") != "application/json" || req.ContentLength <= 0 {
					t.Error("missing download JSON")
				}
			} else if req.Header.Get("Content-Type") != "" || req.ContentLength != 0 {
				t.Errorf("unexpected body or Content-Type on %s", req.URL.Path)
			}
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/models":
			fmt.Fprint(writer, `{"data":[{"id":"speech","model_type":"audio_stt"}]}`)
		case "GET /admin/api/models":
			fmt.Fprint(writer, `{"models":[{"id":"speech","loaded":true}]}`)
		case "GET /admin/api/hf/models":
			fmt.Fprint(writer, `{"models":[{"name":"speech","size_bytes":123,"path":"/models/speech"}]}`)
		case "POST /admin/api/hf/download", "POST /admin/api/hf/cancel/job", "POST /admin/api/hf/retry/job", "DELETE /admin/api/hf/models/job", "POST /admin/api/models/job/unload":
			fmt.Fprint(writer, `{"success":true}`)
		case "POST /v1/audio/transcriptions":
			fmt.Fprint(writer, `{"text":""}`)
		default:
			writer.WriteHeader(403)
		}
	}))
	defer target.Close()
	cfg.Port = target.Listener.Addr().(*net.TCPAddr).Port
	if _, err = mgr.SaveManagedConfig(cfg); err != nil {
		t.Fatal(err)
	}
	status := mgr.Detect(ctx, target.URL, "")
	if !status.ManagedRunning || !status.SystemOMLXDetected || !status.SystemOMLXHasKey || len(status.STTModels) != 1 || !status.STTModels[0].Loaded || status.STTModels[0].SizeBytes != 123 || status.STTModels[0].Path == "" {
		t.Fatal("bad detection")
	}
	for _, action := range []func(context.Context, string, string, string) error{mgr.DownloadModel, mgr.CancelDownload, mgr.RetryDownload, mgr.DeleteModel, mgr.UnloadModel} {
		if err = action(ctx, target.URL, "", "job"); err != nil {
			t.Fatal(err)
		}
	}
	if err = NewOMLX(nil).TestConnection(ctx, domain.STTConfig{OMLXMode: "managed", Model: "speech"}); err != nil {
		t.Fatal(err)
	}
	engine := NewOMLX(testSecrets{"stt.omlx": "stored"})
	legacy, headers, err := engine.connection(ctx, domain.STTConfig{Provider: domain.STTOMLX})
	if err != nil || legacy.Port() != strconv.Itoa(cfg.Port) || headers.Get("Authorization") != "Bearer "+cfg.APIKey {
		t.Fatalf("legacy empty oMLX mode did not use managed server: %v %v", legacy, err)
	}
	for _, config := range []domain.STTConfig{{OMLXMode: "managed"}, {BaseURL: target.URL}} {
		_, headers, err := engine.connection(ctx, config)
		if err != nil || headers.Get("Authorization") != "Bearer "+cfg.APIKey {
			t.Error("external credential overrode managed key", err)
		}
	}
	_, headers, err = engine.connection(ctx, domain.STTConfig{OMLXMode: "external", BaseURL: system.URL})
	if err != nil || headers.Get("Authorization") != "Bearer stored" {
		t.Fatal("default keychain priority")
	}
	for _, endpoint := range []string{"http://localhost:1/v1", fmt.Sprintf("https://other.invalid:%d/v1", cfg.Port)} {
		_, headers, err = NewOMLX(nil).connection(ctx, domain.STTConfig{BaseURL: endpoint})
		if err != nil || headers.Get("Authorization") != "" {
			t.Fatal("local key leaked")
		}
	}
}

func TestOMLXInstallSystem(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("macOS installer")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	for name, script := range map[string]string{"hdiutil": `if [ "$1" = attach ]; then /bin/mkdir "$6/oMLX.app"; fi`, "ditto": `/bin/cp -R "$1" "$2"`} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/release" {
			fmt.Fprintf(writer, `{"assets":[{"name":"test.dmg","browser_download_url":"http://%s/file"}]}`, req.Host)
			return
		}
		fmt.Fprint(writer, "installer")
	}))
	defer server.Close()
	mgr := NewOMLXManager(nil, WithHTTPClient(server.Client()))
	mgr.releasesAPI = server.URL + "/release"
	mgr.macOSMajorFn = func() int { return 26 }
	mgr.detectInstall = func(string) string { return "" }
	mgr.systemApp = filepath.Join(home, "missing/oMLX.app")
	progress := false
	if err := mgr.InstallSystemOMLX(t.Context(), func(event OMLXProgress) {
		if strings.Contains(event.Detail, "MB/s") && strings.Contains(event.Detail, "100%") {
			progress = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Applications/oMLX.app")); err != nil || !progress {
		t.Fatal("installation or progress missing", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".omlx")); !os.IsNotExist(err) {
		t.Fatal("installer touched user data")
	}
}

func TestOMLXConnectionErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		code       int
		body, want string
	}{{200, "<html>", "not oMLX"}, {200, `{"object":"list","data":[{"id":"other","owned_by":"openai"}]}`, "not oMLX"}, {401, "{}", "API Key"}, {200, `{"data":[{"id":"speech","model_type":"audio_stt"}]}`, "HTTP 200, Content-Type: text/html"}} {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
			if req.Method == "POST" {
				writer.Header().Set("Content-Type", "text/html")
				fmt.Fprint(writer, "<html>")
				return
			}
			writer.WriteHeader(tc.code)
			fmt.Fprint(writer, tc.body)
		}))
		err := NewOMLX(nil).TestConnection(t.Context(), domain.STTConfig{BaseURL: server.URL, Model: "speech"})
		server.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %s, got %v", tc.want, err)
		}
	}
}

func TestMatchesManagedOMLXCommand(t *testing.T) {
	base := "/Users/test/Library/Application Support/Mypeless/omlx"
	beta := "/Users/test/Library/Application Support/Mypeless Beta/omlx"
	if !matchesManagedOMLXCommand("/bin/python3 -m omlx.cli serve --headless --base-path "+base+" --model-dir /Users/test/.omlx/models --port 18765", base) {
		t.Fatal("expected full CLI command to match")
	}
	if matchesManagedOMLXCommand("/bin/python3 -m omlx.cli serve --headless --base-path "+beta+" --model-dir /Users/test/.omlx/models --port 18766", base) {
		t.Fatal("beta CLI command must not match stable managed directory")
	}
	if matchesManagedOMLXCommand("omlx-server\n", base) {
		t.Fatal("bare setproctitle omlx-server must not match without verified metadata")
	}
	if matchesManagedOMLXCommand("/Applications/Safari.app/Contents/MacOS/Safari", base) {
		t.Fatal("unrelated process must not match")
	}
}

func TestOMLXErrorDetailAndMemoryGuard(t *testing.T) {
	if got := effectiveMemoryGuard(""); got != "aggressive" {
		t.Fatalf("default memory guard = %q, want aggressive", got)
	}
	if got := effectiveMemoryGuard("safe"); got != "safe" {
		t.Fatalf("explicit memory guard = %q, want safe", got)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"SenseVoiceSmall","model_type":"audio_stt"}]}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"Model 'SenseVoiceSmall' does not fit under memory ceiling"}}`))
	}))
	defer server.Close()
	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	engine.homeDir = func() (string, error) { return t.TempDir(), nil }
	err := engine.TestConnection(context.Background(), domain.STTConfig{BaseURL: server.URL + "/v1", Model: "SenseVoiceSmall"})
	if err == nil || !strings.Contains(err.Error(), "memory ceiling") {
		t.Fatalf("expected memory ceiling detail in error, got: %v", err)
	}
}

func TestSelectOMLXDMGAsset(t *testing.T) {
	assets := []githubReleaseAsset{
		{Name: "omlx-0.8.6-universal2.whl", BrowserDownloadURL: "https://example.invalid/whl"},
		{Name: "oMLX-0.8.6-macos15-sequoia.dmg", BrowserDownloadURL: "https://example.invalid/15.dmg"},
		{Name: "oMLX-0.8.6-macos26-27.dmg", BrowserDownloadURL: "https://example.invalid/26.dmg"},
	}
	a27, err := selectOMLXDMGAsset(assets, 27)
	if err != nil || a27.Name != "oMLX-0.8.6-macos26-27.dmg" {
		t.Fatalf("macOS 27 asset = %+v, err=%v", a27, err)
	}
	a15, err := selectOMLXDMGAsset(assets, 15)
	if err != nil || a15.Name != "oMLX-0.8.6-macos15-sequoia.dmg" {
		t.Fatalf("macOS 15 asset = %+v, err=%v", a15, err)
	}
}

func TestOMLXRecommendedAndPrompt(t *testing.T) {
	recs := OMLXRecommendedModels()
	if len(recs) != 3 {
		t.Fatalf("recommended count = %d, want 3", len(recs))
	}
	ids := []string{recs[0].ID, recs[1].ID, recs[2].ID}
	want := []string{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-0.6B-8bit", "SenseVoiceSmall"}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("recommended[%d] = %q, want %q", i, ids[i], want[i])
		}
	}
	zhPrompt := OMLXAISetupPrompt(domain.LanguageChinese, "Qwen3-ASR-1.7B-4bit", "mlx-community/Qwen3-ASR-1.7B-4bit")
	if !strings.Contains(zhPrompt, "jundot/omlx") || !strings.Contains(zhPrompt, "Qwen3-ASR-1.7B-4bit") {
		t.Errorf("unexpected zh AI setup prompt: %q", zhPrompt)
	}
}
