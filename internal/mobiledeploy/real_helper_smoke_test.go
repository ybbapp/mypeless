package mobiledeploy

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func syntheticMachO64() []byte {
	b := make([]byte, 512)
	for _, entry := range [][2]uint32{
		{0, 0xfeedfacf}, {4, 0x0100000c}, {12, 2}, {16, 3}, {20, 160},
		{176, 0x1d}, {180, 16}, {184, 512},
	} {
		binary.LittleEndian.PutUint32(b[entry[0]:], entry[1])
	}
	for _, seg := range []struct {
		offset           int
		name             string
		fileOffset, size uint64
	}{
		{32, "__TEXT", 0, 512},
		{104, "__LINKEDIT", 512, 0},
	} {
		binary.LittleEndian.PutUint32(b[seg.offset:], 0x19)
		binary.LittleEndian.PutUint32(b[seg.offset+4:], 72)
		copy(b[seg.offset+8:], seg.name)
		vmSize := ((seg.size + 0x3fff) / 0x4000) * 0x4000
		binary.LittleEndian.PutUint64(b[seg.offset+32:], vmSize)
		binary.LittleEndian.PutUint64(b[seg.offset+40:], seg.fileOffset)
		binary.LittleEndian.PutUint64(b[seg.offset+48:], seg.size)
	}
	return b
}

func TestRealIOSHelperSmoke(t *testing.T) {
	helperPath := strings.TrimSpace(os.Getenv("MYPELESS_REAL_IOS_HELPER"))
	if helperPath == "" {
		t.Skip("set MYPELESS_REAL_IOS_HELPER=<path> to run real Rust sidecar smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Verify --version and doctor match the JSON schema expected by helperClient.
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

	// 3. Verify lookup request schema decodes cleanly and returns ErrOffline for an absent UDID.
	if err := callHelper(ctx, helperPath, "lookup", map[string]any{
		"udid":      "00000000-0000000000000000",
		"bundleIds": []string{"com.ybbapp.mypeless.abcde12345.remote"},
	}, nil, helperEvents{}, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("expected ErrOffline for lookup of absent UDID, got: %v", err)
	}

	// 4. Verify auth-login request schema (including allowInteractive2FA) decodes past JSON validation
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
	if err := callHelper(ctx, helperPath, "auth-login", authParams, nil, helperEvents{}, true); !errors.Is(err, ErrAnisetteUnavailable) {
		t.Fatalf("expected ErrAnisetteUnavailable (proving auth-login schema decoded cleanly), got: %v", err)
	}

	// 5. Verify provision request schema decodes cleanly and echoes anisetteStateBase64 on expired session.
	statePlist := base64.StdEncoding.EncodeToString(encodePlist(dict{}))
	var echoedState string
	provisionParams := map[string]any{
		"email":               "smoke@example.com",
		"teamId":              mockTeam,
		"machineName":         "Mypeless",
		"anisetteUrls":        []string{"http://127.0.0.1:1"},
		"anisetteStateBase64": statePlist,
		"session": headlessSession{
			ADSID:    "smoke-adsid",
			AppToken: headlessToken{Token: "smoke-token", Duration: 3600, Expiry: 1},
		},
		"device": map[string]string{"udid": mockDeviceID, "name": "Smoke iPhone"},
		"components": []map[string]string{
			{"name": "host", "bundleId": teamBundleID(mockTeam, Release), "appName": "MypelessRemote"},
			{"name": "keyboard", "bundleId": teamBundleID(mockTeam, Release) + suffix["keyboard"], "appName": "MypelessKeyboard"},
		},
		"allowRevokeCert": false,
	}
	err := callHelper(ctx, helperPath, "provision", provisionParams, nil, helperEvents{
		anisette: func(s string) error { echoedState = s; return nil },
	}, false)
	if !errors.Is(err, ErrAuthRequired) || echoedState != statePlist {
		t.Fatalf("expected ErrAuthRequired with echoed anisetteStateBase64, got err=%v state=%q", err, echoedState)
	}

	// 6. Verify real end-to-end sign command preserves keychain-access-groups (.ime.config) and passes post-sign verification.
	tmp := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	cmsID := testCMSIdentity(t, now, "Apple iPhone OS Provisioning Profile Signing")
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "Apple Development: Smoke", OrganizationalUnit: []string{mockTeam}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &rsaKey.PublicKey, rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	baseID := teamBundleID(mockTeam, Release)
	sharedGroup := mockTeam + "." + baseID + ".ime.config"
	appRoot := filepath.Join(tmp, "Mypeless Remote.app")
	bundles := map[string]helperBundleInputs{}
	for _, spec := range []struct {
		name, rel, bundleID, execName string
	}{
		{"host", "", baseID, "Host"},
		{"keyboard", paths["keyboard"], baseID + suffix["keyboard"], "Keyboard"},
	} {
		dir := filepath.Join(appRoot, filepath.FromSlash(spec.rel))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		info := encodePlist(dict{
			"CFBundleIdentifier":         spec.bundleID,
			"CFBundleExecutable":         spec.execName,
			"CFBundleShortVersionString": "1.2.3",
			"CFBundleVersion":            "123",
		})
		if err := os.WriteFile(filepath.Join(dir, "Info.plist"), info, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, spec.execName), syntheticMachO64(), 0700); err != nil {
			t.Fatal(err)
		}
		appID := mockTeam + "." + spec.bundleID
		ent := dict{
			"application-identifier": appID,
			teamKey:                  mockTeam,
			"get-task-allow":         true,
			chainKey:                 []any{appID, sharedGroup},
		}
		entPath := filepath.Join(tmp, spec.name+".entitlements.plist")
		if err := os.WriteFile(entPath, encodePlist(ent), 0600); err != nil {
			t.Fatal(err)
		}
		prof := dict{
			"TeamIdentifier": []any{mockTeam},
			"Entitlements":   ent,
		}
		profPath := filepath.Join(tmp, spec.name+".mobileprovision")
		if err := os.WriteFile(profPath, testSignCMS(t, cmsID, encodePlist(prof)), 0600); err != nil {
			t.Fatal(err)
		}
		bundles[spec.rel] = helperBundleInputs{Entitlements: entPath, Provision: profPath}
	}
	var signed struct {
		SignedBundles    []string
		TeamID, CertSHA1 string
	}
	if err := callHelper(ctx, helperPath, "sign", map[string]any{
		"appPath":               appRoot,
		"certDerBase64":         base64.StdEncoding.EncodeToString(certDER),
		"privateKeyPkcs8Base64": base64.StdEncoding.EncodeToString(keyDER),
		"bundles":               bundles,
	}, &signed, helperEvents{}, false); err != nil {
		t.Fatalf("real sign failed: %v", err)
	}
	wantSHA1 := fmt.Sprintf("%X", sha1.Sum(certDER))
	if signed.TeamID != mockTeam || !strings.EqualFold(signed.CertSHA1, wantSHA1) ||
		len(signed.SignedBundles) != 2 || !slices.Contains(signed.SignedBundles, "") || !slices.Contains(signed.SignedBundles, paths["keyboard"]) {
		t.Fatalf("unexpected real sign response: %+v", signed)
	}

	// 7. Verify install request schema decodes cleanly against the signed bundle and returns ErrOffline for an absent UDID.
	if err := callHelper(ctx, helperPath, "install", map[string]string{
		"udid":     "00000000-0000000000000000",
		"appPath":  appRoot,
		"bundleId": baseID,
	}, nil, helperEvents{}, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("expected ErrOffline for install on absent UDID, got: %v", err)
	}
	t.Log("all 7 NDJSON commands (doctor, devices, lookup, auth-login, provision, sign, install) verified against real Rust helper")
}
