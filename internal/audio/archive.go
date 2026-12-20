package audio

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ArchiveStore encodes and stores lossless history audio files inside Dir.
type ArchiveStore struct {
	Dir string
	Now func() time.Time
}

// NewArchiveStore creates a history audio archive rooted at dir.
func NewArchiveStore(dir string) *ArchiveStore {
	return &ArchiveStore{Dir: strings.TrimSpace(dir)}
}

// Save encodes buf into a lossless audio file inside s.Dir and returns its path.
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
	name := fmt.Sprintf("%s-%s.caf", now().UTC().Format("20060102-150405.000"), randomHex(8))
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

// Core Audio Format uses 64-bit chunk lengths, so long recordings need no
// RIFF size limit. Header fields are big endian, float PCM is little endian.
func cafHeader(format domain.AudioFormat, bytes int64) [68]byte {
	var h [68]byte
	copy(h[:], "caff")
	be := binary.BigEndian
	be.PutUint16(h[4:], 1)
	copy(h[8:], "desc")
	be.PutUint64(h[12:], 32)
	be.PutUint64(h[20:], math.Float64bits(float64(format.SampleRate)))
	copy(h[28:], "lpcm")
	be.PutUint32(h[32:], 3) // float | little endian
	be.PutUint32(h[36:], uint32(4*format.Channels))
	be.PutUint32(h[40:], 1)
	be.PutUint32(h[44:], uint32(format.Channels))
	be.PutUint32(h[48:], 32)
	copy(h[52:], "data")
	be.PutUint64(h[56:], uint64(bytes+4)) // includes edit count
	return h
}

func encodeArchiveFile(ctx context.Context, path string, buf domain.AudioBuffer) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	header := cafHeader(buf.Format, int64(len(buf.Samples))*4)
	if _, err = f.Write(header[:]); err != nil {
		return err
	}
	for len(buf.Samples) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(len(buf.Samples), 16384)
		if err := binary.Write(f, binary.LittleEndian, buf.Samples[:n]); err != nil {
			return err
		}
		buf.Samples = buf.Samples[n:]
	}
	return f.Close()
}

// Load accepts local history files only. Reject partial writes before sending
// any samples to the selected recognizer.
func (s *ArchiveStore) Load(ctx context.Context, path string) (domain.AudioBuffer, error) {
	var buf domain.AudioBuffer
	if err := ctx.Err(); err != nil {
		return buf, err
	}
	if s == nil || s.Dir == "" || filepath.Dir(path) != filepath.Clean(s.Dir) {
		return buf, domain.ErrInvalidConfig
	}
	info, err := os.Lstat(path)
	if err != nil {
		return buf, err
	}
	if !info.Mode().IsRegular() {
		return buf, domain.ErrInvalidConfig
	}
	if filepath.Ext(path) != ".caf" {
		return loadLegacyArchive(ctx, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return buf, err
	}
	defer f.Close()
	var h [68]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return buf, err
	}
	size := info.Size() - int64(len(h))
	rate := int(math.Float64frombits(binary.BigEndian.Uint64(h[20:])))
	channels := int(binary.BigEndian.Uint32(h[44:]))
	buf.Format = domain.AudioFormat{SampleRate: rate, Channels: channels}
	if rate <= 0 || channels <= 0 || size <= 0 || size%(4*int64(channels)) != 0 || h != cafHeader(buf.Format, size) {
		return buf, domain.ErrInvalidConfig
	}
	buf.Samples = make([]float32, size/4)
	for offset := 0; offset < len(buf.Samples); offset += 16384 {
		if err := ctx.Err(); err != nil {
			return domain.AudioBuffer{}, err
		}
		if err := binary.Read(f, binary.LittleEndian, buf.Samples[offset:min(offset+16384, len(buf.Samples))]); err != nil {
			return domain.AudioBuffer{}, err
		}
	}
	buf.Duration = time.Duration(float64(len(buf.Samples)) / float64(rate) / float64(channels) * float64(time.Second))
	return buf, nil
}
