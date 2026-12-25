package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultGitHubRepo matches updates.github in root mygo.json.
	DefaultGitHubRepo = "ybbapp/mypeless"
	// DefaultPublicKey matches updates.publicKey in root mygo.json.
	DefaultPublicKey = "wSivWIB5lospTsFAV8lV0DR+8ccZ+IS63P+ZPanQv0E="
	// AndroidTargetArm64 is the canonical target identifier for arm64 APKs.
	AndroidTargetArm64 = "android-arm64"
	// AndroidManifestName is the release asset name for the Android arm64 manifest.
	AndroidManifestName = "update-android-arm64.json"
	// MaxManifestSize caps downloaded manifest JSON bodies at 1 MiB.
	MaxManifestSize = 1 << 20
	// MaxAndroidAPKSize caps downloaded APK files at 256 MiB.
	MaxAndroidAPKSize = 256 << 20
)

var (
	// GitHubAPI is the GitHub REST API base URL (overridable in tests).
	GitHubAPI = "https://api.github.com"

	ErrInvalidPublicKey   = errors.New("invalid update public key")
	ErrInvalidManifest    = errors.New("invalid update manifest")
	ErrInvalidSignature   = errors.New("invalid update signature")
	ErrDigestMismatch     = errors.New("update SHA-256 mismatch")
	ErrSizeMismatch       = errors.New("update size mismatch")
	ErrInsecureURL        = errors.New("update URL must use HTTPS")
	ErrNoPublishedRelease = errors.New("no published release found")
)

// AndroidArtifact describes a signed Android APK artifact inside a release manifest.
type AndroidArtifact struct {
	Version     string `json:"version,omitempty"`
	VersionCode int    `json:"versionCode,omitempty"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Signature   string `json:"signature"`
	Notes       string `json:"notes,omitempty"`
	Date        string `json:"date,omitempty"`
}

// Manifest mirrors MyGo's update-<target>.json schema while optionally carrying
// Android APK metadata (top-level for update-android-arm64.json, or nested under
// "android" / "platforms" for cross-platform manifests).
type Manifest struct {
	Version     string                      `json:"version"`
	Notes       string                      `json:"notes,omitempty"`
	Date        string                      `json:"date,omitempty"`
	URL         string                      `json:"url"`
	Size        int64                       `json:"size"`
	SHA256      string                      `json:"sha256,omitempty"`
	Signature   string                      `json:"signature"`
	VersionCode int                         `json:"versionCode,omitempty"`
	Deltas      []json.RawMessage           `json:"deltas,omitempty"`
	Previous    []json.RawMessage           `json:"previous,omitempty"`
	Android     *AndroidArtifact            `json:"android,omitempty"`
	Platforms   map[string]*AndroidArtifact `json:"platforms,omitempty"`
}

// ParsePublicKey decodes a base64-encoded Ed25519 public key.
func ParsePublicKey(raw string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, ErrInvalidPublicKey
	}
	return ed25519.PublicKey(b), nil
}

// SignDigest returns the base64 Ed25519 signature over a raw SHA-256 digest.
func SignDigest(priv ed25519.PrivateKey, digest []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, digest))
}

// VerifyDigestSignature verifies a base64 Ed25519 signature over a raw SHA-256 digest.
func VerifyDigestSignature(pub ed25519.PublicKey, digest []byte, sigB64 string) error {
	if len(pub) != ed25519.PublicKeySize || len(digest) != sha256.Size {
		return ErrInvalidSignature
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, digest, sig) {
		return ErrInvalidSignature
	}
	return nil
}

// ParseManifest decodes a manifest JSON document (up to MaxManifestSize).
func ParseManifest(r io.Reader) (*Manifest, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxManifestSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxManifestSize {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrInvalidManifest, MaxManifestSize)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	return &m, nil
}

// ResolveAndroid extracts the Android APK artifact for target (e.g. "android-arm64").
// Lookup order:
//  1. m.Platforms[target]
//  2. m.Platforms["android"]
//  3. m.Android
//  4. top-level fields (when the manifest itself is update-android-*.json)
func (m *Manifest) ResolveAndroid(target string) (*AndroidArtifact, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
	}
	var pick *AndroidArtifact
	if len(m.Platforms) > 0 {
		if target != "" && m.Platforms[target] != nil {
			pick = m.Platforms[target]
		} else if m.Platforms["android"] != nil {
			pick = m.Platforms["android"]
		}
	}
	if pick == nil && m.Android != nil {
		pick = m.Android
	}
	if pick == nil {
		if m.URL == "" {
			return nil, fmt.Errorf("%w: missing android artifact", ErrInvalidManifest)
		}
		pick = &AndroidArtifact{
			Version:     m.Version,
			VersionCode: m.VersionCode,
			URL:         m.URL,
			SHA256:      m.SHA256,
			Size:        m.Size,
			Signature:   m.Signature,
			Notes:       m.Notes,
			Date:        m.Date,
		}
	}
	out := *pick
	if out.Version == "" {
		out.Version = m.Version
	}
	if out.VersionCode == 0 {
		out.VersionCode = m.VersionCode
	}
	if out.Notes == "" {
		out.Notes = m.Notes
	}
	if out.Date == "" {
		out.Date = m.Date
	}
	out.SHA256 = strings.ToLower(strings.TrimSpace(out.SHA256))
	out.URL = strings.TrimSpace(out.URL)
	out.Signature = strings.TrimSpace(out.Signature)
	return &out, nil
}

// IsAllowedUpdateURL permits HTTPS URLs and loopback HTTP URLs (for local tests).
func IsAllowedUpdateURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if strings.EqualFold(u.Scheme, "http") {
		host := u.Hostname()
		if strings.EqualFold(host, "localhost") {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}

// ValidateAndroidArtifact validates required fields, HTTPS URL policy, SHA-256 format,
// size bounds, and verifies the Ed25519 signature over the declared SHA-256 digest.
func ValidateAndroidArtifact(pub ed25519.PublicKey, a *AndroidArtifact) error {
	if a == nil {
		return fmt.Errorf("%w: missing android artifact", ErrInvalidManifest)
	}
	if strings.TrimSpace(a.Version) == "" {
		return fmt.Errorf("%w: missing version", ErrInvalidManifest)
	}
	if !IsAllowedUpdateURL(a.URL) {
		return ErrInsecureURL
	}
	if a.Size <= 0 || a.Size > MaxAndroidAPKSize {
		return fmt.Errorf("%w: invalid size %d", ErrInvalidManifest, a.Size)
	}
	digest, err := decodeSHA256Hex(a.SHA256)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if err := VerifyDigestSignature(pub, digest, a.Signature); err != nil {
		return err
	}
	return nil
}

// VerifyAndroidPayload verifies downloaded APK bytes (digest, size, and Ed25519 signature).
func VerifyAndroidPayload(pub ed25519.PublicKey, actualDigest []byte, actualSize int64, a *AndroidArtifact) error {
	if err := ValidateAndroidArtifact(pub, a); err != nil {
		return err
	}
	if actualSize != a.Size {
		return fmt.Errorf("%w: got %d, want %d", ErrSizeMismatch, actualSize, a.Size)
	}
	wantDigest, err := decodeSHA256Hex(a.SHA256)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if !equalBytes(actualDigest, wantDigest) {
		return ErrDigestMismatch
	}
	return VerifyDigestSignature(pub, actualDigest, a.Signature)
}

func decodeSHA256Hex(raw string) ([]byte, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != sha256.Size*2 {
		return nil, errors.New("sha256 must be 64 hex characters")
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("invalid sha256 hex")
	}
	return b, nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// AndroidManifestURL returns the GitHub Release manifest URL for a channel.
// For "stable", it uses the latest release download URL directly.
// For "beta", it queries GitHub Releases and selects the highest non-draft "v*" tag
// (including prereleases), matching MyGo's ResolvePrereleaseFeed convention.
func AndroidManifestURL(ctx context.Context, client *http.Client, repo, channel, manifestName string) (string, error) {
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	if manifestName == "" {
		manifestName = AndroidManifestName
	}
	if !strings.EqualFold(strings.TrimSpace(channel), "beta") {
		return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", repo, url.PathEscape(manifestName)), nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	apiURL := strings.TrimRight(GitHubAPI, "/") + "/repos/" + repo + "/releases?per_page=100"
	if !IsAllowedUpdateURL(apiURL) {
		return "", ErrInsecureURL
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github releases HTTP %d", resp.StatusCode)
	}
	var releases []struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&releases); err != nil {
		return "", err
	}
	var bestTag, bestVersion string
	for _, r := range releases {
		if r.Draft {
			continue
		}
		ver, ok := strings.CutPrefix(r.TagName, "v")
		if !ok || ver == "" || ver[0] < '0' || ver[0] > '9' {
			continue
		}
		if bestTag == "" || CompareSemver(ver, bestVersion) > 0 {
			bestTag, bestVersion = r.TagName, ver
		}
	}
	if bestTag == "" {
		return "", ErrNoPublishedRelease
	}
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, url.PathEscape(bestTag), url.PathEscape(manifestName)), nil
}

// FetchAndroidArtifact downloads and validates the signed Android artifact metadata
// from manifestURL against pub.
func FetchAndroidArtifact(ctx context.Context, client *http.Client, manifestURL, pubKey, target string) (*AndroidArtifact, error) {
	if !IsAllowedUpdateURL(manifestURL) {
		return nil, ErrInsecureURL
	}
	pub, err := ParsePublicKey(pubKey)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	httpClient := safeUpdateClient(client, 0)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("manifest HTTP %d", resp.StatusCode)
	}
	m, err := ParseManifest(resp.Body)
	if err != nil {
		return nil, err
	}
	artifact, err := m.ResolveAndroid(target)
	if err != nil {
		return nil, err
	}
	if err := ValidateAndroidArtifact(pub, artifact); err != nil {
		return nil, err
	}
	return artifact, nil
}

func safeUpdateClient(base *http.Client, timeout time.Duration) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	c.Timeout = timeout
	prevRedirect := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !IsAllowedUpdateURL(req.URL.String()) {
			return ErrInsecureURL
		}
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}
