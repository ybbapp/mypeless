package mobiledeploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ybbapp/mypeless/internal/updater"
)

const helperDomain = "mypeless/ios-helper/v1\n"
const helperManifestURL = releases + "ios-helper-v1/update-ios-helper.json"
const helperFallbackURL = "https://github.com/" + updater.DefaultGitHubRepo + "/releases/latest/download/update-ios-helper.json"
const maxHelperArchive = 64 << 20
const maxHelperBinary = 128 << 20

type helperManifest struct {
	Schema          int                    `json:"schema"`
	Target          string                 `json:"target"`
	ProtocolVersion int                    `json:"protocolVersion"`
	Version         string                 `json:"version"`
	Tag             string                 `json:"tag"`
	Targets         map[string]helperAsset `json:"targets"`
}

type helperAsset struct {
	URL          string `json:"url"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	BinaryName   string `json:"binaryName"`
	BinarySHA256 string `json:"binarySha256"`
}

type helperEnvelope struct {
	PayloadBase64 string `json:"payloadBase64"`
	Signature     string `json:"signature"`
}

func helperNames(version, target string) (archive, binary string) {
	archive = "mypeless-ios-helper-" + version + "-" + target
	switch target {
	case "darwin-arm64", "darwin-x64":
		return archive + ".tar.gz", "mypeless-ios-helper"
	case "windows-amd64":
		return archive + ".zip", "mypeless-ios-helper.exe"
	}
	return "", ""
}

func helperTarget(goos, arch string) string {
	if goos == "darwin" && arch == "amd64" {
		arch = "x64"
	}
	target := goos + "-" + arch
	if _, binary := helperNames("", target); binary != "" {
		return target
	}
	return ""
}

func helperDigest(raw []byte) [32]byte { return sha256.Sum256(append([]byte(helperDomain), raw...)) }

func hexSHA256(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == strings.ToLower(s)
}

func verifyHelperManifest(data []byte, pub ed25519.PublicKey, target string) (helperManifest, error) {
	var env helperEnvelope
	var m helperManifest
	if len(data) > updater.MaxManifestSize || uniqueJSON(data) != nil || json.Unmarshal(data, &env) != nil {
		return m, ErrArtifact
	}
	raw, err := base64.StdEncoding.DecodeString(env.PayloadBase64)
	digest := helperDigest(raw)
	if err != nil || updater.VerifyDigestSignature(pub, digest[:], env.Signature) != nil || uniqueJSON(raw) != nil || json.Unmarshal(raw, &m) != nil || m.Schema != 1 || m.Target != "ios-helper" || m.ProtocolVersion != 1 || !versionRE.MatchString(m.Version) || len(m.Version) > 64 || olderVersion(m.Version, m.Version) || m.Tag != "ios-helper-v"+m.Version {
		return m, ErrArtifact
	}
	if _, ok := m.Targets[target]; !ok {
		return m, ErrArtifact
	}
	for key, asset := range m.Targets {
		archive, binary := helperNames(m.Version, key)
		if archive == "" || asset.BinaryName != binary || asset.URL != releases+m.Tag+"/"+archive || asset.Size <= 0 || asset.Size > maxHelperArchive || !hexSHA256(asset.SHA256) || !hexSHA256(asset.BinarySHA256) {
			return m, ErrArtifact
		}
	}
	return m, nil
}

func signHelperPayload(m helperManifest, private ed25519.PrivateKey) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	digest := helperDigest(raw)
	return json.MarshalIndent(helperEnvelope{base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(ed25519.Sign(private, digest[:]))}, "", "  ")
}

// BuildIOSHelperManifest signs the three release archives in assetDir.
func BuildIOSHelperManifest(assetDir, version string, private ed25519.PrivateKey, public ed25519.PublicKey) ([]byte, error) {
	if !versionRE.MatchString(version) || len(version) > 64 || olderVersion(version, version) || len(private) != ed25519.PrivateKeySize {
		return nil, ErrInvalid
	}
	m := helperManifest{1, "ios-helper", 1, version, "ios-helper-v" + version, map[string]helperAsset{}}
	for _, target := range []string{"darwin-arm64", "darwin-x64", "windows-amd64"} {
		archive, name := helperNames(version, target)
		data, err := readLimitedFile(filepath.Join(assetDir, archive), maxHelperArchive)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(data)
		binaryHash := sha256.New()
		if err := unpackHelper(bytes.NewReader(data), int64(len(data)), name, binaryHash); err != nil {
			return nil, err
		}
		m.Targets[target] = helperAsset{releases + m.Tag + "/" + archive, int64(len(data)), hex.EncodeToString(hash[:]), name, hex.EncodeToString(binaryHash.Sum(nil))}
	}
	data, err := signHelperPayload(m, private)
	if err != nil {
		return nil, err
	}
	if _, err = verifyHelperManifest(data, public, "darwin-arm64"); err != nil {
		return nil, err
	}
	return data, nil
}

func readLimitedFile(path string, maxSize int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readLimited(file, maxSize)
}
