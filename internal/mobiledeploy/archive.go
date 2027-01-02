package mobiledeploy

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func extractedIOSRoot(dir string, a Artifact, c Channel, p plan) (string, error) {
	if err := extract(a.Path, dir); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "Payload"))
	expected := "Mypeless Remote.app"
	if c == Dev {
		expected = "Mypeless Remote Beta.app"
	}
	if err != nil || len(entries) != 1 || !entries[0].IsDir() || entries[0].Name() != expected {
		return "", ErrArtifact
	}
	root := filepath.Join(dir, "Payload", expected)
	if err := p.prune(root, a.Components); err != nil {
		return "", err
	}
	return root, nil
}

// Extract only into a new private tree. Account for implicit directories too.
func extract(file, dir string) error {
	z, e := zip.OpenReader(file)
	if e != nil {
		return e
	}
	defer z.Close()
	if len(z.File) > 10000 {
		return ErrArtifact
	}
	names := map[string]string{}
	seen := map[string]bool{}
	remaining := uint64(1 << 30)
	fold := cases.Fold()
	for _, f := range z.File {
		n := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(n) || !filepath.IsLocal(filepath.FromSlash(n)) || strings.ContainsAny(n, "\\:\x00") || !strings.HasPrefix(n+"/", "Payload/") || (!f.Mode().IsRegular() && !f.Mode().IsDir()) || seen[n] || f.UncompressedSize64 > remaining {
			return ErrArtifact
		}
		seen[n] = true
		remaining -= f.UncompressedSize64
		for part := n; part != "."; part = path.Dir(part) {
			if strings.TrimRight(path.Base(part), " .") != path.Base(part) {
				return ErrArtifact
			}
			key := fold.String(norm.NFC.String(part))
			if prev := names[key]; prev != "" && prev != part {
				return ErrArtifact
			}
			names[key] = part
		}
		target := filepath.Join(dir, n)
		if f.Mode().IsDir() {
			if e = os.MkdirAll(target, 0700); e != nil {
				return e
			}
			continue
		}
		if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
			return e
		}
		if e = expand(f, target); e != nil {
			return e
		}
	}
	return nil
}

func expand(f *zip.File, path string) error {
	r, e := f.Open()
	if e != nil {
		return e
	}
	defer r.Close()
	out, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|f.Mode()&0100)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, io.LimitReader(r, int64(f.UncompressedSize64)+1))
	closeErr := out.Close()
	if e != nil || n != int64(f.UncompressedSize64) {
		return ErrArtifact
	}
	return closeErr
}
