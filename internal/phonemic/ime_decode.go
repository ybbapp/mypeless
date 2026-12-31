package phonemic

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/imepack"
)

type imeDecodeCommand struct {
	Gen   int
	Mode  string
	Raw   string
	Prev  string
	Limit int
}

type imeDecodeCandidate struct {
	Text     string `json:"text"`
	Consumed int    `json:"consumed"`
	Last     string `json:"last"`
}

type imeCandidatesResponse struct {
	Type       string               `json:"type"`
	Gen        int                  `json:"gen"`
	Mode       string               `json:"mode"`
	Available  bool                 `json:"available"`
	Candidates []imeDecodeCandidate `json:"candidates"`
}

type imeDecoderCache struct {
	mu           sync.Mutex
	loaded       bool
	base         *imepack.Pack
	english      *imepack.Pack
	assoc        *imepack.Assoc
	personalHash string
	personal     *imepack.Pack
	domainsRev   string
	domains      []*imepack.Pack
	packDirs     []string
}

func defaultIMEPackDirs() []string {
	var dirs []string
	if env := strings.TrimSpace(os.Getenv("IME_DIST")); env != "" {
		dirs = append(dirs, env)
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "..", "Resources", "ime"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, "Library", "Caches", "mypeless", "ime", "v2"),
			filepath.Join(home, ".cache", "mypeless", "ime", "v2"),
		)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "mypeless", "ime", "v2"))
	}
	return dirs
}

func (c *imeDecoderCache) ensureBundledLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	dirs := c.packDirs
	if len(dirs) == 0 {
		dirs = defaultIMEPackDirs()
	}
	for _, dir := range dirs {
		if c.base == nil {
			if data, err := os.ReadFile(filepath.Join(dir, "base-zh.pack")); err == nil {
				if p, err := imepack.Parse(data); err == nil {
					c.base = p
				}
			}
		}
		if c.english == nil {
			if data, err := os.ReadFile(filepath.Join(dir, "base-en.pack")); err == nil {
				if p, err := imepack.ParseEnglish(data); err == nil {
					c.english = p
				}
			}
		}
		if c.assoc == nil {
			if data, err := os.ReadFile(filepath.Join(dir, "assoc-zh.pack")); err == nil {
				if a, err := imepack.ParseAssoc(data); err == nil {
					c.assoc = a
				}
			}
		}
		if c.base != nil && c.english != nil && c.assoc != nil {
			break
		}
	}
}

func (c *imeDecoderCache) refreshPersonalLocked(provider *imeProvider) {
	if provider == nil || provider.snapshot == nil {
		return
	}
	_, data, _, err := provider.snapshot()
	if err != nil || len(data) == 0 {
		return
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:8])
	if hash == c.personalHash && c.personal != nil {
		return
	}
	if p, err := imepack.Parse(data); err == nil {
		c.personal = p
		c.personalHash = hash
	}
}

func (c *imeDecoderCache) refreshDomainsLocked(domainsStore *IMEUserDomainsStore) {
	if domainsStore == nil {
		c.domains = nil
		c.domainsRev = ""
		return
	}
	rev := domainsStore.Revision()
	if rev == c.domainsRev {
		return
	}
	c.domains = domainsStore.LoadPacks()
	c.domainsRev = rev
}

func (c *imeDecoderCache) decode(provider *imeProvider, cmd imeDecodeCommand) (bool, []imeDecodeCandidate) {
	return c.decodeWithDomains(provider, nil, cmd)
}

func (c *imeDecoderCache) decodeWithDomains(provider *imeProvider, domainsStore *IMEUserDomainsStore, cmd imeDecodeCommand) (bool, []imeDecodeCandidate) {
	c.mu.Lock()
	c.ensureBundledLocked()
	c.refreshPersonalLocked(provider)
	c.refreshDomainsLocked(domainsStore)
	decoder := imepack.Decoder{
		Base:     c.base,
		Personal: c.personal,
		English:  c.english,
		Domains:  c.domains,
		Assoc:    c.assoc,
	}
	c.mu.Unlock()

	limit := cmd.Limit
	if limit <= 0 || limit > 64 {
		limit = 24
	}

	switch cmd.Mode {
	case "en":
		if decoder.English == nil {
			return false, nil
		}
		raw := strings.TrimSpace(cmd.Raw)
		if raw == "" {
			return true, nil
		}
		hits := decoder.CompleteEnglish(raw, min(limit, 8))
		out := make([]imeDecodeCandidate, 0, len(hits))
		for _, h := range hits {
			out = append(out, imeDecodeCandidate{Text: h.Text, Consumed: h.Consumed, Last: h.Last})
		}
		return true, out
	case "assoc":
		if decoder.Base == nil && decoder.Personal == nil && decoder.Assoc == nil {
			return false, nil
		}
		if cmd.Prev == "" {
			return true, nil
		}
		edges := decoder.Next(cmd.Prev, min(limit, 16))
		out := make([]imeDecodeCandidate, 0, len(edges))
		for _, e := range edges {
			out = append(out, imeDecodeCandidate{Text: e.Target, Consumed: 0, Last: e.Target})
		}
		return true, out
	default: // "zh"
		if decoder.Base == nil && decoder.Personal == nil && len(decoder.Domains) == 0 {
			return false, nil
		}
		if cmd.Raw == "" {
			if cmd.Prev == "" {
				return true, nil
			}
			edges := decoder.Next(cmd.Prev, min(limit, 16))
			out := make([]imeDecodeCandidate, 0, len(edges))
			for _, e := range edges {
				out = append(out, imeDecodeCandidate{Text: e.Target, Consumed: 0, Last: e.Target})
			}
			return true, out
		}
		hits := decoder.Decode(strings.ToLower(cmd.Raw), cmd.Prev, limit)
		out := make([]imeDecodeCandidate, 0, len(hits))
		for _, h := range hits {
			out = append(out, imeDecodeCandidate{Text: h.Text, Consumed: h.Consumed, Last: h.Last})
		}
		return true, out
	}
}

func validIMEDecodeRaw(s string) bool {
	if len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '\'' {
			continue
		}
		return false
	}
	return true
}

func (s *Service) handleIMEDecode(dc *webrtc.DataChannel, cmd imeDecodeCommand) {
	s.mu.Lock()
	provider := s.ime
	s.mu.Unlock()

	available, items := s.imeDecoder.decodeWithDomains(provider, s.imeUserDomainsStore(), cmd)
	if items == nil {
		items = []imeDecodeCandidate{}
	}
	resp := imeCandidatesResponse{
		Type:       "ime-candidates",
		Gen:        cmd.Gen,
		Mode:       cmd.Mode,
		Available:  available,
		Candidates: items,
	}
	data, err := json.Marshal(resp)
	if err != nil || !channelOpen(dc) {
		return
	}
	_ = dc.SendText(string(data))
}
