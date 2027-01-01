package mobiledeploy

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/updater"
)

func TestSignedTemplate(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	raw := []byte(`{"schema":1,"target":"ios-unsigned","channel":"release","version":"1.2.3","buildNumber":"3224","tag":"v1.2.3","url":"` + releases + `v1.2.3/mypeless-remote-1.2.3-unsigned.ipa","size":42,"sha256":"` + strings.Repeat("f", 64) + `","components":["host","keyboard"]}`)
	hash := sha256.Sum256(append([]byte(domain), raw...))
	envelope := map[string]string{"payloadBase64": base64.StdEncoding.EncodeToString(raw), "signature": updater.SignDigest(priv, hash[:])}
	data, _ := json.Marshal(envelope)
	if _, e := verifyManifest(data, pub, Release); e != nil {
		t.Fatal(e)
	}
	if _, e := verifyManifest(data, pub, Dev); e == nil {
		t.Fatal("cross channel")
	}
	envelope["payloadBase64"] = base64.StdEncoding.EncodeToString(append(raw, ' '))
	data, _ = json.Marshal(envelope)
	if _, e := verifyManifest(data, pub, Release); e == nil {
		t.Fatal("tampered")
	}
	if uniqueJSON([]byte(`{"a":{"b":1,"b":2}}`)) == nil {
		t.Fatal("duplicate key")
	}
}

func TestZipSlip(t *testing.T) {
	for _, paths := range [][]string{{"Payload/../../evil"}, {"/abs"}, {"Payload/A", "Payload/a"}, {"Payload/link"}, {"Payload/é", "Payload/é"}} {
		file := filepath.Join(t.TempDir(), "test.zip")
		f, e := os.Create(file)
		if e != nil {
			t.Fatal(e)
		}
		z := zip.NewWriter(f)
		for _, n := range paths {
			h := &zip.FileHeader{Name: n}
			if n == "Payload/link" {
				h.SetMode(os.ModeSymlink | 0777)
			}
			if _, e = z.CreateHeader(h); e != nil {
				t.Fatal(e)
			}
		}
		z.Close()
		f.Close()
		if extract(file, t.TempDir()) == nil {
			t.Fatal(paths)
		}
	}
}
