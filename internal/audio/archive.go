package audio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	archiveSampleRate = 16000
	archiveBitRate    = 24000 // 24 kbps mono AAC (~3 KB/sec, ~10x smaller than 16 kHz WAV)
)

// ArchiveStore encodes and stores compact history audio files inside Dir.
type ArchiveStore struct {
	Dir string
	Now func() time.Time
}

// NewArchiveStore creates a history audio archive rooted at dir.
func NewArchiveStore(dir string) *ArchiveStore {
	return &ArchiveStore{Dir: strings.TrimSpace(dir)}
}

// Save encodes buf into a compact audio file inside s.Dir and returns its path.
func (s *ArchiveStore) Save(ctx context.Context, buf domain.AudioBuffer) (string, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return "", fmt.Errorf("%w: empty audio archive directory", domain.ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validateAudioBuffer(buf); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", fmt.Errorf("create audio archive directory: %w", err)
	}

	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	name := fmt.Sprintf("%s-%s%s", now().UTC().Format("20060102-150405.000"), randomHex(4), archiveExtension())
	finalPath := filepath.Join(s.Dir, name)
	tmpPath := filepath.Join(s.Dir, "."+name+".tmp")
	_ = os.Remove(tmpPath)

	if err := encodeArchiveFile(ctx, tmpPath, buf); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("commit archived audio: %w", err)
	}
	return finalPath, nil
}

func validateAudioBuffer(buf domain.AudioBuffer) error {
	if len(buf.Samples) == 0 {
		return domain.ErrNoSpeech
	}
	if buf.Format.SampleRate <= 0 || buf.Format.Channels <= 0 || len(buf.Samples)%buf.Format.Channels != 0 {
		return fmt.Errorf("%w: invalid PCM format", domain.ErrInvalidConfig)
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b)
}
