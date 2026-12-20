package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

// One request per connection. There is intentionally no general controller
// RPC, HTTP listener, user-selectable credential slot or arbitrary DB path.
type request struct {
	SetupVersion int             `json:"setupVersion,omitempty"`
	Protocol     int             `json:"protocol"`
	Args         []string        `json:"args"`
	Language     domain.Language `json:"language"`
}

// Reject duplicate members before decoding arguments. A second args array
// must never replace the one that determined the protocol or operation.
func readRequest(r io.Reader, req *request) bool {
	dec := json.NewDecoder(io.LimitReader(r, 32<<10))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return false
	}
	fields := map[string]any{"protocol": &req.Protocol, "args": &req.Args, "language": &req.Language, "setupVersion": &req.SetupVersion}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || dec.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	token, err = dec.Token()
	return err == nil && token == json.Delim('}') && req.Protocol == protocol
}

// macOS getpeereid authenticates both ends even if the socket was replaced.
var peerID = sync.OnceValue(func() func(int32, *uint32, *uint32) int32 {
	var getpeereid func(int32, *uint32, *uint32) int32
	if runtime.GOOS == "darwin" {
		const darwinRTLDDefault = ^uintptr(1)
		purego.RegisterLibFunc(&getpeereid, darwinRTLDDefault, "getpeereid")
	}
	return getpeereid
})

func setupPeer(conn net.Conn) bool {
	get := peerID()
	if get == nil {
		return runtime.GOOS != "darwin"
	}
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return false
	}
	var uid, gid uint32
	verified := false
	err = raw.Control(func(fd uintptr) { verified = get(int32(fd), &uid, &gid) == 0 && int(uid) == os.Geteuid() })
	return err == nil && verified
}

// Resolve symlinked ancestors even before a first launch creates the DB.
func endpoint(dbPath string) (string, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			tail, _ := filepath.Rel(dir, abs)
			abs = filepath.Join(real, tail)
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	hash := sha256.Sum256([]byte(abs))
	return filepath.Join(runtimeDir(), fmt.Sprintf("%x.sock", hash[:16])), nil
}

// Server holds the writer lock from before the desktop opens the store until
// after it closes it. An unreachable or starting app cannot be bypassed by an
// offline writer. Only the lock holder can reclaim a stale socket.
type Server struct {
	lock     *os.File
	listener net.Listener
	wg       sync.WaitGroup
}

// ListenForDesktop allows an offline edit that started just before launch
// to finish before the app takes ownership of that database.
func ListenForDesktop(ctx context.Context, dbPath string) (*Server, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		srv, err := Listen(dbPath)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return srv, err
		}
		select {
		case <-ctx.Done():
			return nil, domain.ErrBusy
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func Listen(dbPath string) (*Server, error) {
	path, err := endpoint(dbPath)
	if err != nil {
		return nil, err
	}
	lock, err := acquire(path)
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(path)
	}
	listener, err := net.Listen("unix", path)
	if err == nil {
		err = os.Chmod(path, 0600)
	}
	if err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		_ = lock.Close()
		return nil, err
	}
	return &Server{lock: lock, listener: listener}, nil
}

func (s *Server) Serve(ctx context.Context, d Desktop) {
	s.wg.Go(func() {
		slots := make(chan struct{}, 8)
		for {
			conn, err := s.listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				s.wg.Go(func() {
					defer func() { <-slots }()
					defer conn.Close()
					readCtx, cancel := context.WithTimeout(ctx, timeout)
					defer cancel()
					stop := context.AfterFunc(readCtx, func() { _ = conn.SetReadDeadline(time.Now()) })
					defer stop()
					_ = conn.SetDeadline(time.Now().Add(timeout + time.Second))
					_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
					var req request
					if !readRequest(conn, &req) {
						return
					}
					c, valid := parse(req.Args, req.Language, d.Version)
					if !valid {
						return
					}
					c.source = "desktop"
					if req.SetupVersion != 0 && !strings.HasPrefix(c.Name, "setup ") {
						return
					}
					if strings.HasPrefix(c.Name, "setup ") && (req.SetupVersion != domain.SetupVersion || setupSocket(c.args[0]) != s.listener.Addr().String() || !setupPeer(conn)) {
						return
					}
					if c.speech() {
						if !setupPeer(conn) || !stop() {
							return
						}
						// Keep the overall deadline on the socket. Providers use their
						// normal per-call timeouts when the context has no deadline.
						_ = conn.SetDeadline(time.Now().Add(c.timeout()))
						closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
						defer closeOnCancel()
						_ = json.NewEncoder(conn).Encode(c.runSpeech(ctx, d, conn))
						return
					}
					_ = json.NewEncoder(conn).Encode(c.execute(readCtx, d, ""))
				})
			default:
				_ = conn.Close()
			}
		}
	})
}

// Stop drains requests while keeping the lock until the store is closed.
func (s *Server) Stop() {
	if s != nil {
		_ = s.listener.Close()
		s.wg.Wait()
	}
}

func (s *Server) Close() {
	if s != nil {
		s.Stop()
		_ = s.lock.Close()
	}
}

func (c invocation) dispatch(ctx context.Context, dbPath string, args []string) output {
	var path string
	var err error
	req := request{Protocol: protocol, Args: args, Language: c.lang}
	if strings.HasPrefix(c.Name, "setup ") {
		path = setupSocket(c.args[0])
		req.SetupVersion = domain.SetupVersion
		info, e := os.Lstat(path)
		if e != nil {
			return c.fail("desktop_required")
		}
		// Stat_t.Uid is platform specific. Unsupported platforms fail closed.
		stat := reflect.Indirect(reflect.ValueOf(info.Sys()))
		if stat.Kind() != reflect.Struct {
			return c.fail("connection")
		}
		uid := stat.FieldByName("Uid")
		if !uid.CanUint() || uid.Uint() != uint64(os.Geteuid()) || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
			return c.fail("connection")
		}
	} else {
		path, err = endpoint(dbPath)
	}
	if err != nil {
		return c.fail("database")
	}
	if err = checkDir(); err == nil {
		dialer := net.Dialer{Timeout: time.Second}
		conn, dialErr := dialer.DialContext(ctx, "unix", path)
		if dialErr == nil {
			defer conn.Close()
			if (req.SetupVersion != 0 || c.speech()) && !setupPeer(conn) {
				return c.fail("connection")
			}
			deadline, _ := ctx.Deadline()
			_ = conn.SetDeadline(deadline)
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			var out output
			// Once sent, even a lost reply may mean the command succeeded. Never
			// replay a write or provider request against an offline fallback.
			if json.NewEncoder(conn).Encode(req) != nil {
				return c.fail("connection")
			}
			if c.Name == "transcribe" {
				if err := sendClip(ctx, conn, c.args[0]); err != nil {
					return c.fail("audio")
				}
			}
			if json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&out) != nil || out.Body == "" ||
				(c.json && (!json.Valid([]byte(out.Body)) || out.Stderr)) {
				return c.fail("connection")
			}
			return out
		}
		err = dialErr
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return c.fail("connection")
	}
	if c.RequiresDesktop {
		return c.fail("desktop_required")
	}
	if c.Effect == "write" && !c.dryRun {
		lock, err := acquire(path)
		if err != nil {
			return c.fail("busy")
		}
		defer lock.Close()
	}
	return c.execute(ctx, Desktop{Version: c.version}, dbPath)
}
