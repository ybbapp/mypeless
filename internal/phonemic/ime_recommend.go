package phonemic

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
)

func domainCatalog(path string) []imepack.Recommendation {
	var catalog struct{ Packs []imepack.Recommendation }
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &catalog) != nil || !imepack.ValidRecommendations(catalog.Packs) {
		return nil
	}
	return catalog.Packs
}

var domainSeeds = map[string]string{
	"tech-ai-dev":  "ai llm openai chatgpt github docker kubernetes k8s cuda rag lora moe pytorch tensorflow transformer kv cache python rust typescript git gitlab golang swift javascript sql api sdk 编译器 开发 软件开发 人工智能 算力 推理 大模型 大语言模型 多模态 拉取请求 代码审查 容器 集群 向量数据库",
	"tech-semi-ee": "cowos hbm euv finfet gaa mosfet pcb bga rtl soc spi fpga chiplet verilog risc-v cpu gpu 芯片 晶圆 半导体 硬件 电子 流片 光刻胶 光刻机 蚀刻 先进封装 良率 场效应管 运放 电容 电阻 电路板",
}

// Only scores leave this local computation, via the order of catalog entries.
func recommendedPacks(s stt.VocabularySnapshot, catalog []imepack.Recommendation, now time.Time) []imepack.Recommendation {
	if catalog == nil {
		return nil
	}
	deny := map[string]bool{}
	for _, c := range s.Corrections {
		deny[strings.ToLower(c.From)] = true
	}
	for _, t := range s.Terms {
		if t.Blocked || t.Flagged || t.RejectedBy != "" {
			deny[strings.ToLower(t.Text)] = true
		}
	}
	scores := map[string]int{}
	cutoff := now.AddDate(0, 0, -30).UnixNano()
	for _, t := range s.Terms {
		text := strings.ToLower(t.Text)
		if deny[text] {
			continue
		}
		tokens := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' })
		for id, seeds := range domainSeeds {
			matched := slices.ContainsFunc(strings.Fields(seeds), func(seed string) bool {
				if seed[0] >= utf8.RuneSelf {
					return strings.Contains(text, seed)
				}
				return slices.Contains(tokens, seed)
			})
			if !matched {
				continue
			}
			scores[id] += max(1, min(10, t.Count))
			if t.Pinned {
				scores[id] += 10
			}
			if t.Last >= cutoff {
				scores[id] += 5
			}
		}
	}
	out := make([]imepack.Recommendation, 0, len(catalog))
	for _, p := range catalog {
		if scores[p.ID] > 0 {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b imepack.Recommendation) int { return scores[b.ID] - scores[a.ID] })
	return out
}
