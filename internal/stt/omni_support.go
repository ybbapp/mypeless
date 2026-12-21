package stt

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type managedInstanceMeta struct {
	PID          int    `json:"pid"`
	Generation   uint64 `json:"generation"`
	InstanceID   string `json:"instanceId"`
	Channel      string `json:"channel"`
	ManagedDir   string `json:"managedDir"`
	StartedAt    int64  `json:"startedAtUnixNano"`
	ProcessStart string `json:"processStart,omitempty"`
	Port         int    `json:"port"`
}

var initialProcessHome = func() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return resolveCleanPath(home)
}()

func resolveCleanPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if eval, err := filepath.EvalSymlinks(clean); err == nil {
		return eval
	}
	// Resolve longest existing ancestor so non-existent leaf paths under /var -> /private/var match.
	var suffix []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(suffix)+1)
			parts = append(parts, eval)
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return filepath.Join(parts...)
		}
	}
}

func isPathWithin(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isTestTempPath(resolvedPath string) bool {
	if resolvedPath == "" {
		return false
	}
	candidates := []string{resolveCleanPath(os.TempDir()), resolveCleanPath("/tmp")}
	for _, root := range candidates {
		if root != "" && isPathWithin(root, resolvedPath) && resolvedPath != root {
			return true
		}
	}
	return false
}

func newInstanceID() string {
	var id [12]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func writePrivateJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if !filepath.IsAbs(dir) {
		return errors.New("sglang-omni: missing home directory")
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".omni-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func isDialConnRefused(err error) bool {
	if err == nil || !errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Op == "" || opErr.Op == "dial"
	}
	return true
}

func extractOmniErrorDetail(raw []byte) string {
	var payload struct {
		Detail string `json:"detail"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	msg := strings.TrimSpace(payload.Detail)
	if msg == "" && payload.Error != nil {
		msg = strings.TrimSpace(payload.Error.Message)
	}
	if msg == "" {
		return ""
	}
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) > 240 {
		msg = string(runes[:240]) + "..."
	}
	return msg
}
