package sync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

var ErrPairing = errors.New("invalid or expired pairing code")
var ErrPairingLimited = errors.New("pairing attempts exhausted")
var codePattern = regexp.MustCompile(`^[0-9]{6}$`)

// LANShare accepts a single pairing. The authenticated pull session lives until Close or context cancellation.
type LANShare struct {
	Code      string
	ExpiresAt time.Time
	engine    *Engine
	previous  Transport
	server    *http.Server
	udp       *net.UDPConn
	once      sync.Once
	expiry    *time.Timer
	mu        sync.Mutex
	attempts  int
	token     string
	peer      domain.PeerConfigSummary
	allowed   map[string]bool
}

func (s *LANShare) Close() {
	s.once.Do(func() {
		s.expiry.Stop()
		s.udp.Close()
		s.server.Close()
		s.engine.mu.Lock()
		defer s.engine.mu.Unlock()
		s.engine.sharing = false
		s.engine.transport = s.previous
	})
}

func temporaryTLS() (*tls.Config, error) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, private)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}, nil
}

func (e *Engine) StartLANShare(ctx context.Context) (*LANShare, error) {
	config, err := temporaryTLS()
	if err != nil {
		return nil, err
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", ":0")
	if err != nil {
		return nil, err
	}
	udp, err := net.ListenMulticastUDP("udp4", nil, discoveryGroup)
	if err != nil {
		listener.Close()
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	previous := e.transport
	defer func() {
		if err != nil {
			listener.Close()
			udp.Close()
			e.transport = previous
		}
	}()
	settings, err := e.store.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	if e.sharing || settings.Sync.LANPeerID != "" {
		err = domain.ErrBusy
		return nil, err
	}
	if !settings.Sync.Enabled || e.cloud.RootPath() == "" {
		path := e.localPath("source")
		if path == "" {
			err = ErrUnavailable
			return nil, err
		}
		e.transport = NewFS(path)
	}
	e.sharing = true
	runCtx, finish, generation := e.begin(ctx)
	defer finish()
	if err = e.runLocked(runCtx, generation, "", false, false); err != nil {
		e.sharing = false
		return nil, err
	}
	peer, err := e.summary(ctx)
	if err != nil {
		e.sharing = false
		return nil, err
	}
	peer.Transport = domain.PeerLAN
	peer.Address = fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	share := &LANShare{Code: fmt.Sprintf("%06d", number), ExpiresAt: time.Now().Add(5 * time.Minute), engine: e, previous: previous, udp: udp, peer: peer}
	share.allowed = make(map[string]bool)
	share.server = &http.Server{Handler: share, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	share.expiry = time.AfterFunc(time.Until(share.ExpiresAt), func() {
		share.mu.Lock()
		unused := share.token == ""
		share.mu.Unlock()
		if unused {
			share.Close()
		}
	})
	go share.server.Serve(tls.NewListener(listener, config))
	go share.advertise()
	context.AfterFunc(ctx, share.Close)
	return share, nil
}

// Bind both proofs to this TLS handshake and device. Neither a PIN nor a reusable
// proof is sent. Only a verified client can open the AES-GCM session ticket.
func pairingKeys(state *tls.ConnectionState, device, code string) (string, cipher.AEAD, error) {
	binding, err := state.ExportKeyingMaterial("EXPORTER-mypeless-pair-v1", []byte(device), 32)
	if err != nil {
		return "", nil, err
	}
	key, err := pbkdf2.Key(sha256.New, code, binding, 600000, 32)
	if err != nil {
		return "", nil, err
	}
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	block, err := aes.NewCipher(derive("server"))
	if err != nil {
		return "", nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	return hex.EncodeToString(derive("client")), box, err
}

func (s *LANShare) pair(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" || time.Now().After(s.ExpiresAt) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if s.attempts >= 5 {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	s.attempts++
	if len(r.Header.Get("X-Proof")) != 2*sha256.Size {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	proof, box, err := pairingKeys(r.TLS, s.peer.DeviceID, s.Code)
	if err != nil || !hmac.Equal([]byte(proof), []byte(r.Header.Get("X-Proof"))) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.expiry.Stop()
	s.token = domain.RecoveryCode()
	w.Write(box.Seal(nil, nil, []byte(s.token), []byte(proof)))
}

func (s *LANShare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/pair" {
		s.pair(w, r)
		return
	}
	s.mu.Lock()
	token := s.token
	s.mu.Unlock()
	if token == "" || !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	e := s.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	ctx := r.Context()
	switch r.URL.Path {
	case "/list":
		files, err := e.transport.List(ctx)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		var paths []string
		for _, path := range files {
			// Content-addressed events are immutable. Only inspect new blocks on later polls.
			if _, cached := s.allowed[path]; !cached {
				_, s.allowed[path] = shareFile(ctx, e.transport, path)
			}
			if s.allowed[path] {
				paths = append(paths, path)
			}
		}
		json.NewEncoder(w).Encode(paths)
	case "/vocabulary":
		if e.profile == nil || e.status.CredentialState != domain.CredentialSyncNotConfigured {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		files, err := e.profile.SyncableFiles()
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Write(files["vocabulary.md"])
	case "/read":
		data, ok := shareFile(ctx, e.transport, r.URL.Query().Get("path"))
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write(data)
	default:
		w.WriteHeader(404)
	}
}

// The LAN share is read-only and excludes dictation history and unrelated files.
func shareFile(ctx context.Context, t Transport, path string) ([]byte, bool) {
	for _, prefix := range []string{vaultDir, cryptoDir} {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, ".json") && validID(strings.TrimSuffix(strings.TrimPrefix(path, prefix), ".json")) {
			data, err := t.Read(ctx, path)
			return data, err == nil
		}
	}
	if !filename.MatchString(path) {
		return nil, false
	}
	data, err := t.Read(ctx, path)
	if err != nil {
		return nil, false
	}
	packet, err := decode(path, "", data)
	if err != nil {
		return nil, false
	}
	switch packet.Block.Event.Kind {
	case "setting", "scene_upsert", "scene_delete", "scene_reset", "rule_upsert", "rule_delete", "secret_upsert", "secret_delete", "profile_sealed":
		return data, true
	}
	return nil, false
}

type lanTicket struct {
	Address, Token string
	Certificate    []byte
}

type lanClient struct {
	lanTicket
	lastVocab [32]byte
	http      *http.Client
}

func pairLAN(ctx context.Context, peer domain.PeerConfigSummary, code string) (*lanClient, error) {
	if !codePattern.MatchString(code) {
		return nil, ErrPairing
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// The temporary self-signed certificate is authenticated by the channel-bound
	// ticket below, then pinned for every subsequent request.
	config := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	dialer := tls.Dialer{Config: config}
	conn, err := dialer.DialContext(ctx, "tcp4", peer.Address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	state := conn.(*tls.Conn).ConnectionState()
	proof, box, err := pairingKeys(&state, peer.DeviceID, code)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+peer.Address+"/pair", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Proof", proof)
	if err = req.Write(conn); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return nil, ErrPairingLimited
	}
	if resp.StatusCode != 200 {
		return nil, ErrPairing
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return nil, err
	}
	token, err := box.Open(nil, nil, data, []byte(proof))
	if err != nil || len(token) != 32 {
		return nil, ErrPairing
	}
	return newLANClient(lanTicket{peer.Address, string(token), state.PeerCertificates[0].Raw})
}

func newLANClient(ticket lanTicket) (*lanClient, error) {
	pin, err := x509.ParseCertificate(ticket.Certificate)
	if err != nil || len(ticket.Token) != 32 {
		return nil, ErrInvalid
	}
	pinned := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	pinned.VerifyConnection = func(next tls.ConnectionState) error {
		if !pin.Equal(next.PeerCertificates[0]) {
			return ErrPairing
		}
		return nil
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: pinned, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &lanClient{lanTicket: ticket, http: client}, nil
}
func (c *lanClient) RootPath() string { return "https://" + c.Address }
func (c *lanClient) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.RootPath()+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent && path == "/vocabulary" {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, ErrUnavailable
	}
	return limited(resp.Body)
}
func (c *lanClient) List(ctx context.Context) ([]string, error) {
	data, err := c.get(ctx, "/list")
	if err != nil {
		return nil, err
	}
	var paths []string
	if json.Unmarshal(data, &paths) != nil || len(paths) == 0 {
		return nil, ErrInvalid
	}
	return paths, nil
}
func (c *lanClient) Read(ctx context.Context, path string) ([]byte, error) {
	return c.get(ctx, "/read?path="+url.QueryEscape(path))
}
func (c *lanClient) Publish(context.Context, string, []byte) error { return ErrUnavailable }

// Without a vault passphrase there are no sealed profile events. Transfer just
// the vocabulary over authenticated TLS and preserve independent local edits.
func (c *lanClient) pullVocabulary(ctx context.Context, profile ProfileSyncStore) (bool, error) {
	remote, err := c.get(ctx, "/vocabulary")
	if err != nil || len(remote) == 0 {
		return false, err
	}
	hash := sha256.Sum256(remote)
	if hash == c.lastVocab {
		return false, nil
	}
	files, err := profile.SyncableFiles()
	if err != nil {
		return false, err
	}
	local := files["vocabulary.md"]
	if bytes.Equal(remote, local) {
		c.lastVocab = hash
		return false, nil
	}
	if sha256.Sum256(local) != c.lastVocab {
		words := stt.ParseVocabularyMarkdown(string(local))
		if len(words.Pinned)+len(words.Blocked)+len(words.Learned)+len(words.Corrections)+len(words.Flagged) > 0 {
			return false, domain.ErrBusy
		}
	}
	if err = profile.ApplySyncedFile("vocabulary.md", remote); err != nil {
		return false, err
	}
	c.lastVocab = hash
	return true, nil
}

func (e *Engine) resumeLAN(ctx context.Context, peerID string) error {
	if e.secrets == nil || !validID(peerID) {
		return ErrUnavailable
	}
	data, err := e.secrets.Get(ctx, "sync.lan."+peerID)
	if err != nil {
		return err
	}
	var ticket lanTicket
	if json.Unmarshal(data, &ticket) != nil {
		return ErrInvalid
	}
	client, err := newLANClient(ticket)
	if err != nil {
		return err
	}
	e.transport = client
	return nil
}
