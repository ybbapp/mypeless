package cluster

import (
	"context"
	"crypto/hmac"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ybbapp/mypeless/internal/domain"
)

type Spoke struct {
	Config  domain.ClusterConfig
	Desktop domain.RemoteDesktop
}

func (spoke Spoke) Run(ctx context.Context) error {
	config := spoke.Config
	if config.Role != domain.ClusterSpoke || config.SelfID == "" || strings.TrimSpace(config.PairToken) == "" || config.HubAddress == "" || spoke.Desktop == nil {
		return errors.New("invalid spoke configuration")
	}
	delay := 250 * time.Millisecond
	for ctx.Err() == nil {
		started := time.Now()
		spoke.session(ctx)
		if time.Since(started) > 10*time.Second {
			delay = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(5*time.Second, delay*2)
	}
	return ctx.Err()
}

func (spoke Spoke) session(ctx context.Context) error {
	config := spoke.Config
	handshake, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(handshake, config.HubAddress, nil)
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	var challenge, answer []byte
	if err = wsjson.Read(handshake, conn, &challenge); err != nil {
		return err
	}
	if len(challenge) != 32 {
		return errors.New("invalid challenge")
	}
	_, geometry := spoke.Desktop.(domain.ScreenGeometryDesktop)
	hello := greeting{Host: self(config), Nonce: nonce(), Geometry: geometry}
	hello.Proof = proof(config.PairToken, "spoke", config.SelfID, challenge, hello.Nonce)
	if err = write(handshake, conn, hello); err != nil {
		return err
	}
	if err = wsjson.Read(handshake, conn, &answer); err != nil {
		return err
	}
	if !hmac.Equal(answer, proof(config.PairToken, "hub", config.SelfID, challenge, hello.Nonce)) {
		return errors.New("hub authentication failed")
	}
	cancel()
	defer func() {
		cleanup, finish := context.WithTimeout(context.Background(), rpcTimeout)
		defer finish()
		_ = spoke.Desktop.ReleaseMouseButtons(cleanup)
	}()
	conn.SetReadLimit(35 << 20)
	commands, err := newStream(conn, config, "commands", challenge, hello)
	if err != nil {
		return err
	}
	responses, err := newStream(conn, config, "responses", challenge, hello)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go heartbeat(ctx, conn)
	execute := local(spoke.Desktop)
	for {
		var cmd command
		if err = commands.read(ctx, &cmd); err != nil {
			return err
		}
		if cmd.Op == "paste" {
			cmd.Value, err = stage(cmd.Value, cmd.Data)
			if err != nil {
				return err
			}
		}
		op, finish := context.WithTimeout(ctx, rpcTimeout)
		reply, opErr := execute(op, cmd)
		finish()
		if cmd.Op == "move" {
			continue
		}
		if opErr != nil {
			reply.Error = opErr.Error()
		}
		if err = responses.send(ctx, reply); err != nil {
			return err
		}
	}
}

func stage(name string, data []byte) (string, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || len(data) > maxFile {
		return "", errors.New("invalid cluster file")
	}
	dir, err := os.MkdirTemp("", "mypeless-cluster-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err = os.WriteFile(path, data, 0600); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	time.AfterFunc(10*time.Minute, func() { os.RemoveAll(dir) })
	return path, nil
}
