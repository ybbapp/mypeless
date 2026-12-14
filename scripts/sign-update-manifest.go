//go:build ignore

// sign-update-manifest updates an existing MyGo update-<target>.json manifest
// after post-build bundle steps (such as embedding and signing a helper binary)
// recreate the .tar.gz archive. It recomputes the archive size and Ed25519
// signature over the archive's SHA-256 digest and verifies it against the
// configured public key.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintf(os.Stderr, "usage: go run scripts/sign-update-manifest.go <manifest.json> <archive.tar.gz> <mygo.json>\n")
		os.Exit(2)
	}
	manifestPath, archivePath, configPath := os.Args[1], os.Args[2], os.Args[3]

	rawPriv := strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY"))
	if rawPriv == "" {
		fmt.Fprintln(os.Stderr, "MYGO_UPDATER_PRIVATE_KEY is empty")
		os.Exit(1)
	}
	privBytes, err := base64.StdEncoding.DecodeString(rawPriv)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		fmt.Fprintf(os.Stderr, "invalid MYGO_UPDATER_PRIVATE_KEY (decoded len=%d, err=%v)\n", len(privBytes), err)
		os.Exit(1)
	}
	priv := ed25519.PrivateKey(privBytes)

	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s: %v\n", configPath, err)
		os.Exit(1)
	}
	var cfg struct {
		Updates struct {
			PublicKey string `json:"publicKey"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "parse %s: %v\n", configPath, err)
		os.Exit(1)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.Updates.PublicKey))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		fmt.Fprintf(os.Stderr, "invalid updates.publicKey in %s\n", configPath)
		os.Exit(1)
	}
	pub := ed25519.PublicKey(pubBytes)

	f, err := os.Open(archivePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open %s: %v\n", archivePath, err)
		os.Exit(1)
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash %s: %v\n", archivePath, err)
		os.Exit(1)
	}
	digest := h.Sum(nil)
	sig := ed25519.Sign(priv, digest)
	if !ed25519.Verify(pub, digest, sig) {
		fmt.Fprintln(os.Stderr, "signature does not match updates.publicKey in mygo.json")
		os.Exit(1)
	}

	mBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s: %v\n", manifestPath, err)
		os.Exit(1)
	}
	var manifest map[string]any
	if err := json.Unmarshal(mBytes, &manifest); err != nil {
		fmt.Fprintf(os.Stderr, "parse %s: %v\n", manifestPath, err)
		os.Exit(1)
	}
	manifest["size"] = size
	manifest["signature"] = base64.StdEncoding.EncodeToString(sig)
	// Clear pre-helper deltas so updaters pull the complete re-packed archive cleanly.
	delete(manifest, "deltas")

	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode manifest: %v\n", err)
		os.Exit(1)
	}
	out = append(out, '\n')
	if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", manifestPath, err)
		os.Exit(1)
	}
	fmt.Printf("Re-signed %s for %s (%d bytes, verified against mygo.json publicKey)\n", manifestPath, archivePath, size)
}
