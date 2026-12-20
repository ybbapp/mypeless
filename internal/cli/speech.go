package cli

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"path/filepath"
	"time"

	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pipeline"
)

func (c invocation) speech() bool {
	return c.Name == "dictate" || c.Name == "listen" || c.Name == "transcribe"
}

func (c invocation) timeout() time.Duration {
	if c.speech() {
		return c.duration + 5*time.Minute
	}
	return timeout
}

// Decode using the caller's file permissions. The desktop never opens paths
// supplied over IPC. Wait for the server to finish parsing JSON before sending
// binary samples so the JSON decoder cannot read ahead into the clip.
func sendClip(ctx context.Context, conn net.Conn, path string) error {
	var ready [1]byte
	if _, err := io.ReadFull(conn, ready[:]); err != nil || ready[0] != 1 {
		return domain.ErrInvalidConfig
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	buf, err := audio.NewArchiveStore(filepath.Dir(path)).Load(ctx, path)
	if err != nil {
		return err
	}
	header := [3]uint64{uint64(buf.Format.SampleRate), uint64(buf.Format.Channels), uint64(len(buf.Samples))}
	if err := binary.Write(conn, binary.LittleEndian, header); err != nil {
		return err
	}
	for offset := 0; offset < len(buf.Samples); offset += 16384 {
		if err := binary.Write(conn, binary.LittleEndian, buf.Samples[offset:min(offset+16384, len(buf.Samples))]); err != nil {
			return err
		}
	}
	return nil
}

func receiveClip(conn net.Conn) (domain.AudioBuffer, error) {
	var buf domain.AudioBuffer
	if _, err := conn.Write([]byte{1}); err != nil {
		return buf, err
	}
	var header [3]uint64
	if err := binary.Read(conn, binary.LittleEndian, &header); err != nil {
		return buf, err
	}
	rate, channels, count := header[0], header[1], header[2]
	if rate == 0 || rate > 384000 || channels == 0 || channels > 32 || count == 0 || count%channels != 0 {
		return buf, domain.ErrInvalidConfig
	}
	buf.Format = domain.AudioFormat{SampleRate: int(rate), Channels: int(channels)}
	buf.Duration = time.Duration(float64(count) / float64(rate*channels) * float64(time.Second))
	chunk := make([]float32, 16384)
	for count > 0 {
		n := min(count, uint64(len(chunk)))
		if err := binary.Read(conn, binary.LittleEndian, chunk[:n]); err != nil {
			return buf, err
		}
		buf.Samples = append(buf.Samples, chunk[:n]...)
		count -= n
	}
	return buf, nil
}

func (c invocation) runSpeech(ctx context.Context, d Desktop, conn net.Conn) output {
	ctrl, ok := d.Controller.(interface {
		CLIDictation(context.Context, domain.AudioBuffer, time.Duration, bool) (pipeline.CLIResult, error)
	})
	if !ok {
		return c.fail("desktop_required")
	}
	var buf domain.AudioBuffer
	if c.Name == "transcribe" {
		var err error
		buf, err = receiveClip(conn)
		if err != nil {
			return c.fail("audio")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A closed pipe or Ctrl-C must also release a timed microphone capture.
	go func() {
		var b [1]byte
		_, _ = conn.Read(b[:])
		cancel()
	}()
	result, err := ctrl.CLIDictation(ctx, buf, c.duration, c.raw)
	if errors.Is(err, domain.ErrBusy) {
		return c.fail("speech_busy")
	}
	if err != nil {
		return c.fail("speech")
	}
	out := c.result(map[string]any{"text": result.Text, "polishStatus": result.Status}, result.Text, nil)
	if result.Unavailable {
		out.Warning = c.t("speech.unavailable")
	} else if result.Status == domain.PolishFailed {
		out.Warning = c.t("speech.failed")
	}
	return out
}
