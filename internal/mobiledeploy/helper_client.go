package mobiledeploy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const helperFrameLimit = 16 << 20

type helperRequest struct {
	ProtocolVersion int    `json:"protocolVersion,omitempty"`
	ID              string `json:"id"`
	Command         string `json:"cmd"`
	Params          any    `json:"params"`
}

type helperFrame struct {
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Details struct {
			AnisetteState string `json:"anisetteStateBase64"`
		} `json:"details"`
	} `json:"error"`
}

type helperEvents struct {
	challenge func(context.Context, TwoFactorChallenge) (TwoFactorSubmission, error)
	anisette  func(string) error
}

type helperStderr struct {
	buf  [64 << 10]byte
	next int
}

func (r *helperStderr) Write(b []byte) (int, error) {
	length := len(b)
	if length > len(r.buf) {
		b = b[length-len(r.buf):]
	}
	first := copy(r.buf[r.next:], b)
	copy(r.buf[:], b[first:])
	r.next = (r.next + len(b)) % len(r.buf)
	return length, nil
}

func helperCmd(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.WaitDelay = time.Second
	for _, key := range []string{"HOME", "PATH", "TMPDIR", "TMP", "TEMP", "SystemRoot", "WINDIR", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "LANG"} {
		if val, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+val)
		}
	}
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	setupHelperProcess(cmd)
	return cmd
}

func checkHelperVersion(ctx context.Context, path, version string) error {
	cmd := helperCmd(path, "--version")
	var out bytes.Buffer
	reader, finish, err := startHelper(ctx, cmd, nil)
	if err != nil {
		return err
	}
	_, err = io.Copy(&out, io.LimitReader(reader, 4097))
	processErr := finish(err != nil || out.Len() > 4096)
	var v struct {
		HelperVersion   string
		ProtocolVersion int
	}
	if err != nil || processErr != nil || out.Len() > 4096 || uniqueJSON(out.Bytes()) != nil || json.Unmarshal(out.Bytes(), &v) != nil || v.HelperVersion != version || v.ProtocolVersion != 1 {
		return ErrCommand
	}
	return nil
}

func startHelper(ctx context.Context, cmd *exec.Cmd, onCancel func()) (io.Reader, func(bool) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, ErrCommand
	}
	stderr := new(helperStderr)
	cmd.Stdout, cmd.Stderr = write, stderr
	err = cmd.Start()
	_ = write.Close()
	if err != nil {
		read.Close()
		return nil, nil, ErrCommand
	}
	done := make(chan struct{})
	consumed := make(chan struct{})
	interrupt := make(chan struct{})
	stopped := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	go func() {
		defer close(stopped)
		select {
		case <-done:
			select {
			case <-consumed:
				return
			case <-ctx.Done():
			case <-interrupt:
			}
		case <-ctx.Done():
		case <-interrupt:
		}
		if onCancel != nil {
			onCancel()
		}
		terminateHelperProcess(cmd, false)
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		terminateHelperProcess(cmd, true)
		_ = read.Close()
	}()
	return read, func(kill bool) error {
		if kill {
			close(interrupt)
		} else {
			close(consumed)
		}
		<-stopped
		<-done
		_ = read.Close()
		clear(stderr.buf[:])
		if err := ctx.Err(); err != nil {
			return err
		}
		if waitErr != nil || kill {
			return ErrCommand
		}
		return nil
	}, nil
}

func callHelper(parent context.Context, path, command string, params, result any, events helperEvents, interactive bool) error {
	timeout := map[string]time.Duration{"doctor": 10, "devices": 15, "lookup": 15, "auth-login": 45, "provision": 90, "sign": 90, "install": 240}[command]
	if command == "auth-login" && interactive {
		timeout = 180
	}
	ctx, cancel := context.WithTimeout(parent, timeout*time.Second)
	defer cancel()
	cmd := helperCmd(path, "--stdio")
	in, stdin, err := os.Pipe()
	if err != nil {
		return ErrCommand
	}
	defer in.Close()
	defer stdin.Close()
	cmd.Stdin = in
	const id = "req-1"
	var waiting atomic.Bool
	wire := func(req helperRequest) error {
		data, err := json.Marshal(req)
		defer clear(data)
		if err != nil || len(data) >= helperFrameLimit {
			return ErrCommand
		}
		line := append(data, '\n')
		defer clear(line)
		_, err = stdin.Write(line)
		return err
	}
	reader, finish, err := startHelper(ctx, cmd, func() {
		if waiting.Swap(false) {
			_ = stdin.SetWriteDeadline(time.Now().Add(25 * time.Millisecond))
			_ = wire(helperRequest{ID: id, Command: "2fa-response", Params: TwoFactorSubmission{Action: "abort"}})
		}
		_ = stdin.Close()
	})
	if err != nil {
		return err
	}
	_ = in.Close()
	if err = wire(helperRequest{1, id, command, params}); err != nil {
		return finish(true)
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), helperFrameLimit)
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		if at := bytes.IndexByte(data, '\n'); at >= 0 {
			return at + 1, data[:at], nil
		}
		if eof && len(data) != 0 {
			return 0, nil, ErrCommand
		}
		return 0, nil, nil
	})
	var terminal *helperFrame
	for scanner.Scan() {
		line := scanner.Bytes()
		var frame helperFrame
		valid := terminal == nil && uniqueJSON(line) == nil && json.Unmarshal(line, &frame) == nil && frame.ID == id
		clear(line)
		if !valid {
			return finish(true)
		}
		switch frame.Type {
		case "ok", "error":
			terminal = &frame
		case "event":
			if frame.Event != "2fa_challenge" {
				continue
			}
			var challenge TwoFactorChallenge
			if !interactive || events.challenge == nil || json.Unmarshal(frame.Data, &challenge) != nil {
				return finish(true)
			}
			challenge.Unknown = challenge.Method == "unknown"
			if challenge.Method != "sms" && challenge.Method != "trusted_device" && !challenge.Unknown {
				return finish(true)
			}
			challenge = safeChallenge(challenge)
			waiting.Store(true)
			submission, err := events.challenge(ctx, challenge)
			if err != nil {
				return finish(true)
			}
			if !waiting.Swap(false) || wire(helperRequest{ID: id, Command: "2fa-response", Params: submission}) != nil {
				return finish(true)
			}
			if submission.Action == "abort" {
				_ = stdin.Close()
				_ = finish(true)
				return context.Canceled
			}
		default:
			return finish(true)
		}
	}
	if err = finish(scanner.Err() != nil || terminal == nil); err != nil {
		return err
	}
	if terminal.Type == "error" {
		if terminal.Error == nil {
			return ErrCommand
		}
		failure := helperError(terminal.Error.Code)
		if state := terminal.Error.Details.AnisetteState; state != "" && events.anisette != nil {
			if err := events.anisette(state); err != nil {
				return errors.Join(failure, err)
			}
		}
		return failure
	}
	if result != nil && (len(terminal.Data) == 0 || bytes.Equal(terminal.Data, []byte("null")) || json.Unmarshal(terminal.Data, result) != nil) {
		return ErrCommand
	}
	return nil
}

func safeChallenge(c TwoFactorChallenge) TwoFactorChallenge {
	if c.LastError != "" {
		c.LastError = "mobileDeploy.authInvalid"
	}
	for index := range c.Numbers {
		number := &c.Numbers[index]
		if !shortDigits.MatchString(number.LastTwoDigits) {
			number.LastTwoDigits = ""
		}
		number.NumberWithDialCode = strings.TrimSpace(strings.ReplaceAll(number.NumberWithDialCode, "\u00a0", " "))
		if !maskedNumber.MatchString(number.NumberWithDialCode) {
			number.NumberWithDialCode = ""
		}
		if number.PushMode != "sms" && number.PushMode != "voice" {
			number.PushMode = ""
		}
	}
	return c
}
