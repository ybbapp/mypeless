package mobiledeploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/updater"
)

const domain = "mypeless/ios-template/v1\n"
const releases = "https://github.com/" + updater.DefaultGitHubRepo + "/releases/download/"

type Component = string
type manifest struct {
	Schema                    int
	Target                    string
	Channel                   Channel
	Version, Tag, URL, SHA256 string
	BuildNumber               json.Number
	Size                      int64
	Components                []Component
}

var versionRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+){2}$`)

func uniqueJSON(data []byte) error {
	if !utf8.Valid(data) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var read func(int) error
	read = func(depth int) error {
		if depth > 64 {
			return ErrInvalid
		}
		v, e := d.Token()
		if e != nil {
			return e
		}
		if v != json.Delim('{') && v != json.Delim('[') {
			return nil
		}
		seen := map[string]bool{}
		for d.More() {
			if v == json.Delim('{') {
				key, e := d.Token()
				k, ok := key.(string)
				k = strings.ToLower(k)
				if !ok || e != nil || seen[k] {
					return ErrInvalid
				}
				seen[k] = true
			}
			if read(depth+1) != nil {
				return ErrInvalid
			}
		}
		_, e = d.Token()
		return e
	}
	if read(0) != nil {
		return ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrInvalid
	}
	return nil
}

func verifyManifest(data []byte, pub ed25519.PublicKey, c Channel) (manifest, error) {
	var env struct{ PayloadBase64, Signature string }
	var m manifest
	if len(data) > updater.MaxManifestSize || uniqueJSON(data) != nil || json.Unmarshal(data, &env) != nil {
		return m, ErrArtifact
	}
	raw, e := base64.StdEncoding.DecodeString(env.PayloadBase64)
	digest := sha256.Sum256(append([]byte(domain), raw...))
	if e != nil || updater.VerifyDigestSignature(pub, digest[:], env.Signature) != nil || uniqueJSON(raw) != nil || json.Unmarshal(raw, &m) != nil {
		return m, ErrArtifact
	}
	build, buildErr := strconv.Atoi(string(m.BuildNumber))
	hash, e := hex.DecodeString(m.SHA256)
	if buildErr != nil || e != nil || len(hash) != 32 || build <= 0 || m.Schema != 1 || m.Target != "ios-unsigned" || m.Channel != c || !versionRE.MatchString(m.Version) || m.Tag != "v"+m.Version || m.Size <= 0 || m.Size > 512<<20 || m.URL != releases+m.Tag+"/mypeless-remote-"+m.Version+"-unsigned.ipa" || !componentsValid(m.Components, c) {
		return m, ErrArtifact
	}
	return m, nil
}
