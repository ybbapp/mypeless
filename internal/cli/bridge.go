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
	"sync"
	"syscall"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// One request per connection. There is intentionally no general controller
// RPC, HTTP listener, user-selectable credential slot or arbitrary DB path.
type request struct {
	Protocol int             `json:"protocol"`
	Args     []string        `json:"args"`
	Language domain.Language `json:"language"`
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
					ctx, cancel := context.WithTimeout(ctx, timeout)
					defer cancel()
					stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
					defer stop()
					_ = conn.SetDeadline(time.Now().Add(timeout + time.Second))
					_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
					var req request
					if err := json.NewDecoder(io.LimitReader(conn, 32<<10)).Decode(&req); err != nil || req.Protocol != protocol {
						return
					}
					c, valid := parse(req.Args, req.Language, d.Version)
					if !valid {
						return
					}
					c.source = "desktop"
					_ = json.NewEncoder(conn).Encode(c.execute(ctx, d, ""))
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
	path, err := endpoint(dbPath)
	if err != nil {
		return c.fail("database")
	}
	if err = checkDir(); err == nil {
		dialer := net.Dialer{Timeout: time.Second}
		conn, dialErr := dialer.DialContext(ctx, "unix", path)
		if dialErr == nil {
			defer conn.Close()
			deadline, _ := ctx.Deadline()
			_ = conn.SetDeadline(deadline)
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			var out output
			// Once sent, even a lost reply may mean the command succeeded. Never
			// replay a write or provider request against an offline fallback.
			if json.NewEncoder(conn).Encode(request{protocol, args, c.lang}) != nil ||
				json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&out) != nil || out.Body == "" ||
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
