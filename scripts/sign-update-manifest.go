//go:build ignore

// sign-update-manifest updates an existing MyGo update-<target>.json manifest
// after post-build bundle steps (such as embedding and signing a helper binary)
// recreate the .tar.gz archive, or generates/signs update-android-arm64.json
// (and optionally attaches the "android" entry to an existing desktop manifest).
// It computes the artifact's SHA-256 digest and Ed25519 signature over the raw
// digest and verifies it against updates.publicKey in mygo.json.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/mobiledeploy"
	"github.com/ybbapp/mypeless/internal/updater"
)

func main() {
	if len(os.Args) == 4 && !strings.HasPrefix(os.Args[1], "-") {
		if err := resignArchive(os.Args[1], os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	var (
		iosMode        = flag.Bool("ios-unsigned", false, "sign a verified iOS template")
		helperMode     = flag.Bool("ios-helper", false, "sign update-ios-helper.json for the three platform archives")
		helperAssets   = flag.String("helper-assets", ".", "directory containing the three iOS helper release archives")
		ipa            = flag.String("ipa", "", "unsigned IPA")
		metadata       = flag.String("template-meta", "", "verified template metadata")
		build          = flag.String("build", "", "iOS build number")
		channel        = flag.String("channel", "release", "release or dev")
		tag            = flag.String("tag", "", "release tag")
		androidMode    = flag.Bool("android", false, "generate and sign an Android APK update manifest")
		manifestPath   = flag.String("manifest", "", "output manifest path (e.g. build/android/update-android-arm64.json)")
		apkPath        = flag.String("apk", "", "path to Android APK file")
		configPath     = flag.String("config", "mygo.json", "path to root mygo.json containing updates.publicKey")
		mobileConfig   = flag.String("mobile-config", "cmd/mobile/mygo.json", "path to cmd/mobile/mygo.json")
		downloadURL    = flag.String("url", "", "HTTPS download URL for the APK asset")
		versionFlag    = flag.String("version", "", "override version string")
		versionCode    = flag.Int("version-code", 0, "override Android versionCode")
		notesFile      = flag.String("notes-file", "", "optional path to release notes markdown")
		targetFlag     = flag.String("target", "android-arm64", "platform target key for attached desktop manifests")
		attachManifest = flag.String("attach-manifest", "", "optional existing desktop manifest JSON to embed android metadata into")
	)
	flag.Parse()
	if *helperMode {
		output := *manifestPath
		if output == "" {
			output = filepath.Join(*helperAssets, "update-ios-helper.json")
		}
		if err := signIOSHelper(*helperAssets, *versionFlag, *tag, output, *configPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *iosMode {
		if err := signIOS(*ipa, *metadata, *manifestPath, *configPath, *versionFlag, *build, *channel, *tag, *downloadURL); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if !*androidMode || *manifestPath == "" || *apkPath == "" || *downloadURL == "" {
		fmt.Fprintf(os.Stderr, "usage:\n")
		fmt.Fprintf(os.Stderr, "  go run scripts/sign-update-manifest.go <manifest.json> <archive.tar.gz> <mygo.json>\n")
		fmt.Fprintf(os.Stderr, "  go run scripts/sign-update-manifest.go -android -manifest <update-android-arm64.json> -apk <app.apk> -url <https://...> [-config mygo.json] [-mobile-config cmd/mobile/mygo.json] [-version ver] [-version-code n] [-notes-file file] [-attach-manifest desktop.json]\n")
		os.Exit(2)
	}

	if err := signAndroid(*manifestPath, *apkPath, *configPath, *mobileConfig, *downloadURL, *versionFlag, *versionCode, *notesFile, *targetFlag, *attachManifest); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func signIOSHelper(assets, version, tag, output, config string) error {
	if version == "" || tag != "" && tag != "ios-helper-v"+version {
		return fmt.Errorf("-ios-helper requires -version and an optional matching -tag")
	}
	private, public, err := loadKeyPair(config)
	if err != nil {
		return err
	}
	defer clear(private)
	data, err := mobiledeploy.BuildIOSHelperManifest(assets, version, private, public)
	if err != nil {
		return err
	}
	return writeJSON(output, json.RawMessage(data))
}

type iosPayload struct {
	Schema     int      `json:"schema"`
	Target     string   `json:"target"`
	Channel    string   `json:"channel"`
	Version    string   `json:"version"`
	Build      string   `json:"buildNumber"`
	Tag        string   `json:"tag"`
	URL        string   `json:"url"`
	Size       int64    `json:"size"`
	SHA256     string   `json:"sha256"`
	Components []string `json:"components"`
}

func signIOS(ipa, metadata, manifest, config, version, build, channel, tag, download string) error {
	wantURL := "https://github.com/" + updater.DefaultGitHubRepo + "/releases/download/" + tag + "/mypeless-remote-" + version + "-unsigned.ipa"
	buildNumber, err := strconv.Atoi(build)
	if err != nil || buildNumber <= 0 || download != wantURL || !regexp.MustCompile(`^[0-9]+(\.[0-9]+){2}$`).MatchString(version) ||
		tag != "v"+version || (channel != "release" && channel != "dev") {
		return fmt.Errorf("invalid iOS release parameters")
	}
	raw, err := os.ReadFile(metadata)
	var p iosPayload
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Schema != 1 || p.Target != "ios-unsigned" ||
		p.Version != version || p.Build != build || p.Channel != channel {
		return fmt.Errorf("invalid iOS template metadata")
	}
	allowed := map[string]bool{"host": true, "keyboard": true, "watch": true, "liveactivity": true, "share": true}
	for _, part := range p.Components {
		if !allowed[part] {
			return fmt.Errorf("invalid iOS component")
		}
		delete(allowed, part)
	}
	if allowed["host"] || allowed["keyboard"] {
		return fmt.Errorf("missing required iOS component")
	}
	f, err := os.Open(ipa)
	if err != nil {
		return fmt.Errorf("cannot open unsigned IPA")
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil || size <= 0 || size > 512<<20 || size != p.Size || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return fmt.Errorf("IPA differs from verified template")
	}
	p.Tag, p.URL = tag, download
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	priv, pub, err := loadKeyPair(config)
	if err != nil {
		return fmt.Errorf("invalid iOS update signing key configuration")
	}
	digest := sha256.Sum256(append([]byte("mypeless/ios-template/v1\n"), payload...))
	signature := updater.SignDigest(priv, digest[:])
	if err := updater.VerifyDigestSignature(pub, digest[:], signature); err != nil {
		return err
	}
	return writeJSON(manifest, map[string]string{
		"payloadBase64": base64.StdEncoding.EncodeToString(payload), "signature": signature,
	})
}

func loadKeyPair(configPath string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	rawPriv := strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY"))
	if rawPriv == "" {
		return nil, nil, fmt.Errorf("MYGO_UPDATER_PRIVATE_KEY is empty")
	}
	privBytes, err := base64.StdEncoding.DecodeString(rawPriv)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		return nil, nil, fmt.Errorf("invalid MYGO_UPDATER_PRIVATE_KEY (decoded len=%d, err=%v)", len(privBytes), err)
	}
	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", configPath, err)
	}
	var cfg struct {
		Updates struct {
			PublicKey string `json:"publicKey"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", configPath, err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.Updates.PublicKey))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("invalid updates.publicKey in %s", configPath)
	}
	return ed25519.PrivateKey(privBytes), ed25519.PublicKey(pubBytes), nil
}

func hashAndSignFile(filePath string, priv ed25519.PrivateKey, pub ed25519.PublicKey) (size int64, shaHex, sigB64 string, err error) {
	f, err := os.Open(filePath)
	if err != nil {
		return 0, "", "", fmt.Errorf("open %s: %w", filePath, err)
	}
	defer f.Close()
	h := sha256.New()
	size, err = io.Copy(h, f)
	if err != nil {
		return 0, "", "", fmt.Errorf("hash %s: %w", filePath, err)
	}
	digest := h.Sum(nil)
	sig := ed25519.Sign(priv, digest)
	if !ed25519.Verify(pub, digest, sig) {
		return 0, "", "", fmt.Errorf("signature does not match updates.publicKey in mygo.json")
	}
	return size, hex.EncodeToString(digest), base64.StdEncoding.EncodeToString(sig), nil
}

func resignArchive(manifestPath, archivePath, configPath string) error {
	priv, pub, err := loadKeyPair(configPath)
	if err != nil {
		return err
	}
	size, _, sigB64, err := hashAndSignFile(archivePath, priv, pub)
	if err != nil {
		return err
	}

	mBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", manifestPath, err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(mBytes, &manifest); err != nil {
		return fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	manifest["size"] = size
	manifest["signature"] = sigB64
	// Clear pre-helper deltas so updaters pull the complete re-packed archive cleanly.
	delete(manifest, "deltas")

	if err := writeJSON(manifestPath, manifest); err != nil {
		return err
	}
	fmt.Printf("Re-signed %s for %s (%d bytes, verified against mygo.json publicKey)\n", manifestPath, archivePath, size)
	return nil
}

func signAndroid(manifestPath, apkPath, configPath, mobileConfigPath, downloadURL, versionOverride string, versionCodeOverride int, notesFile, target, attachManifest string) error {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(downloadURL)), "https://") {
		return fmt.Errorf("android download URL must use https:// (got %q)", downloadURL)
	}
	priv, pub, err := loadKeyPair(configPath)
	if err != nil {
		return err
	}
	size, shaHex, sigB64, err := hashAndSignFile(apkPath, priv, pub)
	if err != nil {
		return err
	}

	version := strings.TrimSpace(versionOverride)
	vCode := versionCodeOverride
	if mobileConfigPath != "" {
		if raw, err := os.ReadFile(mobileConfigPath); err == nil {
			var mc struct {
				Version string `json:"version"`
				Android struct {
					VersionCode int `json:"versionCode"`
				} `json:"android"`
			}
			if err := json.Unmarshal(raw, &mc); err == nil {
				if version == "" {
					version = strings.TrimSpace(mc.Version)
				}
				if vCode == 0 {
					vCode = mc.Android.VersionCode
				}
			}
		}
	}
	if version == "" {
		if raw, err := os.ReadFile(configPath); err == nil {
			var rc struct {
				Version string `json:"version"`
			}
			if err := json.Unmarshal(raw, &rc); err == nil {
				version = strings.TrimSpace(rc.Version)
			}
		}
	}
	if version == "" {
		return fmt.Errorf("could not determine Android version (pass -version)")
	}

	var notes string
	if notesFile != "" {
		b, err := os.ReadFile(notesFile)
		if err != nil {
			return fmt.Errorf("read notes %s: %w", notesFile, err)
		}
		notes = strings.TrimSpace(string(b))
	}
	nowRFC3339 := time.Now().UTC().Format(time.RFC3339)

	artifact := map[string]any{
		"version":   version,
		"url":       strings.TrimSpace(downloadURL),
		"sha256":    shaHex,
		"size":      size,
		"signature": sigB64,
		"date":      nowRFC3339,
	}
	if vCode > 0 {
		artifact["versionCode"] = vCode
	}
	if notes != "" {
		artifact["notes"] = notes
	}

	manifest := map[string]any{
		"version":   version,
		"url":       strings.TrimSpace(downloadURL),
		"sha256":    shaHex,
		"size":      size,
		"signature": sigB64,
		"date":      nowRFC3339,
		"android":   artifact,
		"platforms": map[string]any{
			target: artifact,
		},
	}
	if vCode > 0 {
		manifest["versionCode"] = vCode
	}
	if notes != "" {
		manifest["notes"] = notes
	}

	if err := writeJSON(manifestPath, manifest); err != nil {
		return err
	}
	fmt.Printf("Signed Android manifest %s for %s (%d bytes, sha256=%s, version=%s, versionCode=%d)\n",
		manifestPath, apkPath, size, shaHex, version, vCode)

	if attachManifest != "" {
		raw, err := os.ReadFile(attachManifest)
		if err != nil {
			return fmt.Errorf("read %s: %w", attachManifest, err)
		}
		var desktop map[string]any
		if err := json.Unmarshal(raw, &desktop); err != nil {
			return fmt.Errorf("parse %s: %w", attachManifest, err)
		}
		desktop["android"] = artifact
		platforms, _ := desktop["platforms"].(map[string]any)
		if platforms == nil {
			platforms = map[string]any{}
		}
		platforms[target] = artifact
		desktop["platforms"] = platforms
		if err := writeJSON(attachManifest, desktop); err != nil {
			return err
		}
		fmt.Printf("Attached %s entry to %s\n", target, attachManifest)
	}
	return nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	out = append(out, '\n')
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
