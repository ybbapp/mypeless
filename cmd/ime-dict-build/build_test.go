package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func TestBuild(t *testing.T) {
	raw := "\ufeff北 1.5 1 bei\r\n京 0.2 0 jing\n北京 9.7 0 bei jing\n行 2 1 hang\n行 3.4 0 xing\n女 1 0 nǚ\n"
	data, _ := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(raw)))
	a, e := compile(data)
	if e != nil {
		t.Fatal(e)
	}
	b, e := compile(data)
	if e != nil {
		t.Fatal(e)
	}
	for name, content := range a {
		if !bytes.Equal(content, b[name]) {
			t.Fatal(name)
		}
	}
	p, e := imepack.Parse(a["base-zh.pack"])
	if e != nil {
		t.Fatal(e)
	}
	d := imepack.Decoder{Base: p}
	if links := d.Next("北", 1); len(links) != 1 || links[0].Weight != 1024 || links[0].Target != "京" {
		t.Fatal(links)
	}
	if len(p.Words) != 5 || !bytes.Contains(a["readings.tsv"], []byte("行\txing\t3\n行\thang\t2\n")) || d.Lookup("nv", "")[0].Text != "女" {
		t.Fatal(string(a["readings.tsv"]))
	}
	for _, bad := range [][]byte{data[2:], data[:5], {255, 254, 65, 0}} {
		if _, e := compile(bad); e == nil {
			t.Fatal("bad UTF-16")
		}
	}
}

func TestBaseRanking(t *testing.T) {
	dir := os.Getenv("IME_DIST")
	if dir == "" {
		t.Skip("set IME_DIST to the output of make ime-check")
	}
	data, err := os.ReadFile(filepath.Join(dir, "base-zh.pack"))
	if err != nil {
		t.Fatal(err)
	}
	pack, err := imepack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRanking(imepack.Decoder{Base: pack}); err != nil {
		t.Fatal(err)
	}
}
