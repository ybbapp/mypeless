package sync

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/native"
)

type FS struct {
	dir      string
	download func(string) error
}

func (folder *FS) request(path string) error {
	download := folder.download
	if download == nil {
		if folder.dir != "" || os.Getenv("MYPELESS_SYNC_DIR") != "" {
			return nil
		}
		download = native.DownloadICloudItem
	}
	if download(path) != nil {
		return domain.ErrSyncDownloadFailed
	}
	return nil
}

func NewFS(dir string) *FS { return &FS{dir: dir} }

func (folder *FS) RootPath() string {
	if folder.dir != "" {
		return folder.dir
	}
	if override := os.Getenv("MYPELESS_SYNC_DIR"); override != "" {
		return override
	}
	if buildinfo.IsBeta() {
		return ""
	}
	if path := os.Getenv("MYPELESS_DB_PATH"); path != "" {
		base, err := os.UserConfigDir()
		if err != nil || path != filepath.Join(base, "Mypeless", "mypeless.db") {
			return ""
		}
	}
	path, _ := native.ICloudDrivePath()
	return path
}

func (folder *FS) open(name string, create bool) (*os.Root, error) {
	path := folder.RootPath()
	if path == "" {
		return nil, ErrUnavailable
	}
	if !fs.ValidPath(name) || name != "v1" && !strings.HasPrefix(name, "v1/") {
		return nil, ErrInvalid
	}
	if folder.dir != "" || os.Getenv("MYPELESS_SYNC_DIR") != "" {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	} else if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	prefix := ""
	for part := range strings.SplitSeq(name, "/") {
		prefix = filepath.Join(prefix, part)
		info, err = root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			if _, placeholder := root.Lstat(filepath.Join(filepath.Dir(prefix), "."+part+".icloud")); placeholder == nil {
				root.Close()
				return nil, ErrDownloading
			}
			if !create || prefix == name {
				break
			}
			if err = root.Mkdir(prefix, 0700); err == nil {
				continue
			}
		}
		if err != nil {
			root.Close()
			return nil, err
		}
		if !info.IsDir() && (prefix != name || !info.Mode().IsRegular()) {
			root.Close()
			return nil, ErrInvalid
		}
	}
	return root, nil
}

func (folder *FS) List(ctx context.Context) ([]string, error) {
	root, err := folder.open("v1", false)
	if errors.Is(err, ErrDownloading) {
		if requestErr := folder.request(filepath.Join(folder.RootPath(), "v1")); requestErr != nil {
			return nil, requestErr
		}
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var files []string
	err = fs.WalkDir(root.FS(), "v1", func(path string, item fs.DirEntry, err error) error {
		if path == "v1" && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if item.IsDir() {
			if strings.Count(path, "/") > 2 {
				return ErrInvalid
			}
			return nil
		}
		if !item.Type().IsRegular() {
			return ErrInvalid
		}
		if strings.HasSuffix(path, ".icloud") {
			name := strings.TrimPrefix(strings.TrimSuffix(item.Name(), ".icloud"), ".")
			if name != "" && name != ".." && name != "." {
				if err := folder.request(filepath.Join(root.Name(), filepath.Dir(path), name)); err != nil {
					return err
				}
			}
			files = append(files, path)
			return nil
		}
		if !strings.HasPrefix(item.Name(), ".") {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

func (folder *FS) Read(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := folder.open(name, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return limited(file)
}

func limited(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if len(data) > maxBytes {
		return nil, ErrInvalid
	}
	return data, err
}

func (folder *FS) Publish(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > maxBytes {
		return ErrInvalid
	}
	root, err := folder.open(name, true)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := "." + uuid.NewString() + ".tmp"
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return publishExclusive(dir, tmp, filepath.Base(name))
}
