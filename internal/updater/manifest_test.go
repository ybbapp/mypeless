package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv, base64.StdEncoding.EncodeToString(pub)
}

func signBytes(priv ed25519.PrivateKey, data []byte) (digest []byte, shaHex, sigB64 string) {
	sum := sha256.Sum256(data)
	return sum[:], hex.EncodeToString(sum[:]), SignDigest(priv, sum[:])
}

func TestLegacyDesktopManifestCompatibility(t *testing.T) {
	raw := `{
		"version": "0.3.102",
		"notes": "Bug fixes",
		"date": "2026-12-25T10:00:00Z",
		"url": "https://github.com/ybbapp/mypeless/releases/download/v0.3.102/mypeless-0.3.102-darwin-arm64.tar.gz",
		"size": 12345,
		"signature": "AAAA",
		"deltas": [{"from":"0.3.101","url":"https://example.com/d","size":10,"signature":"BBBB"}]
	}`
	m, err := ParseManifest(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseManifest legacy failed: %v", err)
	}
	if m.Version != "0.3.102" || m.Size != 12345 || len(m.Deltas) != 1 || m.Android != nil {
		t.Fatalf("unexpected legacy manifest parse: %+v", m)
	}
}

func TestResolveAndroidPrecedence(t *testing.T) {
	raw := `{
		"version": "0.3.102",
		"notes": "Root notes",
		"url": "https://example.com/top.apk",
		"size": 1,
		"sha256": "00",
		"signature": "top",
		"android": {
			"url": "https://example.com/android.apk",
			"size": 2,
			"sha256": "11",
			"signature": "and"
		},
		"platforms": {
			"android-arm64": {
				"versionCode": 3103,
				"url": "https://example.com/arm64.apk",
				"size": 3,
				"sha256": "22",
				"signature": "arm64"
			}
		}
	}`
	m, err := ParseManifest(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	art, err := m.ResolveAndroid(AndroidTargetArm64)
	if err != nil {
		t.Fatal(err)
	}
	if art.URL != "https://example.com/arm64.apk" || art.VersionCode != 3103 || art.Version != "0.3.102" || art.Notes != "Root notes" {
		t.Fatalf("unexpected resolved artifact: %+v", art)
	}
	// Fallback to "android" field when target is absent in platforms.
	m.Platforms = nil
	art, err = m.ResolveAndroid(AndroidTargetArm64)
	if err != nil || art.URL != "https://example.com/android.apk" {
		t.Fatalf("expected android fallback, got %+v err=%v", art, err)
	}
	// Fallback to top-level fields.
	m.Android = nil
	art, err = m.ResolveAndroid(AndroidTargetArm64)
	if err != nil || art.URL != "https://example.com/top.apk" {
		t.Fatalf("expected top-level fallback, got %+v err=%v", art, err)
	}
}

func TestValidateAndVerifyAndroidPayload(t *testing.T) {
	pub, priv, _ := testKeyPair(t)
	otherPub, _, _ := testKeyPair(t)
	payload := []byte("fake-apk-binary-payload-v0.3.103")
	digest, shaHex, sig := signBytes(priv, payload)

	good := &AndroidArtifact{
		Version:     "0.3.103",
		VersionCode: 3103,
		URL:         "https://github.com/ybbapp/mypeless/releases/download/v0.3.103/mypeless-remote-0.3.103.apk",
		SHA256:      shaHex,
		Size:        int64(len(payload)),
		Signature:   sig,
	}
	if err := VerifyAndroidPayload(pub, digest, int64(len(payload)), good); err != nil {
		t.Fatalf("expected valid payload, got %v", err)
	}
	if err := VerifyAndroidPayload(otherPub, digest, int64(len(payload)), good); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got %v", err)
	}
	badDigest := append([]byte(nil), digest...)
	badDigest[0] ^= 0xff
	if err := VerifyAndroidPayload(pub, badDigest, int64(len(payload)), good); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	if err := VerifyAndroidPayload(pub, digest, int64(len(payload))+1, good); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("expected ErrSizeMismatch, got %v", err)
	}
	insecure := *good
	insecure.URL = "http://evil.example.com/app.apk"
	if err := ValidateAndroidArtifact(pub, &insecure); !errors.Is(err, ErrInsecureURL) {
		t.Fatalf("expected ErrInsecureURL, got %v", err)
	}
	loopback := *good
	loopback.URL = "http://127.0.0.1:9999/app.apk"
	if err := ValidateAndroidArtifact(pub, &loopback); err != nil {
		t.Fatalf("expected loopback HTTP allowed for tests, got %v", err)
	}
}

func TestAndroidManifestURLChannels(t *testing.T) {
	stableURL, err := AndroidManifestURL(t.Context(), nil, DefaultGitHubRepo, "stable", AndroidManifestName)
	if err != nil {
		t.Fatal(err)
	}
	wantStable := "https://github.com/ybbapp/mypeless/releases/latest/download/update-android-arm64.json"
	if stableURL != wantStable {
		t.Fatalf("got %q, want %q", stableURL, wantStable)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "v0.3.105", "draft": true, "prerelease": true},
			{"tag_name": "v0.3.104-beta.2", "draft": false, "prerelease": true},
			{"tag_name": "v0.3.104-beta.1", "draft": false, "prerelease": true},
			{"tag_name": "v0.3.103", "draft": false, "prerelease": false},
		})
	}))
	defer srv.Close()
	prev := GitHubAPI
	GitHubAPI = srv.URL
	t.Cleanup(func() { GitHubAPI = prev })

	betaURL, err := AndroidManifestURL(t.Context(), srv.Client(), DefaultGitHubRepo, "beta", AndroidManifestName)
	if err != nil {
		t.Fatal(err)
	}
	wantBeta := "https://github.com/ybbapp/mypeless/releases/download/v0.3.104-beta.2/update-android-arm64.json"
	if betaURL != wantBeta {
		t.Fatalf("got %q, want %q", betaURL, wantBeta)
	}
}

func TestFetchAndroidArtifactEndToEnd(t *testing.T) {
	pub, priv, pubB64 := testKeyPair(t)
	payload := []byte("signed-apk-contents")
	_, shaHex, sig := signBytes(priv, payload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Manifest{
			Version:     "0.3.103",
			VersionCode: 3103,
			URL:         "https://github.com/ybbapp/mypeless/releases/download/v0.3.103/mypeless-remote-0.3.103.apk",
			SHA256:      shaHex,
			Size:        int64(len(payload)),
			Signature:   sig,
			Notes:       "Faster reconnect",
		})
	}))
	defer srv.Close()

	art, err := FetchAndroidArtifact(t.Context(), srv.Client(), srv.URL+"/update-android-arm64.json", pubB64, AndroidTargetArm64)
	if err != nil {
		t.Fatalf("FetchAndroidArtifact failed: %v", err)
	}
	if art.Version != "0.3.103" || art.SHA256 != shaHex || art.Notes != "Faster reconnect" {
		t.Fatalf("unexpected artifact: %+v", art)
	}
	if err := ValidateAndroidArtifact(pub, art); err != nil {
		t.Fatalf("re-validate failed: %v", err)
	}
}
