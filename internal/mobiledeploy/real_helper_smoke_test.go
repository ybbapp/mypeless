package mobiledeploy

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRealIOSHelperSmoke(t *testing.T) {
	helperPath := strings.TrimSpace(os.Getenv("MYPELESS_REAL_IOS_HELPER"))
	if helperPath == "" {
		t.Skip("set MYPELESS_REAL_IOS_HELPER=<path> to run real Rust sidecar smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Verify --version matches the JSON schema expected by helperClient.
	var doctor struct {
		HelperVersion   string `json:"helperVersion"`
		ProtocolVersion int    `json:"protocolVersion"`
		USBMuxd         struct {
			Available bool   `json:"available"`
			Endpoint  string `json:"endpoint"`
			Error     string `json:"error"`
		} `json:"usbmuxd"`
	}
	if err := callHelper(ctx, helperPath, "doctor", map[string]any{}, &doctor, helperEvents{}, false); err != nil {
		t.Fatalf("doctor call failed: %v", err)
	}
	if doctor.HelperVersion == "" || doctor.ProtocolVersion != 1 {
		t.Fatalf("unexpected doctor version payload: %+v", doctor)
	}
	if err := checkHelperVersion(ctx, helperPath, doctor.HelperVersion); err != nil {
		t.Fatalf("checkHelperVersion(%q) failed: %v", doctor.HelperVersion, err)
	}
	if runtime.GOOS == "darwin" {
		if doctor.USBMuxd.Endpoint != "/var/run/usbmuxd" {
			t.Fatalf("expected /var/run/usbmuxd on macOS, got %q", doctor.USBMuxd.Endpoint)
		}
		if !doctor.USBMuxd.Available || doctor.USBMuxd.Error != "" {
			t.Fatalf("expected macOS usbmuxd to be available, got %+v", doctor.USBMuxd)
		}
	}
	t.Logf("doctor ok: helperVersion=%s protocolVersion=%d usbmuxd=%+v", doctor.HelperVersion, doctor.ProtocolVersion, doctor.USBMuxd)

	// 2. Verify devices enumeration decodes cleanly into headlessBackend's response schema.
	var devicesResp struct {
		USBMuxdEndpoint string         `json:"usbmuxdEndpoint"`
		Devices         []helperDevice `json:"devices"`
	}
	if err := callHelper(ctx, helperPath, "devices", map[string]any{"bundleIds": []string{}, "includeNetwork": true}, &devicesResp, helperEvents{}, false); err != nil {
		t.Fatalf("devices call failed: %v", err)
	}
	if devicesResp.USBMuxdEndpoint == "" {
		t.Fatalf("expected non-empty usbmuxdEndpoint, got %+v", devicesResp)
	}
	t.Logf("devices ok: endpoint=%s count=%d devices=%+v", devicesResp.USBMuxdEndpoint, len(devicesResp.Devices), devicesResp.Devices)

	// 3. Verify auth-login request schema (including allowInteractive2FA) decodes past JSON validation
	//    and reaches the unreachable local Anisette probe (returning ErrAnisetteUnavailable, not ErrInvalid).
	authParams := struct {
		Email         string   `json:"email"`
		Password      string   `json:"password"`
		AnisetteURLs  []string `json:"anisetteUrls"`
		AnisetteState string   `json:"anisetteStateBase64,omitempty"`
		Interactive   bool     `json:"allowInteractive2FA"`
	}{
		Email:        "smoke@example.com",
		Password:     "placeholder-not-sent",
		AnisetteURLs: []string{"http://127.0.0.1:1"},
		Interactive:  true,
	}
	err := callHelper(ctx, helperPath, "auth-login", authParams, nil, helperEvents{}, true)
	if !errors.Is(err, ErrAnisetteUnavailable) {
		t.Fatalf("expected ErrAnisetteUnavailable (proving auth-login schema decoded cleanly), got: %v", err)
	}
	t.Logf("auth-login schema check ok: reached anisette probe (%v)", err)
}
