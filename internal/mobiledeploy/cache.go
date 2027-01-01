package mobiledeploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ybbapp/mypeless/internal/updater"
)

var hashRE = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)

func verified(path string, size int64, hash string, apk *updater.AndroidArtifact) bool {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, size+1))
	if e != nil || n != size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), hash) {
		return false
	}
	if apk != nil {
		pub, e := updater.ParsePublicKey(updater.DefaultPublicKey)
		return e == nil && updater.VerifyAndroidPayload(pub, h.Sum(nil), n, apk) == nil
	}
	return true
}

func download(ctx context.Context, url string, a Artifact, size int64, apk *updater.AndroidArtifact) error {
	if !hashRE.MatchString(a.SHA256) {
		return ErrArtifact
	}
	if verified(a.Path, size, a.SHA256, apk) {
		return nil
	}
	r, e := get(ctx, url)
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.CreateTemp(filepath.Dir(a.Path), "download-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	n, e := io.Copy(f, io.LimitReader(r, size+1))
	if f.Close() != nil || e != nil || n != size || !verified(f.Name(), size, a.SHA256, apk) {
		return ErrArtifact
	}
	return os.Rename(f.Name(), a.Path)
}
