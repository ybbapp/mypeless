package cluster

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ybbapp/mypeless/internal/domain"
)

type SwitchHostRequest struct {
	Type   string `json:"type"`
	HostID string `json:"hostId"`
	Reason string `json:"reason"`
}

type command struct {
	Op        string
	X         float64                 `json:",omitempty"`
	Y         float64                 `json:",omitempty"`
	Value     string                  `json:",omitempty"`
	Extra     string                  `json:",omitempty"`
	Number    int                     `json:",omitempty"`
	Modifiers []domain.RemoteModifier `json:",omitempty"`
	Data      []byte                  `json:",omitempty"`
}

type result struct {
	Error string                 `json:",omitempty"`
	Text  string                 `json:",omitempty"`
	Apps  []domain.RemoteAppInfo `json:",omitempty"`
	Rects []domain.DisplayRect   `json:",omitempty"`
	X, Y  float64
}

type execute func(context.Context, command) (result, error)

func local(desktop domain.RemoteDesktop) execute {
	return func(ctx context.Context, cmd command) (reply result, err error) {
		geometry, _ := desktop.(domain.ScreenGeometryDesktop)
		clipboard, _ := desktop.(domain.ClipboardSyncer)
		button := domain.RemoteMouseButton(cmd.Value)
		switch cmd.Op {
		case "move":
			err = desktop.MoveMouse(ctx, cmd.X, cmd.Y)
		case "scroll":
			err = desktop.ScrollWheel(ctx, cmd.X, cmd.Y)
		case "click":
			err = desktop.MouseClick(ctx, button, cmd.Number)
		case "down":
			err = desktop.MouseDown(ctx, button)
		case "up":
			err = desktop.MouseUp(ctx, button)
		case "release":
			err = desktop.ReleaseMouseButtons(ctx)
		case "key":
			err = desktop.PressKey(ctx, cmd.Value, cmd.Modifiers)
		case "text":
			err = desktop.TypeRemoteText(ctx, cmd.Value)
		case "paste":
			err = desktop.PasteFile(ctx, cmd.Value, cmd.Extra)
		case "media":
			err = desktop.SendMediaKey(ctx, domain.RemoteMediaAction(cmd.Value))
		case "apps":
			reply.Apps, err = desktop.ListRunningApps(ctx)
		case "activate":
			err = desktop.ActivateApp(ctx, cmd.Number, cmd.Value)
		case "displays", "cursor", "warp":
			if geometry == nil {
				return reply, errors.New("geometry unavailable")
			}
			switch cmd.Op {
			case "displays":
				reply.Rects, err = geometry.DisplayRects(ctx)
			case "cursor":
				reply.X, reply.Y, err = geometry.CursorPos(ctx)
			case "warp":
				err = geometry.WarpCursor(ctx, cmd.X, cmd.Y)
			}
		case "read", "write":
			if clipboard == nil {
				return reply, errors.New("clipboard unavailable")
			}
			if cmd.Op == "read" {
				reply.Text, err = clipboard.ReadClipboardText(ctx)
			} else {
				err = clipboard.WriteClipboardText(ctx, cmd.Value)
			}
		default:
			err = errors.New("unknown cluster operation")
		}
		return
	}
}

const rpcTimeout = 5 * time.Second

type greeting struct {
	Host     domain.ClusterHost
	Nonce    []byte
	Proof    []byte
	Geometry bool
}

func nonce() []byte {
	value := make([]byte, 32)
	rand.Read(value)
	return value
}

func proof(token, role, id string, server, client []byte) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(role))
	mac.Write(server)
	mac.Write(client)
	mac.Write([]byte(id))
	return mac.Sum(nil)
}

func write(ctx context.Context, conn *websocket.Conn, value any) error {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	return wsjson.Write(ctx, conn, value)
}

type stream struct {
	conn     *websocket.Conn
	seal     cipher.AEAD
	sequence uint64
}

func newStream(conn *websocket.Conn, config domain.ClusterConfig, direction string, challenge []byte, hello greeting) (*stream, error) {
	key := proof(config.PairToken, direction, hello.Host.ID, challenge, hello.Nonce)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &stream{conn: conn, seal: seal}, nil
}

func (channel *stream) next() []byte {
	channel.sequence++
	return binary.BigEndian.AppendUint64(nil, channel.sequence)
}

func (channel *stream) send(ctx context.Context, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	return channel.conn.Write(ctx, websocket.MessageBinary, channel.seal.Seal(nil, nil, data, channel.next()))
}

func (channel *stream) read(ctx context.Context, value any) error {
	_, frame, err := channel.conn.Read(ctx)
	if err != nil {
		return err
	}
	data, err := channel.seal.Open(nil, nil, frame, channel.next())
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func heartbeat(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ping, finish := context.WithTimeout(ctx, rpcTimeout)
			err := conn.Ping(ping)
			finish()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}
}
