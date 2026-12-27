package unattended

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockCall struct {
	name string
	args []string
}

type mockRunner struct {
	calls []mockCall
	fn    func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func (r *mockRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cp := make([]string, len(args))
	copy(cp, args)
	r.calls = append(r.calls, mockCall{name: name, args: cp})
	if r.fn != nil {
		return r.fn(ctx, name, args...)
	}
	return nil, nil
}

func parsePlistXML(t *testing.T, data []byte) map[string]any {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var (
		root      map[string]any
		dictStack []map[string]any
		keyStack  []string
		inKey     bool
		inString  bool
		inArray   bool
		arrVals   []string
		arrKey    string
		buf       strings.Builder
	)
	assign := func(val any) {
		if len(dictStack) == 0 || len(keyStack) == 0 {
			return
		}
		k := keyStack[len(keyStack)-1]
		keyStack = keyStack[:len(keyStack)-1]
		dictStack[len(dictStack)-1][k] = val
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("invalid XML plist: %v\n%s", err, string(data))
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "dict":
				d := make(map[string]any)
				if root == nil {
					root = d
				} else {
					assign(d)
				}
				dictStack = append(dictStack, d)
			case "key":
				inKey = true
				buf.Reset()
			case "string":
				inString = true
				buf.Reset()
			case "array":
				inArray = true
				arrVals = nil
				if len(keyStack) > 0 {
					arrKey = keyStack[len(keyStack)-1]
					keyStack = keyStack[:len(keyStack)-1]
				}
			case "true":
				assign(true)
			case "false":
				assign(false)
			}
		case xml.CharData:
			if inKey || inString {
				buf.Write(el)
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "key":
				if inKey {
					keyStack = append(keyStack, buf.String())
					inKey = false
				}
			case "string":
				if inString {
					s := buf.String()
					if inArray {
						arrVals = append(arrVals, s)
					} else {
						assign(s)
					}
					inString = false
				}
			case "array":
				if inArray && len(dictStack) > 0 {
					dictStack[len(dictStack)-1][arrKey] = arrVals
					inArray = false
				}
			case "dict":
				dictStack = dictStack[:len(dictStack)-1]
			}
		}
	}
	if root == nil {
		t.Fatalf("empty plist dict:\n%s", string(data))
	}
	return root
}

func TestDaemonAndAgentPlists(t *testing.T) {
	cfg := Config{
		BundleID:         "dev.ybbapp.mypeless.beta",
		DataDirName:      "Mypeless Beta",
		LaunchDaemonsDir: "/Library/LaunchDaemons",
		LaunchAgentsDir:  "/Library/LaunchAgents",
		SharedDir:        "/Library/Application Support/Mypeless Beta/unattended",
	}
	// Path with spaces and XML metacharacters to verify strict XML escaping.
	specialBin := `/Applications/My & <Special> "App's".app/Contents/MacOS/Mypeless`

	daemonXML, err := cfg.DaemonPlist(specialBin)
	if err != nil {
		t.Fatalf("DaemonPlist: %v", err)
	}
	daemonDict := parsePlistXML(t, daemonXML)
	if got := daemonDict["Label"]; got != "dev.ybbapp.mypeless.beta.unattended.daemon" {
		t.Fatalf("daemon Label = %v", got)
	}
	if got := daemonDict["RunAtLoad"]; got != true {
		t.Fatalf("daemon RunAtLoad = %v", got)
	}
	if got := daemonDict["KeepAlive"]; got != true {
		t.Fatalf("daemon KeepAlive = %v", got)
	}
	args, _ := daemonDict["ProgramArguments"].([]string)
	if len(args) != 2 || args[0] != specialBin || args[1] != FlagDaemon {
		t.Fatalf("daemon ProgramArguments = %#v", args)
	}
	if parsed := ParseProgramBinary(daemonXML); parsed != specialBin {
		t.Fatalf("ParseProgramBinary(daemon) = %q, want %q", parsed, specialBin)
	}

	agentXML, err := cfg.AgentPlist(specialBin)
	if err != nil {
		t.Fatalf("AgentPlist: %v", err)
	}
	agentDict := parsePlistXML(t, agentXML)
	if got := agentDict["Label"]; got != "dev.ybbapp.mypeless.beta.unattended.agent" {
		t.Fatalf("agent Label = %v", got)
	}
	if got := agentDict["ProcessType"]; got != "Interactive" {
		t.Fatalf("agent ProcessType = %v", got)
	}
	if got := agentDict["RunAtLoad"]; got != true {
		t.Fatalf("agent RunAtLoad = %v", got)
	}
	sessions, _ := agentDict["LimitLoadToSessionType"].([]string)
	if len(sessions) != 2 || sessions[0] != "LoginWindow" || sessions[1] != "Aqua" {
		t.Fatalf("agent LimitLoadToSessionType = %#v", sessions)
	}
	keepAlive, _ := agentDict["KeepAlive"].(map[string]any)
	if keepAlive == nil || keepAlive["SuccessfulExit"] != false {
		t.Fatalf("agent KeepAlive = %#v", agentDict["KeepAlive"])
	}
	agentArgs, _ := agentDict["ProgramArguments"].([]string)
	if len(agentArgs) != 2 || agentArgs[0] != specialBin || agentArgs[1] != FlagAgent {
		t.Fatalf("agent ProgramArguments = %#v", agentArgs)
	}
	if parsed := ParseProgramBinary(agentXML); parsed != specialBin {
		t.Fatalf("ParseProgramBinary(agent) = %q, want %q", parsed, specialBin)
	}

	// Verify raw XML escaped metacharacters.
	if !strings.Contains(string(agentXML), "&amp;") || !strings.Contains(string(agentXML), "&lt;Special&gt;") {
		t.Fatalf("expected XML-escaped characters in plist:\n%s", string(agentXML))
	}

	// Ensure stable vs beta labels differ.
	stable := Config{BundleID: "dev.ybbapp.mypeless"}
	if stable.DaemonLabel() == cfg.DaemonLabel() || stable.AgentLabel() == cfg.AgentLabel() {
		t.Fatalf("expected distinct labels for stable vs beta")
	}
}

func TestValidateBinaryPath(t *testing.T) {
	invalid := []string{"", "   ", "relative/path", "/", "/Applications/App\nEvil", "/Applications/App\x00Evil"}
	for _, p := range invalid {
		if _, err := ValidateBinaryPath(p); !errors.Is(err, ErrInvalidBinary) {
			t.Fatalf("ValidateBinaryPath(%q) err = %v, want ErrInvalidBinary", p, err)
		}
	}
	got, err := ValidateBinaryPath("/Applications/Mypeless.app/Contents/MacOS/../MacOS/Mypeless")
	if err != nil || got != "/Applications/Mypeless.app/Contents/MacOS/Mypeless" {
		t.Fatalf("ValidateBinaryPath clean = %q, %v", got, err)
	}
}

func TestBuildScriptsAndOsascriptEscaping(t *testing.T) {
	cfg := Config{
		BundleID:         "dev.ybbapp.mypeless",
		DataDirName:      "Mypeless",
		LaunchDaemonsDir: "/tmp/test-daemons",
		LaunchAgentsDir:  "/tmp/test-agents",
		SharedDir:        "/tmp/test-shared",
	}
	bin := `/Applications/Bob's "Mypeless".app/Contents/MacOS/Mypeless`
	installScript, err := cfg.BuildInstallScript(bin)
	if err != nil {
		t.Fatalf("BuildInstallScript: %v", err)
	}
	for _, want := range []string{
		"chown root:wheel",
		"chmod 0644",
		"install -d -o root -g staff -m 1770",
		"launchctl bootout 'system/dev.ybbapp.mypeless.unattended.daemon'",
		"launchctl bootstrap system '/tmp/test-daemons/dev.ybbapp.mypeless.unattended.daemon.plist'",
		"/usr/bin/base64 -d",
	} {
		if !strings.Contains(installScript, want) {
			t.Fatalf("install script missing %q:\n%s", want, installScript)
		}
	}
	// Verify base64 payloads decode cleanly back to plists containing the original path.
	daemonPlist, _ := cfg.DaemonPlist(bin)
	if !strings.Contains(installScript, base64.StdEncoding.EncodeToString(daemonPlist)) {
		t.Fatalf("install script missing base64 daemon plist")
	}

	uninstallScript, err := cfg.BuildUninstallScript()
	if err != nil {
		t.Fatalf("BuildUninstallScript: %v", err)
	}
	for _, want := range []string{
		"launchctl bootout 'system/dev.ybbapp.mypeless.unattended.daemon'",
		cfg.DaemonPlistPath(),
		cfg.AgentPlistPath(),
		cfg.SharedLeasePath(),
		cfg.SharedApprovedDevicesPath(),
		cfg.SharedAgentStatePath(),
		cfg.SharedDaemonStatePath(),
	} {
		if !strings.Contains(uninstallScript, want) {
			t.Fatalf("uninstall script missing %q:\n%s", want, uninstallScript)
		}
	}

	wrapped := WrapOsascript(`echo "a\b"`)
	wantWrapped := `do shell script "echo \"a\\b\"" with administrator privileges`
	if wrapped != wantWrapped {
		t.Fatalf("WrapOsascript = %q, want %q", wrapped, wantWrapped)
	}
}

func TestManagerStatus(t *testing.T) {
	cfg := Config{
		BundleID:         "dev.ybbapp.mypeless",
		DataDirName:      "Mypeless",
		LaunchDaemonsDir: "/Library/LaunchDaemons",
		LaunchAgentsDir:  "/Library/LaunchAgents",
		SharedDir:        "/Library/Application Support/Mypeless/unattended",
	}
	curBin := "/Applications/Mypeless.app/Contents/MacOS/Mypeless"
	oldBin := "/Users/example/Downloads/Mypeless.app/Contents/MacOS/Mypeless"

	daemonCur, _ := cfg.DaemonPlist(curBin)
	agentCur, _ := cfg.AgentPlist(curBin)
	daemonOld, _ := cfg.DaemonPlist(oldBin)
	agentOld, _ := cfg.AgentPlist(oldBin)

	t.Run("not installed", func(t *testing.T) {
		r := &mockRunner{}
		mgr := NewManagerWithConfig(cfg,
			WithSupported(true),
			WithRunner(r),
			WithExecutablePath(func() (string, error) { return curBin, nil }),
			WithReadFile(func(string) ([]byte, error) { return nil, os.ErrNotExist }),
		)
		st := mgr.Status(context.Background())
		if !st.Supported || st.Installed || st.Running || st.NeedsRepair || st.Detail != "not_installed" {
			t.Fatalf("unexpected state: %+v", st)
		}
		if len(r.calls) != 0 {
			t.Fatalf("should not call launchctl when not installed, got %+v", r.calls)
		}
	})

	t.Run("installed and running", func(t *testing.T) {
		r := &mockRunner{fn: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name == "launchctl" && len(args) == 2 && args[0] == "print" && args[1] == "system/"+cfg.DaemonLabel() {
				return []byte("system/dev.ybbapp.mypeless.unattended.daemon = {\n\tstate = running\n\tpid = 4321\n}\n"), nil
			}
			return nil, errors.New("unexpected call")
		}}
		files := map[string][]byte{
			cfg.DaemonPlistPath(): daemonCur,
			cfg.AgentPlistPath():  agentCur,
		}
		mgr := NewManagerWithConfig(cfg,
			WithSupported(true),
			WithRunner(r),
			WithExecutablePath(func() (string, error) { return curBin, nil }),
			WithReadFile(func(p string) ([]byte, error) {
				if data, ok := files[p]; ok {
					return data, nil
				}
				return nil, os.ErrNotExist
			}),
		)
		st := mgr.Status(context.Background())
		if !st.Installed || !st.Running || st.NeedsRepair || st.BinaryPath != curBin || st.Detail != "running" {
			t.Fatalf("unexpected state: %+v", st)
		}
	})

	t.Run("needs repair when binary path stale", func(t *testing.T) {
		r := &mockRunner{fn: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("state = running\n"), nil
		}}
		files := map[string][]byte{
			cfg.DaemonPlistPath(): daemonOld,
			cfg.AgentPlistPath():  agentOld,
		}
		mgr := NewManagerWithConfig(cfg,
			WithSupported(true),
			WithRunner(r),
			WithExecutablePath(func() (string, error) { return curBin, nil }),
			WithReadFile(func(p string) ([]byte, error) {
				if data, ok := files[p]; ok {
					return data, nil
				}
				return nil, os.ErrNotExist
			}),
		)
		st := mgr.Status(context.Background())
		if !st.Installed || !st.NeedsRepair || st.BinaryPath != oldBin || st.Detail != "binary_path_stale" {
			t.Fatalf("unexpected state: %+v", st)
		}
	})

	t.Run("needs repair when agent plist missing", func(t *testing.T) {
		r := &mockRunner{fn: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("state = waiting\n"), nil
		}}
		mgr := NewManagerWithConfig(cfg,
			WithSupported(true),
			WithRunner(r),
			WithExecutablePath(func() (string, error) { return curBin, nil }),
			WithReadFile(func(p string) ([]byte, error) {
				if p == cfg.DaemonPlistPath() {
					return daemonCur, nil
				}
				return nil, os.ErrNotExist
			}),
		)
		st := mgr.Status(context.Background())
		if st.Installed || !st.NeedsRepair || !st.DaemonInstalled || st.AgentInstalled || st.Running {
			t.Fatalf("unexpected state: %+v", st)
		}
	})

	t.Run("unsupported platform", func(t *testing.T) {
		r := &mockRunner{}
		mgr := NewManagerWithConfig(cfg, WithSupported(false), WithRunner(r))
		st := mgr.Status(context.Background())
		if st.Supported || st.Detail != "unsupported_os" {
			t.Fatalf("unexpected state: %+v", st)
		}
		if err := mgr.Install(context.Background(), curBin); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Install err = %v, want ErrUnsupported", err)
		}
		if err := mgr.Uninstall(context.Background()); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Uninstall err = %v, want ErrUnsupported", err)
		}
		if len(r.calls) != 0 {
			t.Fatalf("unexpected runner calls: %+v", r.calls)
		}
	})
}

func TestManagerInstallUninstallAndCancel(t *testing.T) {
	cfg := Config{
		BundleID:         "dev.ybbapp.mypeless",
		DataDirName:      "Mypeless",
		LaunchDaemonsDir: "/tmp/daemons",
		LaunchAgentsDir:  "/tmp/agents",
		SharedDir:        "/tmp/shared",
	}
	curBin := "/Applications/Mypeless.app/Contents/MacOS/Mypeless"

	t.Run("install calls osascript with administrator privileges", func(t *testing.T) {
		r := &mockRunner{}
		mgr := NewManagerWithConfig(cfg, WithSupported(true), WithRunner(r))
		if err := mgr.Install(context.Background(), curBin); err != nil {
			t.Fatalf("Install: %v", err)
		}
		if len(r.calls) != 1 || r.calls[0].name != "osascript" || len(r.calls[0].args) != 2 || r.calls[0].args[0] != "-e" {
			t.Fatalf("unexpected calls: %+v", r.calls)
		}
		script := r.calls[0].args[1]
		if !strings.Contains(script, "with administrator privileges") || !strings.Contains(script, "launchctl bootstrap system") {
			t.Fatalf("unexpected osascript: %s", script)
		}
	})

	t.Run("install maps user cancel to ErrCanceled", func(t *testing.T) {
		r := &mockRunner{fn: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("execution error: User canceled. (-128)"), errors.New("exit status 1")
		}}
		mgr := NewManagerWithConfig(cfg, WithSupported(true), WithRunner(r))
		if err := mgr.Install(context.Background(), curBin); !errors.Is(err, ErrCanceled) {
			t.Fatalf("Install err = %v, want ErrCanceled", err)
		}
	})

	t.Run("install rejects invalid binary before running osascript", func(t *testing.T) {
		r := &mockRunner{}
		mgr := NewManagerWithConfig(cfg, WithSupported(true), WithRunner(r))
		if err := mgr.Install(context.Background(), "relative/Mypeless"); !errors.Is(err, ErrInvalidBinary) {
			t.Fatalf("Install err = %v, want ErrInvalidBinary", err)
		}
		if len(r.calls) != 0 {
			t.Fatalf("runner must not be called on invalid path")
		}
	})

	t.Run("uninstall calls osascript cleanup script", func(t *testing.T) {
		r := &mockRunner{}
		mgr := NewManagerWithConfig(cfg, WithSupported(true), WithRunner(r))
		if err := mgr.Uninstall(context.Background()); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if len(r.calls) != 1 || r.calls[0].name != "osascript" {
			t.Fatalf("unexpected calls: %+v", r.calls)
		}
		script := r.calls[0].args[1]
		if !strings.Contains(script, "launchctl bootout") || !strings.Contains(script, "rm -f") {
			t.Fatalf("unexpected uninstall script: %s", script)
		}
	})
}

func TestLeaseAndCoordinatorHandoff(t *testing.T) {
	dir := t.TempDir()
	leasePath := filepath.Join(dir, "gui-lease.json")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	alive := map[int]bool{1001: true, 2002: true}

	store := NewLeaseStore(leasePath).WithProcessAlive(func(pid int) bool { return alive[pid] })

	var activations, stops, standbys int
	coord := &Coordinator{
		Leases: store,
		TTL:    10 * time.Second,
		Now:    func() time.Time { return now },
		OnActivate: func(context.Context) (func(), error) {
			activations++
			return func() { stops++ }, nil
		},
		OnStandby: func() {
			standbys++
		},
	}

	ctx := context.Background()

	// 1. No GUI lease (LoginWindow / pre-login): agent activates.
	if mode := coord.Step(ctx); mode != ModeActive || activations != 1 {
		t.Fatalf("step1: mode=%s activations=%d", mode, activations)
	}

	// 2. Desktop GUI starts in Aqua and writes lease: agent yields port and enters standby.
	if err := store.WriteGUILease(Lease{PID: 1001, UID: 501, Session: SessionAqua, Port: 19421, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteGUILease: %v", err)
	}
	if mode := coord.Step(ctx); mode != ModeStandby || stops != 1 || standbys != 1 {
		t.Fatalf("step2: mode=%s stops=%d standbys=%d", mode, stops, standbys)
	}

	// 3. Another PID tries to remove PID 1001's lease -> ignored.
	if err := store.RemoveGUILease(9999); err != nil {
		t.Fatalf("RemoveGUILease(wrong): %v", err)
	}
	if active, _ := store.IsGUIActive(now, 10*time.Second); !active {
		t.Fatalf("lease should still be active after wrong PID remove")
	}

	// 4. Lease expires (e.g., GUI crashed/logged out): agent reclaims port.
	now = now.Add(15 * time.Second)
	if mode := coord.Step(ctx); mode != ModeActive || activations != 2 {
		t.Fatalf("step4: mode=%s activations=%d", mode, activations)
	}

	// 5. New GUI starts (PID 2002): agent yields again.
	if err := store.WriteGUILease(Lease{PID: 2002, UID: 501, Session: SessionAqua, Port: 19421, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteGUILease(2002): %v", err)
	}
	if mode := coord.Step(ctx); mode != ModeStandby || stops != 2 || standbys != 2 {
		t.Fatalf("step5: mode=%s stops=%d standbys=%d", mode, stops, standbys)
	}

	// 6. GUI process dies before TTL expires: agent detects dead PID and reclaims immediately.
	alive[2002] = false
	if mode := coord.Step(ctx); mode != ModeActive || activations != 3 {
		t.Fatalf("step6: mode=%s activations=%d", mode, activations)
	}

	// 7. Clean owner remove clears lease file.
	if err := store.RemoveGUILease(2002); err != nil {
		t.Fatalf("RemoveGUILease(2002): %v", err)
	}
	if _, err := os.Stat(leasePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected lease removed, err=%v", err)
	}
}

func TestSyncApprovedDevicesFiltersAndNoOpsWhenMissingDir(t *testing.T) {
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "phone-devices.json")
	devices := []map[string]any{
		{"deviceId": "dev-approved-1", "deviceName": "iPhone", "publicKey": "pk1", "status": "approved"},
		{"deviceId": "dev-pending-1", "deviceName": "Unknown", "publicKey": "pk2", "status": "pending"},
		{"deviceId": "dev-blocked-1", "deviceName": "Old", "publicKey": "pk3", "status": "blocked"},
		{"deviceId": "dev-approved-2", "deviceName": "iPad", "publicKey": "pk4", "status": "approved"},
	}
	raw, _ := json.Marshal(devices)
	if err := os.WriteFile(srcPath, raw, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	// Missing destination dir -> safe no-op (never creates directory).
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	missingDst := filepath.Join(missingDir, "approved-devices.json")
	if err := SyncApprovedDevices(srcPath, missingDst); err != nil {
		t.Fatalf("SyncApprovedDevices(missingDir): %v", err)
	}
	if _, err := os.Stat(missingDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SyncApprovedDevices must not create missing dir")
	}

	// Existing shared dir -> writes only approved entries.
	dstDir := t.TempDir()
	dstPath := filepath.Join(dstDir, "approved-devices.json")
	if err := SyncApprovedDevices(srcPath, dstPath); err != nil {
		t.Fatalf("SyncApprovedDevices: %v", err)
	}
	outBytes, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	var got []approvedDeviceSnapshot
	if err := json.Unmarshal(outBytes, &got); err != nil {
		t.Fatalf("unmarshal dst: %v", err)
	}
	if len(got) != 2 || got[0].DeviceID != "dev-approved-1" || got[1].DeviceID != "dev-approved-2" {
		t.Fatalf("unexpected filtered devices: %+v", got)
	}
}
