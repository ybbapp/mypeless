package cluster

import (
	"context"
	"crypto/hmac"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ybbapp/mypeless/internal/domain"
)

const maxFile = 25 << 20

type Hub struct{ Router *ClusterRouter }

func (hub Hub) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	config := hub.Router.config
	if config.Role != domain.ClusterHub || strings.TrimSpace(config.PairToken) == "" || config.SelfID == "" || request.Header.Get("Origin") != "" {
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(writer, request, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(request.Context(), rpcTimeout)
	defer cancel()
	challenge := nonce()
	var hello greeting
	if write(ctx, conn, challenge) != nil || wsjson.Read(ctx, conn, &hello) != nil {
		return
	}
	id := hello.Host.ID
	if id == "" || len(hello.Nonce) != 32 || !hmac.Equal(hello.Proof, proof(config.PairToken, "spoke", id, challenge, hello.Nonce)) {
		conn.Close(websocket.StatusPolicyViolation, "authentication failed")
		return
	}
	if write(ctx, conn, proof(config.PairToken, "hub", id, challenge, hello.Nonce)) != nil {
		return
	}
	cancel()
	conn.SetReadLimit(4 << 20)
	commands, err := newStream(conn, config, "commands", challenge, hello)
	if err != nil {
		return
	}
	responses, err := newStream(conn, config, "responses", challenge, hello)
	if err != nil {
		return
	}
	peer := &peer{commands: commands, replies: make(chan result), done: make(chan struct{})}
	session, stop := context.WithCancel(request.Context())
	defer stop()
	go peer.receive(session, responses)
	go heartbeat(session, conn)
	if !hub.Router.connect(session, hello.Host, &endpoint{call: peer.call, geometry: hello.Geometry}) {
		return
	}
	defer hub.Router.disconnect(id)
	select {
	case <-peer.done:
	case <-session.Done():
	}
}

type peer struct {
	commands *stream
	replies  chan result
	done     chan struct{}
}

func (peer *peer) receive(ctx context.Context, responses *stream) {
	defer close(peer.done)
	for {
		var reply result
		if responses.read(ctx, &reply) != nil {
			return
		}
		select {
		case peer.replies <- reply:
		case <-ctx.Done():
			return
		}
	}
}

func (peer *peer) call(ctx context.Context, cmd command) (result, error) {
	if cmd.Op == "paste" {
		file, err := os.Open(cmd.Value)
		if err != nil {
			return result{}, err
		}
		defer file.Close()
		cmd.Data, err = io.ReadAll(io.LimitReader(file, maxFile+1))
		if err != nil || len(cmd.Data) > maxFile {
			return result{}, errors.New("invalid cluster file")
		}
		cmd.Value = filepath.Base(cmd.Value)
	}
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	if err := peer.commands.send(ctx, cmd); err != nil {
		peer.commands.conn.CloseNow()
		return result{}, err
	}
	if cmd.Op == "move" {
		return result{}, nil
	}
	select {
	case <-ctx.Done():
		peer.commands.conn.CloseNow()
		return result{}, ctx.Err()
	case <-peer.done:
		return result{}, io.EOF
	case reply := <-peer.replies:
		if reply.Error != "" {
			return result{}, errors.New(reply.Error)
		}
		return reply, nil
	}
}
