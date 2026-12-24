package phonemic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func TestParseControlIMEDecode(t *testing.T) {
	validCases := []string{
		`{"type":"ime-decode","gen":1,"mode":"zh","raw":"nihao","prev":"今天","limit":20}`,
		`{"type":"ime-decode","gen":2,"mode":"en","raw":"hel"}`,
		`{"type":"ime-decode","gen":3,"mode":"assoc","prev":"你好"}`,
		`{"type":"ime-decode","gen":4,"mode":"zh","raw":"xi'an"}`,
	}
	for _, raw := range validCases {
		msg, ok := parseControl([]byte(raw))
		if !ok || msg.Type != "ime-decode" {
			t.Fatalf("expected valid ime-decode for %s, got ok=%v msg=%+v", raw, ok, msg)
		}
	}

	invalidCases := []string{
		`{"type":"ime-decode","gen":-1,"mode":"zh","raw":"ni"}`,
		`{"type":"ime-decode","gen":1,"mode":"jp","raw":"ni"}`,
		`{"type":"ime-decode","gen":1,"mode":"zh","raw":"ni123"}`,
		`{"type":"ime-decode","gen":1,"mode":"zh","raw":"ni","limit":100}`,
		`{"type":"ime-decode","gen":1,"mode":"zh","raw":"ni","extra":true}`,
	}
	for _, raw := range invalidCases {
		if _, ok := parseControl([]byte(raw)); ok {
			t.Fatalf("expected invalid ime-decode for %s", raw)
		}
	}
}

func TestIMEDecoderCacheDecode(t *testing.T) {
	dir := t.TempDir()
	rNiHao, err := imepack.Syllables([]string{"ni", "hao"})
	if err != nil {
		t.Fatal(err)
	}
	rShiJie, err := imepack.Syllables([]string{"shi", "jie"})
	if err != nil {
		t.Fatal(err)
	}
	baseBytes, err := imepack.Encode(false, 1, []imepack.Word{
		{Text: "你好", Readings: []imepack.Reading{rNiHao}, Freq: 500, Edges: []imepack.Edge{{Target: "世界", Weight: 100}}},
		{Text: "世界", Readings: []imepack.Reading{rShiJie}, Freq: 400},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base-zh.pack"), baseBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cache := &imeDecoderCache{packDirs: []string{dir}}

	avail, items := cache.decode(nil, imeDecodeCommand{Gen: 1, Mode: "zh", Raw: "nihao", Limit: 10})
	if !avail || len(items) == 0 || items[0].Text != "你好" {
		t.Fatalf("expected '你好', got avail=%v items=%+v", avail, items)
	}

	avail, assoc := cache.decode(nil, imeDecodeCommand{Gen: 2, Mode: "assoc", Prev: "你好", Limit: 10})
	if !avail || len(assoc) == 0 || assoc[0].Text != "世界" {
		t.Fatalf("expected assoc '世界', got avail=%v items=%+v", avail, assoc)
	}
}
