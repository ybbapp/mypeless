package personal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestWhitelistAndRestart(t *testing.T) {
	dir := t.TempDir()
	put := func(name, value string) string {
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	var s stt.VocabularySnapshot
	if e := json.Unmarshal([]byte(`{"Version":2,"Terms":{"a":{"Text":"Go语言","Pinned":true,"Count":5,"FlagContext":"historySentinel","Aliases":["aliasSentinel"],"DeviceID":"deviceSentinel"},"b":{"Text":"重庆"},"c":{"Text":"BlockedSentinel","Blocked":true},"d":{"Text":"FlagSentinel","Flagged":true},"e":{"Text":"RejectedSentinel","RejectedBy":"ai"},"f":{"Text":"CorrectionSentinel"},"g":{"Text":"未知"},"h":{"Text":"Privacy Sentinel"}},"Corrections":{"x":{"From":"correctionsentinel","To":"TargetSentinel"}}}`), &s); e != nil {
		t.Fatal(e)
	}
	c := &Compiler{Dir: dir, Table: put("readings.tsv", "语\tyu\t2\n语言\tyu yan\t8\n语言\tyu an\t1\n重庆\tzhong qing\t1\n"), Export: func() stt.VocabularySnapshot { return s }}
	put("ime-readings.json", `{"重庆":["chong","qing"]}`)
	source, data, report, e := c.Snapshot()
	if e != nil || !imepack.Hex(source, 16) || strings.Join(report.Missing, "") != "未知" || bytes.Contains(bytes.ToLower(data), []byte("sentinel")) {
		t.Fatal(e, report)
	}
	p, e := imepack.Parse(data)
	if e != nil || p.Revision != 1 || len(p.Words) != 2 {
		t.Fatal(e, p)
	}
	d := imepack.Decoder{Personal: p}
	if !d.Lookup("gyy", "")[0].Pinned || d.Lookup("chongqing", "")[0].Text != "重庆" {
		t.Fatal("readings")
	}
	restarted := &Compiler{Dir: dir, Table: c.Table, Export: c.Export}
	id, b, _, e := restarted.Snapshot()
	if e != nil || id != source || !bytes.Equal(data, b) {
		t.Fatal("restart", e)
	}
	clear(s.Terms)
	id, b, _, e = c.Snapshot()
	if e != nil || len(b) != 96 || id != source {
		t.Fatal("empty", e)
	}
	p, e = imepack.Parse(b)
	if e != nil || p.Revision != 2 {
		t.Fatal(e, p)
	}
	if err := os.Remove(filepath.Join(dir, "personal-ime.json")); err != nil {
		t.Fatal(err)
	}
	id, _, _, e = c.Snapshot()
	if e != nil || id == source {
		t.Fatal("lost counter")
	}
	put("ime-readings.json", `{"重庆":["bad"]}`)
	if _, _, _, e = c.Snapshot(); e == nil {
		t.Fatal("invalid override")
	}
}
