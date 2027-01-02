package mobiledeploy

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type testHelperSource map[string][]byte

func (s testHelperSource) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b, ok := s[url]; ok {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	return nil, ErrOffline
}

func testHelperArchive(t *testing.T, name string, binary []byte, zipped bool) []byte {
	t.Helper()
	var b bytes.Buffer
	if zipped {
		z := zip.NewWriter(&b)
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(binary); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0700, Size: int64(len(binary)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(binary); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}

func testHelperManifest(t *testing.T, version, target, entry string, binary []byte, private ed25519.PrivateKey, source testHelperSource) (helperManifest, []byte) {
	t.Helper()
	archiveName, binaryName := helperNames(version, target)
	if entry == "" {
		entry = binaryName
	}
	archive := testHelperArchive(t, entry, binary, target == "windows-amd64")
	tag := "ios-helper-v" + version
	url := releases + tag + "/" + archiveName
	aHash, bHash := sha256.Sum256(archive), sha256.Sum256(binary)
	m := helperManifest{1, "ios-helper", 1, version, tag, map[string]helperAsset{target: {url, int64(len(archive)), hex.EncodeToString(aHash[:]), binaryName, hex.EncodeToString(bHash[:])}}}
	data, err := signHelperPayload(m, private)
	if err != nil {
		t.Fatal(err)
	}
	source[url], source[helperManifestURL] = archive, data
	return m, data
}

func TestHelperManifestAndArchives(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"darwin-arm64", "darwin-x64", "windows-amd64"} {
		t.Run(target, func(t *testing.T) {
			source := testHelperSource{}
			binary := []byte("test executable")
			m, data := testHelperManifest(t, "1.2.3", target, "", binary, priv, source)
			if _, err := verifyHelperManifest(data, pub, target); err != nil {
				t.Fatal(err)
			}
			asset := m.Targets[target]
			var out bytes.Buffer
			if err := unpackHelper(bytes.NewReader(source[asset.URL]), asset.Size, asset.BinaryName, &out); err != nil || !bytes.Equal(out.Bytes(), binary) {
				t.Fatalf("archive read: %v", err)
			}
			pathTraversal := testHelperArchive(t, "../"+asset.BinaryName, binary, target == "windows-amd64")
			if err := unpackHelper(bytes.NewReader(pathTraversal), int64(len(pathTraversal)), asset.BinaryName, io.Discard); !errors.Is(err, ErrArtifact) {
				t.Fatal("accepted traversal", err)
			}
			var env helperEnvelope
			if err := json.Unmarshal(data, &env); err != nil {
				t.Fatal(err)
			}
			raw, err := base64.StdEncoding.DecodeString(env.PayloadBase64)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(append([]byte(domain), raw...))
			env.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, digest[:]))
			if _, err := verifyHelperManifest(mustJSON(t, env), pub, target); !errors.Is(err, ErrArtifact) {
				t.Fatal("accepted template domain signature", err)
			}
			asset.URL = "https://example.com/" + m.Tag + "/archive"
			m.Targets[target] = asset
			foreign, err := signHelperPayload(m, priv)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := verifyHelperManifest(foreign, pub, target); !errors.Is(err, ErrArtifact) {
				t.Fatal("accepted untrusted URL", err)
			}
		})
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHelperManagerUpgradeRollbackAndOffline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an executable shell fixture")
	}
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	source := testHelperSource{}
	m := helperManager{dir: filepath.Join(t.TempDir(), "ios-helper"), target: "darwin-arm64", public: pub, source: source}
	binary := func(version string) []byte {
		return []byte(fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '{\"helperVersion\":\"%s\",\"protocolVersion\":1}'\n", version))
	}
	publish := func(version, reported string) helperManifest {
		manifest, _ := testHelperManifest(t, version, m.target, "", binary(reported), priv, source)
		return manifest
	}
	ensure := func(want string) string {
		t.Helper()
		var status HelperStatus
		path, err := m.ensure(ctx, func(s HelperStatus) { status = s })
		if err != nil || status.State != "ready" || status.Version != want || filepath.Base(filepath.Dir(path)) != want {
			t.Fatalf("ensure returned %q, %+v, %v", path, status, err)
		}
		return path
	}
	publish("1.0.0", "1.0.0")
	first := ensure("1.0.0")
	publish("1.1.0", "1.1.0")
	second := ensure("1.1.0")
	publish("1.0.0", "1.0.0")
	ensure("1.1.0")
	bad := publish("1.2.0", "1.2.0")
	source[bad.Targets[m.target].URL][8] ^= 1
	ensure("1.1.0")
	publish("1.2.0", "0.0.0")
	ensure("1.1.0")
	if _, err := os.Stat(filepath.Join(m.dir, "versions", "1.2.0")); !os.IsNotExist(err) {
		t.Fatal("failed self-check left a version behind", err)
	}
	if err := os.WriteFile(second, []byte("tampered"), 0700); err != nil {
		t.Fatal(err)
	}
	if path, _ := m.cached(); path != first {
		t.Fatalf("did not roll back before execution: %s", path)
	}
	delete(source, helperManifestURL)
	if path := ensure("1.0.0"); path != first {
		t.Fatal("offline cache lookup did not return prev")
	}
}

func TestHelperManagerRejectsBadDownloadWithoutCache(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, damage := range []string{"archive", "binary", "traversal"} {
		t.Run(damage, func(t *testing.T) {
			source := testHelperSource{}
			m := helperManager{dir: filepath.Join(t.TempDir(), "ios-helper"), target: "windows-amd64", public: pub, source: source}
			entry := ""
			if damage == "traversal" {
				entry = "../mypeless-ios-helper.exe"
			}
			manifest, _ := testHelperManifest(t, "1.0.0", m.target, entry, []byte("binary"), priv, source)
			asset := manifest.Targets[m.target]
			if damage == "archive" {
				source[asset.URL][0] ^= 1
			}
			if damage == "binary" {
				asset.BinarySHA256 = asset.SHA256
				manifest.Targets[m.target] = asset
				data, err := signHelperPayload(manifest, priv)
				if err != nil {
					t.Fatal(err)
				}
				source[helperManifestURL] = data
			}
			if _, err := m.ensure(context.Background(), func(HelperStatus) {}); !errors.Is(err, ErrArtifact) {
				t.Fatal("accepted damaged download", err)
			}
		})
	}
}
