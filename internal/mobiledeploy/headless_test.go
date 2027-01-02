package mobiledeploy

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appdomain "github.com/ybbapp/mypeless/internal/domain"
)

const mockTeam = "ABCDE12345"
const mockEmail = "test@example.com"
const mockDeviceID = "00008130-001234567890001E"
const mockPassword = "test-password-never-disk"
const mockAnisette = "YW5pc2V0dGUtc3RhdGU="
const mockErrorAnisette = "dXBkYXRlZC1zdGF0ZQ=="
const mockToken = "test-token-never-disk"
const hostBplist = "YnBsaXN0MDDUAQIDBAUGBwhfEBJDRkJ1bmRsZUlkZW50aWZpZXJfEBpDRkJ1bmRsZVNob3J0VmVyc2lvblN0cmluZ18QD0NGQnVuZGxlVmVyc2lvbl8QGE5TU3VwcG9ydHNMaXZlQWN0aXZpdGllc18QGmNvbS55YmJhcHAubXlwZWxlc3MucmVtb3RlVTEuMi4zUzEyMwkIESZDVXCNk5cAAAAAAAABAQAAAAAAAAAJAAAAAAAAAAAAAAAAAAAAmA=="
const keyboardBplist = "YnBsaXN0MDDUAQIDBAUGBwhfEBJDRkJ1bmRsZUlkZW50aWZpZXJfEBpDRkJ1bmRsZVNob3J0VmVyc2lvblN0cmluZ18QD0NGQnVuZGxlVmVyc2lvbl8QGE5TU3VwcG9ydHNMaXZlQWN0aXZpdGllc18QI2NvbS55YmJhcHAubXlwZWxlc3MucmVtb3RlLmtleWJvYXJkVTEuMi4zUzEyMwkIESZDVXCWnKAAAAAAAAABAQAAAAAAAAAJAAAAAAAAAAAAAAAAAAAAoQ=="

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "mypeless-ios-helper" || filepath.Base(os.Args[0]) == "mypeless-ios-helper.exe" {
		os.Exit(mockSidecar())
	}
	os.Exit(m.Run())
}

type mockSidecarConfig struct {
	Mode      string
	Provision provisionResult
}

func mockSidecar() int {
	if len(os.Args) != 2 || os.Args[1] != "--stdio" || os.Getenv("DEBUG_SENSITIVE") != "" {
		return 1
	}
	data, err := os.ReadFile("mock.json")
	var cfg mockSidecarConfig
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return 1
	}
	reader := bufio.NewReader(os.Stdin)
	var request struct {
		ProtocolVersion int
		ID              string
		Cmd             string
		Params          json.RawMessage
	}
	line, err := reader.ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &request) != nil || request.ProtocolVersion != 1 || request.ID == "" {
		return 1
	}
	trace := func(message string) {
		file, err := os.OpenFile("trace", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err == nil {
			fmt.Fprintln(file, message)
			file.Close()
		}
	}
	trace(request.Cmd)
	if cfg.Mode == "cancel" {
		_ = os.WriteFile("pid", []byte(fmt.Sprint(os.Getpid())), 0600)
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(request.Params, &raw) != nil {
		return 1
	}
	output := json.NewEncoder(os.Stdout)
	frame := func(typ string, fields map[string]any) int {
		fields["id"], fields["type"] = request.ID, typ
		if output.Encode(fields) != nil {
			return 1
		}
		return 0
	}
	ok := func(result any) int { return frame("ok", map[string]any{"data": result}) }
	fail := func(code string) int {
		return frame("error", map[string]any{"error": map[string]any{"code": code, "message": mockPassword, "details": map[string]string{"anisetteStateBase64": mockErrorAnisette}}})
	}
	base := teamBundleID(mockTeam, Release)
	switch request.Cmd {
	case "auth-login":
		var password, email string
		if json.Unmarshal(raw["password"], &password) != nil || password != mockPassword || json.Unmarshal(raw["email"], &email) != nil || email != mockEmail {
			return 1
		}
		var urls []string
		if json.Unmarshal(raw["anisetteUrls"], &urls) != nil || !slices.Equal(urls, []string{"http://localhost:8080"}) {
			return 1
		}
		if cfg.Mode == "anisette" {
			fmt.Fprintln(os.Stderr, strings.Repeat(mockPassword, 5000))
			return fail("anisette_unavailable")
		}
		if cfg.Mode == "cancel" {
			time.Sleep(2 * time.Minute)
			return 1
		}
		if string(raw["allowInteractive2FA"]) == "true" {
			if frame("event", map[string]any{"event": "2fa_challenge", "data": map[string]any{"method": "sms", "numbers": []map[string]any{{"id": 7, "numberWithDialCode": "+86 ••••••••1234", "lastTwoDigits": "34", "pushMode": "sms"}}, "lastError": mockPassword}}) != 0 {
				return 1
			}
			line, err := reader.ReadBytes('\n')
			if err != nil || json.Unmarshal(line, &request) != nil || request.Cmd != "2fa-response" {
				return 1
			}
			var factor TwoFactorSubmission
			if json.Unmarshal(request.Params, &factor) != nil || factor.Action != "submit_code" || factor.Code != "123456" {
				return 1
			}
		} else {
			trace("silent")
			if string(raw["anisetteStateBase64"]) != fmt.Sprintf("%q", mockErrorAnisette) {
				return 1
			}
		}
		return ok(map[string]any{"email": email, "anisetteStateBase64": mockAnisette, "session": headlessSession{"mock-adsid", headlessToken{Token: mockToken}}, "teams": []accountTeam{{mockTeam, "Personal Team", "Individual", "active"}}})
	case "devices":
		if cfg.Mode == "unpaired" {
			return ok(map[string]any{"devices": []helperDevice{
				{UDID: mockDeviceID, Transport: "usb", Paired: false, ErrorCode: "device_unpaired"},
				{UDID: "watch1234", DeviceClass: "Watch", Transport: "usb", Paired: true},
			}})
		}
		return ok(map[string]any{"devices": []helperDevice{{UDID: mockDeviceID, Name: "iPhone", DeviceClass: "iPhone", Transport: "wifi", Paired: true}, {UDID: mockDeviceID, Name: "iPhone", DeviceClass: "iPhone", Transport: "usb", Paired: true}, {UDID: "watch1234", DeviceClass: "Watch", Transport: "usb", Paired: true}}})
	case "lookup":
		return ok(map[string]any{"udid": mockDeviceID, "apps": map[string]helperApp{}})
	case "provision":
		if string(raw["allowRevokeCert"]) != "false" || string(raw["machineName"]) != `"Mypeless"` || !bytes.Contains(raw["session"], []byte(mockToken)) {
			return 1
		}
		var components []map[string]string
		if json.Unmarshal(raw["components"], &components) != nil || len(components) != 2 || components[0]["bundleId"] != base || components[1]["bundleId"] != base+".keyboard" {
			return 1
		}
		if cfg.Mode == "rate" {
			return fail("gsa_rate_limited")
		}
		if cfg.Mode == "locked" {
			return fail("auth_account_locked")
		}
		if cfg.Mode == "expired" {
			cfg.Mode = "success"
			b, _ := json.Marshal(cfg)
			if os.WriteFile("mock.json", b, 0600) != nil {
				return 1
			}
			return fail("auth_session_expired")
		}
		return ok(cfg.Provision)
	case "sign":
		var bundles map[string]helperBundleInputs
		var root, privateKey string
		if json.Unmarshal(raw["appPath"], &root) != nil || json.Unmarshal(raw["privateKeyPkcs8Base64"], &privateKey) != nil || privateKey != cfg.Provision.Certificate.PrivateKey || json.Unmarshal(raw["bundles"], &bundles) != nil || len(bundles) != 2 {
			return 1
		}
		if _, err := os.Stat(filepath.Join(root, "PlugIns", "MypelessLiveActivity.appex")); !os.IsNotExist(err) {
			return 1
		}
		for _, name := range headlessComponents {
			bundle := bundles[paths[name]]
			if !filepath.IsAbs(bundle.Entitlements) || !filepath.IsAbs(bundle.Provision) {
				return 1
			}
			ent, err := os.ReadFile(bundle.Entitlements)
			if err != nil {
				return 1
			}
			m, err := plist(ent)
			if err != nil || m[groupKey] != nil || !slices.Equal(array(m[chainKey]), []any{mockTeam + "." + base + suffix[name], mockTeam + "." + base + ".ime.config"}) {
				return 1
			}
			profile, err := os.ReadFile(bundle.Provision)
			if err != nil || base64.StdEncoding.EncodeToString(profile) != cfg.Provision.Profiles[name].CMSBase64 {
				return 1
			}
			info, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(paths[name]), "Info.plist"))
			if err != nil {
				return 1
			}
			m, err = plist(info)
			if err != nil || m["CFBundleIdentifier"] != base+suffix[name] || name == "host" && m["NSSupportsLiveActivities"] != nil {
				return 1
			}
		}
		return ok(map[string]any{"signedBundles": []string{"", paths["keyboard"]}, "teamId": mockTeam, "certSha1": cfg.Provision.Certificate.SHA1})
	case "install":
		if string(raw["udid"]) != fmt.Sprintf("%q", mockDeviceID) || string(raw["bundleId"]) != fmt.Sprintf("%q", base) {
			return 1
		}
		build := 123
		if cfg.Mode == "bad-install" {
			build++
		}
		return ok(map[string]any{"udid": mockDeviceID, "bundleId": base, "installedVersion": "1.2.3", "installedBuild": build})
	}
	return 1
}

type memoryHeadlessSecrets struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *memoryHeadlessSecrets) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data[key]
	if !ok {
		return nil, appdomain.ErrNotFound
	}
	return bytes.Clone(b), nil
}

func (s *memoryHeadlessSecrets) Set(ctx context.Context, key string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = bytes.Clone(b)
	return nil
}

func (s *memoryHeadlessSecrets) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

type fixtureArtifact Artifact

func (a fixtureArtifact) Fetch(context.Context, string, Channel, Receipt) (Artifact, error) {
	return Artifact(a), nil
}

func headlessIPA(t *testing.T, dir string) Artifact {
	t.Helper()
	a := Artifact{Path: filepath.Join(dir, "test.ipa"), Version: "1.2.3", Build: 123, Components: []string{"host", "keyboard", "liveactivity"}}
	file, err := os.Create(a.Path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	for component, encoded := range map[string]string{"host": hostBplist, "keyboard": keyboardBplist, "liveactivity": keyboardBplist} {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		prefix := "Payload/Mypeless Remote.app/"
		if paths[component] != "" {
			prefix += paths[component] + "/"
		}
		w, err := z.Create(prefix + "Info.plist")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(z.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	return a
}

func headlessProvisionFixture(t *testing.T, now time.Time, id cmsTestIdentity) provisionResult {
	t.Helper()
	dev, key := testCertificate(t, &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "Apple Development: Test", OrganizationalUnit: []string{mockTeam}}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(720 * time.Hour)}, nil, nil)
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	result := provisionResult{AnisetteState: mockAnisette, Profiles: map[string]provisionedProfile{}}
	result.Certificate.SHA1 = fmt.Sprintf("%X", sha1.Sum(dev.Raw))
	result.Certificate.TeamID = mockTeam
	result.Certificate.CertDER = base64.StdEncoding.EncodeToString(dev.Raw)
	result.Certificate.PrivateKey = base64.StdEncoding.EncodeToString(private)
	result.Certificate.NotAfter = dev.NotAfter
	base := teamBundleID(mockTeam, Release)
	for _, name := range headlessComponents {
		bundle := base + suffix[name]
		expires := now.Add(7 * 24 * time.Hour)
		uuid := "profile-" + name
		profile := dict{"UUID": uuid, "CreationDate": now.Add(-time.Hour), "ExpirationDate": expires, "ApplicationIdentifierPrefix": []any{mockTeam}, "TeamIdentifier": []any{mockTeam}, "ProvisionedDevices": []any{mockDeviceID}, "DeveloperCertificates": []any{dev.Raw}, "Platform": []any{"iOS"}, "Entitlements": dict{"application-identifier": mockTeam + "." + bundle, teamKey: mockTeam, "get-task-allow": true, chainKey: []any{mockTeam + ".*"}}}
		result.Profiles[name] = provisionedProfile{uuid, bundle, base64.StdEncoding.EncodeToString(testSignCMS(t, id, encodePlist(profile))), expires}
	}
	return result
}

func mockHelperCache(t *testing.T, s *service) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	target := helperTarget(runtime.GOOS, runtime.GOARCH)
	if target == "" {
		target = "darwin-arm64"
	}
	s.helper.public, s.helper.target = pub, target
	version := "1.0.0"
	dir := filepath.Join(s.helper.dir, "versions", version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	archive, name := helperNames(version, target)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), in)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	checksum := hex.EncodeToString(hash.Sum(nil))
	tag := "ios-helper-v" + version
	manifest := helperManifest{1, "ios-helper", 1, version, tag, map[string]helperAsset{target: {releases + tag + "/" + archive, 1, checksum, name, checksum}}}
	signed, err := signHelperPayload(manifest, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(filepath.Join(dir, "manifest.json"), signed); err != nil {
		t.Fatal(err)
	}
	if err := s.helper.writePointer("current.json", helperPointer{version, target, checksum, 1}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func awaitHeadless(t *testing.T, condition func() bool) {
	t.Helper()
	stop := time.Now().Add(25 * time.Second)
	for !condition() {
		if time.Now().After(stop) {
			t.Fatal("timed out waiting for Headless state")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHeadlessMockSidecar(t *testing.T) {
	t.Setenv("DEBUG_SENSITIVE", "blocked")
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	identity := testCMSIdentity(t, now, "Apple iPhone OS Provisioning Profile Signing")
	fixture := headlessProvisionFixture(t, now, identity)
	secrets := &memoryHeadlessSecrets{data: map[string][]byte{}}
	svc, err := New(Options{Path: filepath.Join(dir, "mobile-deploy.json"), Backend: fakeBackend{}, Source: fixtureArtifact(headlessIPA(t, dir)), Secrets: secrets, HelperSource: testHelperSource{}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	s := svc.(*service)
	defer s.Close()
	s.headless.roots = identity.roots
	s.opts.Backend = compositeBackend{headless: s.headless, state: s.Snapshot}
	mockDir := mockHelperCache(t, s)
	configure := func(mode string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(mockDir, "mock.json"), mustJSON(t, mockSidecarConfig{mode, fixture}), 0600); err != nil {
			t.Fatal(err)
		}
	}
	trace := func() string { t.Helper(); b, _ := os.ReadFile(filepath.Join(mockDir, "trace")); return string(b) }
	if err := s.SetAnisetteURL("http://localhost:8080"); err != nil {
		t.Fatal(err)
	}
	request := HeadlessLoginRequest{Email: " TEST@EXAMPLE.COM ", Password: mockPassword, AcknowledgedAltIDRisk: true}
	configure("anisette")
	if err := s.StartHeadlessLogin(ctx, request); !errors.Is(err, ErrAnisetteUnavailable) || strings.Contains(err.Error(), mockPassword) {
		t.Fatal("unexpected Anisette error", err)
	}
	if b, _ := secrets.Get(ctx, anisetteSecret); string(b) != mockErrorAnisette {
		t.Fatal("failure state not retained")
	}
	configure("cancel")
	loginDone := make(chan error, 1)
	go func() { loginDone <- s.StartHeadlessLogin(ctx, request) }()
	awaitHeadless(t, func() bool { _, err := os.Stat(filepath.Join(mockDir, "pid")); return err == nil })
	if err := s.CancelHeadlessLogin(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-loginDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("login did not cancel", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper process did not exit on cancellation")
	}
	configure("success")
	go func() { loginDone <- s.StartHeadlessLogin(ctx, request) }()
	awaitHeadless(t, func() bool { return s.Snapshot().Headless.Pending2FA != nil })
	challenge := s.Snapshot().Headless.Pending2FA
	if challenge.Method != "sms" || len(challenge.Numbers) != 1 || strings.Contains(challenge.LastError, mockPassword) {
		t.Fatalf("bad 2FA challenge: %+v", challenge)
	}
	if err := s.SubmitHeadless2FA(ctx, TwoFactorSubmission{Action: "submit_code", Code: "123456"}); err != nil {
		t.Fatal(err)
	}
	if err := <-loginDone; err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(ctx, passwordSecret); !errors.Is(err, appdomain.ErrNotFound) {
		t.Fatal("password saved without opt in")
	}
	if err := s.SetSaveHeadlessCredentials(ctx, true, mockPassword); err != nil {
		t.Fatal(err)
	}
	if err := s.Discover(ctx); err != nil {
		t.Fatal(err)
	}
	awaitHeadless(t, func() bool { return !s.Snapshot().Busy })
	devices := s.Snapshot().Devices
	if len(devices) != 1 || devices[0].Transport != "usb" || len(devices[0].Candidates) != 1 {
		t.Fatalf("unexpected discovery: %+v", devices)
	}
	binding := devices[0].Candidates[0].Binding
	if err := s.BindIdentity(IOS, mockDeviceID, &binding); err != nil {
		t.Fatal(err)
	}
	if err := s.SetManaged(IOS, mockDeviceID, true); err != nil {
		t.Fatal(err)
	}
	configure("expired")
	if err := s.RunNow(ctx, []string{mockDeviceID}); err != nil {
		t.Fatal(err)
	}
	awaitHeadless(t, func() bool { return !s.Snapshot().Busy })
	d := s.Snapshot().Devices[0]
	if d.Installed.Build != 123 || d.Installed.Storage != "keychain" || len(d.Installed.ProfileUUIDs) != 2 || d.Binding.CertSHA1 != fixture.Certificate.SHA1 || strings.Count(trace(), "silent\n") != 1 || strings.Count(trace(), "provision\n") != 2 {
		t.Fatalf("deployment failed: %+v\n%s", d, trace())
	}
	job := Job{Device: d, Channel: Release, Manual: true, Authorize: func(bool) error { return nil }, Reserve: func(string) error { return nil }, Now: func() time.Time { return now }, Source: s.opts.Source}
	configure("bad-install")
	if _, err := s.headless.Deploy(ctx, job); !errors.Is(err, ErrCommand) {
		t.Fatal("accepted wrong install build", err)
	}
	for _, test := range []struct {
		mode string
		err  error
	}{{"rate", ErrGSARateLimited}, {"locked", ErrAccountLocked}} {
		configure(test.mode)
		if _, err := s.headless.Deploy(ctx, job); !errors.Is(err, test.err) {
			t.Fatal("expected provisioning error", err)
		}
		before := strings.Count(trace(), "provision\n")
		if _, err := s.headless.Deploy(ctx, job); !errors.Is(err, ErrCooldown) {
			t.Fatal("expected cooldown", err)
		}
		if strings.Count(trace(), "provision\n") != before {
			t.Fatal("called Apple provision during cooldown")
		}
		now = now.Add(6 * time.Hour)
	}
	saved, err := os.ReadFile(s.opts.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{mockPassword, mockToken, mockAnisette, mockErrorAnisette, fixture.Certificate.PrivateKey, "pending2FA", "usbmux", "\"helper\""} {
		if bytes.Contains(saved, []byte(secret)) {
			t.Fatal("secret or transient state persisted")
		}
	}
	if err := s.LogoutHeadless(ctx); err != nil {
		t.Fatal(err)
	}
	state := s.Snapshot()
	if len(secrets.data) != 0 || state.Headless.Account != nil || state.Headless.SaveCredentials || state.Devices[0].Binding != nil || state.Devices[0].Managed {
		t.Fatal("logout did not clear account, bindings and secrets")
	}
	configure("unpaired")
	unpaired, err := s.headless.Discover(ctx, Release)
	if err != nil || len(unpaired) != 1 || unpaired[0].ID != mockDeviceID || unpaired[0].Online || unpaired[0].Name != "iPhone" || unpaired[0].ErrorKey != errorKey(ErrDeviceUnpaired) {
		t.Fatalf("expected unpaired iPhone with empty lockdown properties to remain visible: %+v, err=%v", unpaired, err)
	}
}

func TestSafeChallengeMaskedPhoneNumbers(t *testing.T) {
	ch := safeChallenge(TwoFactorChallenge{
		Method:    "sms",
		LastError: "raw upstream secret",
		Numbers: []TwoFactorTrustedNumber{
			{ID: 1, NumberWithDialCode: "+86\u00a0••••••••1234", LastTwoDigits: "34", PushMode: "sms"},
			{ID: 2, NumberWithDialCode: "+1 (•••) •••-5678", LastTwoDigits: "78", PushMode: "voice"},
			{ID: 3, NumberWithDialCode: "secret-leak-payload", LastTwoDigits: "bad", PushMode: "evil"},
		},
	})
	if ch.LastError != "mobileDeploy.authInvalid" {
		t.Fatalf("unexpected lastError: %q", ch.LastError)
	}
	if ch.Numbers[0].NumberWithDialCode != "+86 ••••••••1234" || ch.Numbers[0].LastTwoDigits != "34" || ch.Numbers[0].PushMode != "sms" {
		t.Fatalf("unexpected normalized CN number: %+v", ch.Numbers[0])
	}
	if ch.Numbers[1].NumberWithDialCode != "+1 (•••) •••-5678" || ch.Numbers[1].LastTwoDigits != "78" || ch.Numbers[1].PushMode != "voice" {
		t.Fatalf("unexpected US masked number: %+v", ch.Numbers[1])
	}
	if ch.Numbers[2].NumberWithDialCode != "" || ch.Numbers[2].LastTwoDigits != "" || ch.Numbers[2].PushMode != "" {
		t.Fatalf("unsafe payload not stripped: %+v", ch.Numbers[2])
	}
}

type routingBackend struct {
	devices  []Device
	err      error
	installs int
}

func (b *routingBackend) Discover(context.Context, Channel) ([]Device, error) {
	return b.devices, b.err
}
func (b *routingBackend) Deploy(context.Context, Job) (Receipt, error) {
	b.installs++
	return Receipt{}, b.err
}

func TestCompositeRoutingAndLegacyState(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "mobile-deploy.json")
	legacy := `{"schema":1,"channel":"release","schedule":{"start":"20:00","end":"10:00","zone":"Asia/Singapore"},"devices":[{"platform":"ios","id":"TEST-DEVICE","binding":{"team":"ABCDE12345","certSHA1":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","prefix":"ABCDE12345","baseBundleID":"com.ybbapp.mypeless.remote","storage":"auto"}}]}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := readState(path)
	if err != nil || state.Devices[0].Binding.EffectiveMode() != IOSModeXcode {
		t.Fatal("legacy config did not load", err)
	}
	proDevice := state.Devices[0]
	proDevice.Online = true
	proDevice.Transport = "pro-transport"
	proDevice.Candidates = []Candidate{{Binding: *proDevice.Binding}}
	headlessBinding := *proDevice.Binding
	headlessBinding.Mode, headlessBinding.AccountID, headlessBinding.Storage = IOSModeHeadless, mockEmail, "keychain"
	headlessDevice := Device{ID: proDevice.ID, Platform: IOS, Online: true, Transport: "usb", Binding: &headlessBinding, Candidates: []Candidate{{Binding: headlessBinding}}}
	pro := &routingBackend{devices: []Device{proDevice}}
	headless := &routingBackend{devices: []Device{headlessDevice}}
	adb := &routingBackend{}
	state.Headless.Helper.State = "ready"
	b := compositeBackend{pro: pro, headless: headless, adb: adb, state: func() Snapshot { return state }}
	list, err := b.Discover(ctx, Release)
	if err != nil || len(list) != 1 || list[0].Transport != "pro-transport" || len(list[0].Candidates) != 2 || list[0].Candidates[0].Binding.EffectiveMode() != IOSModeXcode {
		t.Fatal("Pro-priority merge failed", list, err)
	}
	for _, d := range []Device{proDevice, headlessDevice, {Platform: Android}} {
		if _, err := b.Deploy(ctx, Job{Device: d}); err != nil {
			t.Fatal(err)
		}
	}
	if pro.installs != 1 || headless.installs != 1 || adb.installs != 1 {
		t.Fatal("incorrect backend routing")
	}
	pro.devices, pro.err = nil, ErrUnsupported
	state.Devices[0].Binding = &headlessBinding
	if list, err := b.Discover(ctx, Release); err != nil || len(list) != 1 || !list[0].Online || list[0].Transport != "usb" {
		t.Fatal("did not fall back to Headless", list, err)
	}
	if _, err := (compositeBackend{headless: headless}).Deploy(ctx, Job{Device: proDevice}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("routed legacy Windows Pro binding to Headless", err)
	}
}
