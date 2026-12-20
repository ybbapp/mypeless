package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ybbapp/mypeless/internal/imepack"
)

// Boost reviewed collocations only when the model contains the actual pair.
var reviewed = map[string][]string{"今天": {"天气", "晚上", "下午"}, "微信": {"群", "支付", "好友"}, "手机": {"号", "屏幕", "电量"}}

func associations(data []byte, words []imepack.Word) ([]byte, error) {
	z, err := zstd.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	tr := tar.NewReader(z)
	h, err := tr.Next()
	if err != nil {
		return nil, err
	}
	if h.Name != "lm_sc.arpa" {
		return nil, fmt.Errorf("unexpected model %s", h.Name)
	}
	vocab := map[string]int{}
	for i, w := range words {
		if han(w.Text) {
			vocab[w.Text] = i
		}
	}
	type pair struct {
		from, to int
		score    float64
	}
	scores := make([]float64, len(words))
	var pairs []pair
	scan := bufio.NewScanner(tr)
	section := 0
	for scan.Scan() {
		line := scan.Text()
		if line == "\\1-grams:" {
			section = 1
			continue
		}
		if line == "\\2-grams:" {
			section = 2
			continue
		}
		if line == "\\3-grams:" {
			section = 3
			break
		}
		if section == 0 {
			continue
		}
		f := strings.Fields(line)
		if len(f) <= section {
			continue
		}
		from, ok := vocab[f[1]]
		if !ok {
			continue
		}
		prob, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			return nil, err
		}
		if section == 1 {
			scores[from] = prob
			continue
		}
		to, ok := vocab[f[2]]
		if !ok || scores[from] == 0 || scores[to] == 0 {
			continue
		}
		switch f[2] {
		case "了", "着", "过", "吗", "啊", "呢", "吧", "也", "都", "和", "在", "有", "我", "他", "你", "这", "那":
			continue
		case "的", "是", "就":
			prob -= 3
		}
		// Rank by conditional probability, bounded specificity and source popularity.
		score := prob + min(1.2, -0.25*scores[to]) + 0.45*scores[from]
		if rank := slices.Index(reviewed[f[1]], f[2]); rank >= 0 {
			score = 10 - float64(rank)
		}
		pairs = append(pairs, pair{from, to, score})
	}
	if err = scan.Err(); err != nil {
		return nil, err
	}
	if section != 3 {
		return nil, fmt.Errorf("incomplete ARPA")
	}
	slices.SortFunc(pairs, func(a, b pair) int { return cmp.Or(cmp.Compare(b.score, a.score), a.from-b.from, a.to-b.to) })
	out := map[string][]imepack.Edge{}
	count := 0
	for _, p := range pairs {
		src := words[p.from].Text
		if len(out[src]) >= 16 {
			continue
		}
		weight := max(1, 20000+int(p.score*1000))
		out[src] = append(out[src], imepack.Edge{Target: words[p.to].Text, Weight: weight})
		count++
		if count == 360000 {
			break
		}
	}
	if count < 300000 {
		return nil, fmt.Errorf("only %d associations", count)
	}
	return imepack.EncodeAssoc(out)
}
