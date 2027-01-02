package mobiledeploy

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/updater"
)

type HelperSource interface {
	Open(context.Context, string) (io.ReadCloser, error)
}

type githubHelperSource struct{}

func (githubHelperSource) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	return get(ctx, url)
}

type helperManager struct {
	dir, target string
	public      ed25519.PublicKey
	source      HelperSource
	mu          sync.Mutex
}

type helperPointer struct {
	Version         string `json:"version"`
	Target          string `json:"target"`
	BinarySHA256    string `json:"binarySha256"`
	ProtocolVersion int    `json:"protocolVersion"`
}

func readLimited(r io.Reader, maxSize int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxSize+1))
	if err != nil || int64(len(b)) > maxSize {
		return nil, ErrArtifact
	}
	return b, nil
}

func unpackHelper(data io.ReaderAt, length int64, name string, out io.Writer) error {
	copyFile := func(r io.Reader, size int64) error {
		if size <= 0 || size > maxHelperBinary {
			return ErrArtifact
		}
		n, err := io.Copy(out, io.LimitReader(r, size+1))
		if err != nil || n != size {
			return ErrArtifact
		}
		return nil
	}
	if name == "mypeless-ios-helper.exe" {
		archive, err := zip.NewReader(data, length)
		if err != nil || len(archive.File) != 1 {
			return ErrArtifact
		}
		entry := archive.File[0]
		if entry.Name != name || !entry.Mode().IsRegular() || entry.UncompressedSize64 > maxHelperBinary {
			return ErrArtifact
		}
		r, err := entry.Open()
		if err != nil {
			return ErrArtifact
		}
		defer r.Close()
		return copyFile(r, int64(entry.UncompressedSize64))
	}
	section := io.NewSectionReader(data, 0, length)
	compressed := bufio.NewReader(section)
	r, err := gzip.NewReader(compressed)
	if err != nil {
		return ErrArtifact
	}
	defer r.Close()
	r.Multistream(false)
	stream := &io.LimitedReader{R: r, N: maxHelperBinary + 1<<20}
	archive := tar.NewReader(stream)
	header, err := archive.Next()
	if err != nil || header.Name != name || header.Typeflag != tar.TypeReg {
		return ErrArtifact
	}
	for key := range header.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return ErrArtifact
		}
	}
	if err := copyFile(archive, header.Size); err != nil {
		return err
	}
	if _, err := archive.Next(); !errors.Is(err, io.EOF) {
		return ErrArtifact
	}
	var padding [4096]byte
	for {
		n, err := stream.Read(padding[:])
		for _, value := range padding[:n] {
			if value != 0 {
				return ErrArtifact
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return ErrArtifact
		}
	}
	_, trailing := compressed.Peek(1)
	if stream.N <= 0 || trailing != io.EOF {
		return ErrArtifact
	}
	return nil
}

func (m *helperManager) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	r, err := m.source.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readLimited(r, limit)
}

func (m *helperManager) download(ctx context.Context, path string, asset helperAsset, progress func(int)) (*os.File, error) {
	r, err := m.source.Open(ctx, asset.URL)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, ErrStore
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(&helperProgressReader{Reader: r, size: asset.Size, progress: progress}, asset.Size+1))
	if err != nil || n != asset.Size || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
		_ = f.Close()
		return nil, ErrArtifact
	}
	return f, nil
}

type helperProgressReader struct {
	io.Reader
	size, read int64
	last       int
	progress   func(int)
}

func (r *helperProgressReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.read += int64(n)
	if percent := int(min(100, r.read*100/r.size)); percent > r.last {
		r.last = percent
		r.progress(percent)
	}
	return n, err
}

func (m *helperManager) validated(pointerName string) (string, helperPointer) {
	var p helperPointer
	versions := filepath.Join(m.dir, "versions")
	for _, path := range []string{m.dir, versions} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() || !privateMode(info) {
			return "", p
		}
	}
	b, err := readLimitedFile(filepath.Join(m.dir, pointerName), 4096)
	if err != nil || uniqueJSON(b) != nil || json.Unmarshal(b, &p) != nil || p.Target != m.target || !versionRE.MatchString(p.Version) || len(p.Version) > 64 || p.ProtocolVersion != 1 {
		return "", p
	}
	dir := filepath.Join(versions, p.Version)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !privateMode(info) {
		return "", p
	}
	data, err := readLimitedFile(filepath.Join(dir, "manifest.json"), updater.MaxManifestSize)
	if err != nil {
		return "", p
	}
	manifest, err := verifyHelperManifest(data, m.public, m.target)
	asset := manifest.Targets[m.target]
	if err != nil || p.Version != manifest.Version || p.BinarySHA256 != asset.BinarySHA256 {
		return "", p
	}
	path := filepath.Join(dir, asset.BinaryName)
	f, err := os.Lstat(path)
	if err != nil || !f.Mode().IsRegular() || !privateMode(f) || f.Size() <= 0 || f.Size() > maxHelperBinary {
		return "", p
	}
	file, err := os.Open(path)
	if err != nil {
		return "", p
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, maxHelperBinary+1))
	if err != nil || n != f.Size() || hex.EncodeToString(hash.Sum(nil)) != p.BinarySHA256 {
		return "", p
	}
	return path, p
}

func (m *helperManager) cached() (string, helperPointer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cachedLocked()
}

func (m *helperManager) cachedLocked() (string, helperPointer) {
	if path, pointer := m.validated("current.json"); path != "" {
		return path, pointer
	}
	return m.validated("prev.json")
}

func (m *helperManager) ensure(ctx context.Context, status func(HelperStatus)) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.target == "" {
		return "", ErrUnsupported
	}
	local, old := m.cachedLocked()
	ready := func(path, version string) (string, error) {
		status(HelperStatus{State: "ready", Version: version, Progress: 100})
		return path, nil
	}
	fallback := func(err error) (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if local != "" {
			return ready(local, old.Version)
		}
		status(HelperStatus{State: "error", ErrorKey: errorKey(err)})
		return "", err
	}
	status(HelperStatus{State: "downloading"})
	data, err := m.fetch(ctx, helperManifestURL, updater.MaxManifestSize)
	if errors.Is(err, ErrOffline) {
		data, err = m.fetch(ctx, helperFallbackURL, updater.MaxManifestSize)
	}
	if err != nil {
		return fallback(err)
	}
	manifest, err := verifyHelperManifest(data, m.public, m.target)
	if err != nil {
		return fallback(err)
	}
	asset := manifest.Targets[m.target]
	if local != "" && (manifest.Version == old.Version || olderVersion(manifest.Version, old.Version) || !olderVersion(old.Version, manifest.Version)) {
		return ready(local, old.Version)
	}
	versions := filepath.Join(m.dir, "versions")
	for _, dir := range []string{m.dir, versions} {
		if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return fallback(ErrStore)
		}
		if f, err := os.Lstat(dir); err != nil || !f.IsDir() || !privateMode(f) {
			return fallback(ErrStore)
		}
	}
	staging, err := os.MkdirTemp(versions, ".helper-")
	if err != nil {
		return fallback(ErrStore)
	}
	defer os.RemoveAll(staging)
	archivePath := filepath.Join(staging, "archive")
	archive, err := m.download(ctx, archivePath, asset, func(progress int) {
		status(HelperStatus{State: "downloading", Version: manifest.Version, Progress: progress})
	})
	if err != nil {
		return fallback(err)
	}
	defer archive.Close()
	status(HelperStatus{State: "verifying", Version: manifest.Version, Progress: 100})
	path := filepath.Join(staging, asset.BinaryName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return fallback(ErrStore)
	}
	binaryHash := sha256.New()
	err = unpackHelper(archive, asset.Size, asset.BinaryName, io.MultiWriter(file, binaryHash))
	closeErr := errors.Join(file.Sync(), file.Close())
	if err != nil || closeErr != nil || hex.EncodeToString(binaryHash.Sum(nil)) != asset.BinarySHA256 {
		return fallback(ErrArtifact)
	}
	if archive.Close() != nil || os.Remove(archivePath) != nil {
		return fallback(ErrStore)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = checkHelperVersion(checkCtx, path, manifest.Version)
	cancel()
	if err != nil {
		return fallback(err)
	}
	if err = atomicWrite(filepath.Join(staging, "manifest.json"), data); err != nil {
		return fallback(ErrStore)
	}
	dest := filepath.Join(versions, manifest.Version)
	if os.RemoveAll(dest) != nil || os.Rename(staging, dest) != nil {
		return fallback(ErrStore)
	}
	if local != "" && m.writePointer("prev.json", old) != nil {
		return fallback(ErrStore)
	}
	if atomicWrite(filepath.Join(m.dir, "manifest.json"), data) != nil || m.writePointer("current.json", helperPointer{manifest.Version, m.target, asset.BinarySHA256, 1}) != nil {
		return fallback(ErrStore)
	}
	entries, _ := os.ReadDir(versions)
	for _, entry := range entries {
		if versionRE.MatchString(entry.Name()) && entry.Name() != manifest.Version && entry.Name() != old.Version {
			_ = os.RemoveAll(filepath.Join(versions, entry.Name()))
		}
	}
	return ready(filepath.Join(dest, asset.BinaryName), manifest.Version)
}

func (m *helperManager) writePointer(name string, ptr helperPointer) error {
	b, err := json.Marshal(ptr)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(m.dir, name), b)
}
