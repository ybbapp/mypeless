package main

import (
	"cmp"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
)

// viterbiBenchDecoder implements the exact PinyinDecoder.{swift,kt} Viterbi scoring formula:
//   - entry.score = 64*(log2(freq)) - 1152 - (short ? 192 : 0)
//   - splitPenalty = 768 (for path.count > 0)
//   - midShortPenalty = 576 (for 1-letter non-final short key)
//   - transition = max(baseEdge, lmTransitionBoost)
//   - trigramDelta = lm.TrigramDelta(prev2, prev1, cur)
//   - beam-10 with (prevLast, last) dedup (up to 2 paths per last) when lm != nil; beam-8 when lm == nil.
type benchBaseIndex struct {
	base    *imepack.Pack
	wordMap map[string]int
	fullIdx map[string][]int // full reading -> top-16 word IDs sorted by freq desc
	shrtIdx map[string][]int // short reading -> top-16 word IDs sorted by freq desc
	fullPre map[string]bool  // prefix existence for fast lattice pruning
	shrtPre map[string]bool
	edgeMap map[int]map[string]int
}

type viterbiBenchDecoder struct {
	*benchBaseIndex
	lm        *imepack.LM
	lmIDCache map[string]int32
	lm2Cache  map[uint64]int32
	lm3Cache  map[[3]uint32]int
	pathArena []benchPath
}

func newBenchBaseIndex(base *imepack.Pack) *benchBaseIndex {
	idx := &benchBaseIndex{
		base:    base,
		wordMap: make(map[string]int, len(base.Words)),
		fullIdx: make(map[string][]int, len(base.Words)),
		shrtIdx: make(map[string][]int, len(base.Words)/2),
		fullPre: make(map[string]bool, len(base.Words)*2),
		shrtPre: make(map[string]bool, len(base.Words)),
		edgeMap: make(map[int]map[string]int, len(base.Words)/4),
	}
	for id, w := range base.Words {
		idx.wordMap[w.Text] = id
		if len(w.Edges) > 0 {
			em := make(map[string]int, len(w.Edges))
			for _, e := range w.Edges {
				em[e.Target] = e.Weight
			}
			idx.edgeMap[id] = em
		}
		for _, r := range w.Readings {
			if r.Full != "" {
				idx.fullIdx[r.Full] = append(idx.fullIdx[r.Full], id)
				for l := 1; l <= len(r.Full); l++ {
					idx.fullPre[r.Full[:l]] = true
				}
			}
			if r.Short != "" && hasHanRune(w.Text) {
				idx.shrtIdx[r.Short] = append(idx.shrtIdx[r.Short], id)
				for l := 1; l <= len(r.Short); l++ {
					idx.shrtPre[r.Short[:l]] = true
				}
			}
		}
	}
	sortTrim := func(m map[string][]int) {
		for k, ids := range m {
			slices.SortFunc(ids, func(a, b int) int {
				return cmp.Or(base.Words[b].Freq-base.Words[a].Freq, strings.Compare(base.Words[a].Text, base.Words[b].Text))
			})
			// Dedup word IDs and keep top 16 (exact PinyinDecoder.{swift,kt} cap).
			out := ids[:0]
			for _, id := range ids {
				if len(out) == 0 || out[len(out)-1] != id {
					out = append(out, id)
					if len(out) == 16 {
						break
					}
				}
			}
			m[k] = out
		}
	}
	sortTrim(idx.fullIdx)
	sortTrim(idx.shrtIdx)
	return idx
}

func newViterbiBenchDecoder(base *imepack.Pack, lm *imepack.LM) *viterbiBenchDecoder {
	return &viterbiBenchDecoder{benchBaseIndex: newBenchBaseIndex(base), lm: lm}
}

func hasHanRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

type benchPath struct {
	text  string
	last  string
	score int
	count int
	prev  *benchPath
}

func (p *benchPath) fullText() string {
	if p == nil || p.count == 0 {
		return ""
	}
	parts := make([]string, p.count)
	cur := p
	for i := p.count - 1; i >= 0; i-- {
		parts[i] = cur.last
		cur = cur.prev
	}
	return strings.Join(parts, "")
}

func benchPathBetter(a, b *benchPath) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if a.count != b.count {
		return a.count < b.count
	}
	return a.fullText() < b.fullText()
}

func (d *viterbiBenchDecoder) decodeTop1(raw string) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	paths := make([][]*benchPath, n+1)
	paths[0] = []*benchPath{{last: ""}}

	if d.lmIDCache == nil {
		d.lmIDCache = make(map[string]int32, 512)
		d.lm2Cache = make(map[uint64]int32, 1024)
		d.lm3Cache = make(map[[3]uint32]int, 1024)
		d.pathArena = make([]benchPath, 0, 2048)
	} else {
		clear(d.lmIDCache)
		clear(d.lm2Cache)
		clear(d.lm3Cache)
		d.pathArena = d.pathArena[:0]
	}
	lmIDCache := d.lmIDCache
	lm2Cache := d.lm2Cache
	lm3Cache := d.lm3Cache
	allocPath := func(last string, score, count int, prev *benchPath) *benchPath {
		d.pathArena = append(d.pathArena, benchPath{last: last, score: score, count: count, prev: prev})
		return &d.pathArena[len(d.pathArena)-1]
	}
	wordID := func(s string) int32 {
		if d.lm == nil || s == "" {
			return -1
		}
		if id, ok := lmIDCache[s]; ok {
			return id
		}
		if u, ok := d.lm.WordID(s); ok {
			lmIDCache[s] = int32(u)
			return int32(u)
		}
		lmIDCache[s] = -1
		return -1
	}
	score2Q := func(w1, w2 uint32) int32 {
		k := (uint64(w1) << 32) | uint64(w2)
		if v, ok := lm2Cache[k]; ok {
			return v
		}
		v := d.lm.Score2Q(w1, w2)
		lm2Cache[k] = v
		return v
	}
	lmTransitionByID := func(w1, w2 int32) int {
		if d.lm == nil || w1 < 0 || w2 < 0 {
			return 0
		}
		s := int64(score2Q(uint32(w1), uint32(w2)))
		num := (s + 15000) * 560
		q := num / 15000
		if num < 0 && num%15000 != 0 {
			q--
		}
		if q < 0 {
			return 0
		}
		if q > 560 {
			return 560
		}
		return int(q)
	}
	lmTrigramDeltaByID := func(w1, w2, w3 int32) int {
		if d.lm == nil || w1 < 0 || w2 < 0 || w3 < 0 {
			return 0
		}
		key := [3]uint32{uint32(w1), uint32(w2), uint32(w3)}
		if v, ok := lm3Cache[key]; ok {
			return v
		}
		s3 := int64(d.lm.Score3Q(uint32(w1), uint32(w2), uint32(w3)))
		s2 := int64(score2Q(uint32(w2), uint32(w3)))
		num := (s3 - s2) * 212
		delta := num / int64(imepack.MLM1ProbScale)
		if num < 0 && num%int64(imepack.MLM1ProbScale) != 0 {
			delta--
		}
		if delta < -256 {
			delta = -256
		}
		if delta > 384 {
			delta = 384
		}
		lm3Cache[key] = int(delta)
		return int(delta)
	}

	retain := func(p *benchPath, end int) {
		col := paths[end]
		if d.lm != nil {
			prevLast := ""
			if p.prev != nil {
				prevLast = p.prev.last
			}
			exactIdx := -1
			sameLastCount := 0
			worstSameIdx := -1
			for i, ex := range col {
				exPrev := ""
				if ex.prev != nil {
					exPrev = ex.prev.last
				}
				if ex.last == p.last && exPrev == prevLast {
					exactIdx = i
					break
				}
				if ex.last == p.last {
					sameLastCount++
					worstSameIdx = i
				}
			}
			if exactIdx >= 0 {
				if !benchPathBetter(p, col[exactIdx]) {
					return
				}
				col = slices.Delete(col, exactIdx, exactIdx+1)
			} else if sameLastCount >= 2 && worstSameIdx >= 0 {
				if !benchPathBetter(p, col[worstSameIdx]) {
					return
				}
				col = slices.Delete(col, worstSameIdx, worstSameIdx+1)
			}
			idx := len(col)
			for i, ex := range col {
				if benchPathBetter(p, ex) {
					idx = i
					break
				}
			}
			if idx < 10 {
				col = slices.Insert(col, idx, p)
				if len(col) > 10 {
					col = col[:10]
				}
			}
		} else {
			for i, ex := range col {
				if ex.last == p.last {
					if !benchPathBetter(p, ex) {
						return
					}
					col = slices.Delete(col, i, i+1)
					break
				}
			}
			idx := len(col)
			for i, ex := range col {
				if benchPathBetter(p, ex) {
					idx = i
					break
				}
			}
			if idx < 8 {
				col = slices.Insert(col, idx, p)
				if len(col) > 8 {
					col = col[:8]
				}
			}
		}
		paths[end] = col
	}

	type beamInfo struct {
		p        *benchPath
		edges    map[string]int
		w1ID     int32
		w2ID     int32 // prev.last (for trigram)
		hasTgPar bool  // true iff (w2ID, w1ID) exists as a bigram in lm
		splitP   int
	}
	var beamBuf [10]beamInfo
	var seenTexts [32]string

	for start := 0; start < n; start++ {
		if len(paths[start]) == 0 {
			continue
		}
		if raw[start] == '\'' {
			for _, p := range paths[start] {
				retain(p, start+1)
			}
			continue
		}
		beamLen := len(paths[start])
		for bi, p := range paths[start] {
			var em map[string]int
			if p.last != "" {
				if pid, ok := d.wordMap[p.last]; ok {
					em = d.edgeMap[pid]
				}
			}
			w1 := wordID(p.last)
			w2 := int32(-1)
			hasTgPar := false
			if d.lm != nil && p.count >= 1 && p.prev != nil && p.prev.last != "" {
				w2 = wordID(p.prev.last)
				if w2 >= 0 && w1 >= 0 {
					hasTgPar = d.lm.BigramIndex(uint32(w2), uint32(w1)) >= 0
				}
			}
			sp := 0
			if p.count > 0 {
				sp = 768
			}
			beamBuf[bi] = beamInfo{p: p, edges: em, w1ID: w1, w2ID: w2, hasTgPar: hasTgPar, splitP: sp}
		}
		activeBeam := beamBuf[:beamLen]

		for end := start + 1; end <= n; end++ {
			if raw[end-1] == '\'' {
				break
			}
			seg := raw[start:end]
			hasFullPre := d.fullPre[seg]
			hasShrtPre := d.shrtPre[seg]
			if !hasFullPre && !hasShrtPre {
				break
			}
			seenCount := 0
			for shortPass := 0; shortPass < 2; shortPass++ {
				var ids []int
				if shortPass == 0 {
					if !hasFullPre {
						continue
					}
					ids = d.fullIdx[seg]
				} else {
					if !hasShrtPre {
						continue
					}
					ids = d.shrtIdx[seg]
				}
				if len(ids) == 0 {
					continue
				}
				isOneLetterMidShort := shortPass == 1 && (end-start) == 1 && end < n
				midShortPenalty := 0
				if isOneLetterMidShort {
					midShortPenalty = 576
				}
				for _, wid := range ids {
					w := d.base.Words[wid]
					dup := false
					for si := 0; si < seenCount; si++ {
						if seenTexts[si] == w.Text {
							dup = true
							break
						}
					}
					if dup {
						continue
					}
					if seenCount < len(seenTexts) {
						seenTexts[seenCount] = w.Text
						seenCount++
					}
					freq := max(1, w.Freq)
					entryScore := 64*(bits.Len(uint(freq))-1) - 1152
					if shortPass == 1 {
						entryScore -= 192
					}
					curID := int32(-2) // lazily resolved only if admissible bound passes
					beamCap := 8
					if d.lm != nil {
						beamCap = 10
					}
					for bi := range activeBeam {
						b := &activeBeam[bi]
						col := paths[end]
						floor := 0
						hasFloor := len(col) == beamCap
						if hasFloor {
							floor = col[beamCap-1].score
						}
						baseEdge := 0
						if b.edges != nil {
							baseEdge = b.edges[w.Text]
						}
						// Exact admissible bound: lmW2 <= 560, w3Delta <= 384 (0 if !b.hasTgPar).
						maxW2 := baseEdge
						if d.lm != nil && b.w1ID >= 0 && maxW2 < 560 {
							maxW2 = 560
						}
						maxDelta := 0
						if b.hasTgPar {
							maxDelta = 384
						}
						preScore := b.p.score + entryScore - b.splitP - midShortPenalty
						if hasFloor && preScore+maxW2+maxDelta < floor {
							continue
						}
						if curID == -2 {
							curID = wordID(w.Text)
						}
						lmW2 := lmTransitionByID(b.w1ID, curID)
						weight := max(baseEdge, lmW2)
						if curID < 0 {
							maxDelta = 0
						}
						if hasFloor && preScore+weight+maxDelta < floor {
							continue
						}
						w3Delta := 0
						if b.hasTgPar && curID >= 0 {
							w3Delta = lmTrigramDeltaByID(b.w2ID, b.w1ID, curID)
						}
						sc := preScore + weight + w3Delta
						if hasFloor && sc < floor {
							continue
						}
						retain(allocPath(w.Text, sc, b.p.count+1, b.p), end)
					}
				}
			}
		}
	}
	if len(paths[n]) == 0 || paths[n][0].count == 0 {
		return ""
	}
	return paths[n][0].fullText()
}

type longPinyinCase struct {
	category string // "daily", "tech", "homophone", "modern"
	pinyin   string
	want     string
}

// 56 diverse real-world long Pinyin sentences (daily spoken, modern tech/AI/work,
// classic homophone traps, and modern 2024-2026 OOV/spoken collocations).
var longPinyinBenchmarkCases = []longPinyinCase{
	// --- Daily Spoken Chinese (18 sentences) ---
	{"daily", "jintianwanshangqunachifan", "今天晚上去哪吃饭"},
	{"daily", "woxiangxianheniquerenyixia", "我想先和你确认一下"},
	{"daily", "buhaoyisigangcaizaikaihui", "不好意思刚才在开会"},
	{"daily", "meiguanximanmanlai", "没关系慢慢来"},
	{"daily", "bangwodiandianwaimaiduojiabing", "帮我点点外卖多加冰"},
	{"daily", "jintiantianqizhenhaoshihechuqusanbu", "今天天气真好适合出去散步"},
	{"daily", "mingtianzaoshangbadianzaijichangjian", "明天早上八点在机场见"},
	{"daily", "zhegezhoumowomenyiqiqukandianying", "这个周末我们一起去看电影"},
	{"daily", "niyijingchiguowufanlema", "你已经吃过午饭了吗"},
	{"daily", "woxianzaijiuguoquniyihuierdengwo", "我现在就过去你一会儿等我"},
	{"daily", "qingwenfujinyoumeiyouhaochidecanting", "请问附近有没有好吃的餐厅"},
	{"daily", "wobajieguofadaoweixinqunlile", "我把结果发到微信群里了"},
	{"daily", "zhejianshiqingwomenshaohouzaishangliang", "这件事情我们稍后再商量"},
	{"daily", "xiexienibangwodezhegedamang", "谢谢你帮我的这个大忙"},
	{"daily", "jintianxiabandeshihouyoudianduche", "今天下班的时候有点堵车"},
	{"daily", "wohuijialushangmaileyibeibingmeishi", "我回家路上买了一杯冰美式"},
	{"daily", "jintianwanshangwomenchishenmehao", "今天晚上我们吃什么好"},
	{"daily", "womenmingtianshangwuzaikaigehui", "我们明天上午再开个会"},

	// --- Modern Tech / AI / Work (18 sentences) ---
	{"tech", "damoxingdezhuyilijizhi", "大模型的注意力机制"},
	{"tech", "zhegetishicixiaoguobucuo", "这个提示词效果不错"},
	{"tech", "xianzaibaxinbanbenfabudaozhengshihuanjing", "现在把新版本发布到正式环境"},
	{"tech", "shoujishurufacikuzidongtongbu", "手机输入法词库自动同步"},
	{"tech", "diannaoshangdedaimayijingtijiaole", "电脑上的代码已经提交了"},
	{"tech", "weifuwujiagousheji", "微服务架构设计"},
	{"tech", "xiangliangshujukudetuilijiasu", "向量数据库的推理加速"},
	{"tech", "zhinengtigongzuoliuyijingpaoqilaile", "智能体工作流已经跑起来了"},
	{"tech", "huidufabuzhiqianxianzuoyiciyace", "灰度发布之前先做一次压测"},
	{"tech", "suanlibuzudaozhituilibianman", "算力不足导致推理变慢"},
	{"tech", "duomotaimoxingzhichiyuyinshibie", "多模态模型支持语音识别"},
	{"tech", "zhegejiekoudexiangyingshijianhenkuai", "这个接口的响应时间很快"},
	{"tech", "qingshanchuhuancunranhouchongqifuwu", "请删除缓存然后重启服务"},
	{"tech", "bendibushudayuyanmoxing", "本地部署大语言模型"},
	{"tech", "shangxiawenchangduyuelaiyueda", "上下文长度越来越大"},
	{"tech", "xitonggengxinhoujiantiebanhuifuzhengchang", "系统更新后剪贴板恢复正常"},
	{"tech", "gaobingfachangjingxuyaozuohaorongcuo", "高并发场景需要做好容错"},
	{"tech", "dianjiquedingkaishixiazaianzhuang", "点击确定开始下载安装"},

	// --- Classic Homophone Traps (12 sentences) ---
	{"homophone", "woshizaibuzhidaozenmeban", "我实在不知道怎么办"},
	{"homophone", "zhegefangandejishuluxianhenqingxi", "这个方案的技术路线很清晰"},
	{"homophone", "tazaibangongshilirenzhengongzuo", "他在办公室里认真工作"},
	{"homophone", "womenyinggaibawohaozhegejihui", "我们应该把握好这个机会"},
	{"homophone", "niyaozhuyixijiebuyaochucuo", "你要注意细节不要出错"},
	{"homophone", "zhecishiyanjieguoshifenlixiang", "这次实验结果十分理想"},
	{"homophone", "womendouhenxihuanzhegechengshi", "我们都很喜欢这个城市"},
	{"homophone", "qingzaiguidingshijianneiwanchengrenwu", "请在规定时间内完成任务"},
	{"homophone", "zhejianshizhongyuyoulejiejuefangan", "这件事终于有了解决方案"},
	{"homophone", "juedingyihoujiuyaorenzhenzhixing", "决定以后就要认真执行"},
	{"homophone", "woduizhegewentiyouyixiekanfa", "我对这个问题有一些看法"},
	{"homophone", "yigeyuehouwomenzaiqubeijinglvyou", "一个月后我们再去北京旅游"},

	// --- Modern 2024-2026 Spoken & OOV Phrases (8 sentences) ---
	{"modern", "zhegepengyoudeqingxujiazhihengao", "这个朋友的情绪价值很高"},
	{"modern", "renminbihuilvchangqibaochiwending", "人民币汇率长期保持稳定"},
	{"modern", "xinnengyuanqichedezhijiaxiaoguobucuo", "新能源汽车的智驾效果不错"},
	{"modern", "zhegejiudiandesongchiganhenqiang", "这个酒店的松弛感很强"},
	{"modern", "saodijiqirenzhenshihenfangbian", "扫地机器人真是很方便"},
	{"modern", "zhegeshipindezhuyaoneironghenyouqu", "这个视频的主要内容很有趣"},
	{"modern", "woxiangmaiyitaiqingbaobijibendiannao", "我想买一台轻薄笔记本电脑"},
	{"modern", "dajiazaipinglunqufenxiangzijidexiangfa", "大家在评论区分享自己的想法"},
}

func charAccuracy(got, want string) (matched, total int) {
	gr := []rune(got)
	wr := []rune(want)
	total = len(wr)
	n := min(len(gr), len(wr))
	for i := 0; i < n; i++ {
		if gr[i] == wr[i] {
			matched++
		}
	}
	return matched, total
}

func TestViterbiBenchDecoderSyntheticLM(t *testing.T) {
	// Verify that adding MLM1 trigram disambiguates a homophone pair cleanly.
	words := []imepack.Word{
		{Text: "今天", Freq: 100000, Readings: []imepack.Reading{{Full: "jintian", Short: "jt"}}},
		{Text: "天气", Freq: 100000, Readings: []imepack.Reading{{Full: "tianqi", Short: "tq"}}},
		{Text: "真好", Freq: 20000, Readings: []imepack.Reading{{Full: "zhenhao", Short: "zh"}}},
		{Text: "真号", Freq: 30000, Readings: []imepack.Reading{{Full: "zhenhao", Short: "zh"}}}, // artificially higher unigram freq
	}
	packBytes, err := imepack.Encode(false, 1, words)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := imepack.Parse(packBytes)
	if err != nil {
		t.Fatal(err)
	}
	lmBytes, err := imepack.EncodeLM(imepack.LMInput{
		UnkProb: -6.0,
		Unigrams: []imepack.LMUnigram{
			{Text: "今天", Prob: -2.0, BO: -0.4},
			{Text: "天气", Prob: -2.5, BO: -0.3},
			{Text: "真好", Prob: -3.2, BO: 0},
			{Text: "真号", Prob: -4.0, BO: 0},
		},
		Bigrams: []imepack.LMBigram{
			{W1: 0, W2: 1, Prob: -1.0, BO: -0.5},
			{W1: 1, W2: 2, Prob: -1.4, BO: 0},
		},
		Trigrams: []imepack.LMTrigram{
			{W1: 0, W2: 1, W3: 2, Prob: -0.3},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	lm, err := imepack.OpenLM(lmBytes, true)
	if err != nil {
		t.Fatal(err)
	}

	dBase := newViterbiBenchDecoder(pack, nil)
	dLM := newViterbiBenchDecoder(pack, lm)
	if got := dBase.decodeTop1("jintiantianqizhenhao"); got != "今天天气真号" {
		t.Fatalf("expected base-only to pick higher-freq 真号, got %s", got)
	}
	if got := dLM.decodeTop1("jintiantianqizhenhao"); got != "今天天气真好" {
		t.Fatalf("expected LM decoder to pick 今天天气真好, got %s", got)
	}
}

func TestLongPinyinBenchmarkCasesValid(t *testing.T) {
	if len(longPinyinBenchmarkCases) < 50 {
		t.Fatalf("expected >= 50 benchmark sentences, got %d", len(longPinyinBenchmarkCases))
	}
	seen := map[string]bool{}
	for i, tc := range longPinyinBenchmarkCases {
		if tc.pinyin == "" || !imepack.Letters(tc.pinyin) {
			t.Fatalf("case[%d] invalid pinyin %q", i, tc.pinyin)
		}
		if utf8.RuneCountInString(tc.want) < 5 {
			t.Fatalf("case[%d] sentence too short: %q", i, tc.want)
		}
		if seen[tc.pinyin] {
			t.Fatalf("case[%d] duplicate pinyin %q", i, tc.pinyin)
		}
		seen[tc.pinyin] = true
	}
}

// TestLongPinyinRealBenchmark runs the 56-sentence long-Pinyin evaluation comparing:
//  1. base-zh only
//  2. base-zh + libime-lm (without Wanxiang .gram)
//  3. base-zh + libime-lm + Wanxiang .gram
//
// Set IME_RUN_REAL_BENCH=1 (with IME_BASE_PACK, IME_LM_LIBIME_PACK, IME_LM_WANXIANG_PACK)
// to execute against real built packs and assert latency (< 1.5 ms p95) and non-regression.
func TestLongPinyinRealBenchmark(t *testing.T) {
	if os.Getenv("IME_RUN_REAL_BENCH") != "1" {
		t.Skip("set IME_RUN_REAL_BENCH=1 with IME_BASE_PACK, IME_LM_LIBIME_PACK, IME_LM_WANXIANG_PACK to run real 56-sentence benchmark")
	}
	basePath := os.Getenv("IME_BASE_PACK")
	libPath := os.Getenv("IME_LM_LIBIME_PACK")
	wxPath := os.Getenv("IME_LM_WANXIANG_PACK")
	if basePath == "" || libPath == "" || wxPath == "" {
		home, _ := os.UserHomeDir()
		cache := filepath.Join(home, "Library", "Caches", "mypeless", "ime", "v2")
		if basePath == "" {
			basePath = filepath.Join(cache, "base-zh.pack")
		}
		if libPath == "" {
			libPath = filepath.Join(cache, "lm-zh-libime.pack")
		}
		if wxPath == "" {
			wxPath = filepath.Join(cache, "lm-zh.pack")
		}
	}

	baseBytes, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatalf("read base-zh.pack: %v", err)
	}
	basePack, err := imepack.Parse(baseBytes)
	if err != nil {
		t.Fatalf("parse base-zh.pack: %v", err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatalf("read libime lm-zh.pack: %v", err)
	}
	libLM, err := imepack.OpenLM(libBytes, true)
	if err != nil {
		t.Fatalf("open libime lm-zh.pack: %v", err)
	}
	wxBytes, err := os.ReadFile(wxPath)
	if err != nil {
		t.Fatalf("read wanxiang lm-zh.pack: %v", err)
	}
	wxLM, err := imepack.OpenLM(wxBytes, true)
	if err != nil {
		t.Fatalf("open wanxiang lm-zh.pack: %v", err)
	}
	if len(wxBytes) > wanxiangMaxLMBytes {
		t.Fatalf("wanxiang lm-zh.pack %d bytes exceeds %d limit", len(wxBytes), wanxiangMaxLMBytes)
	}

	t.Logf("Packs: base-zh=%d B (%d words) | libime-lm=%d B (%.2f MiB, V=%d B=%d P=%d T=%d) | libime+wx=%d B (%.2f MiB, V=%d B=%d P=%d T=%d)",
		len(baseBytes), len(basePack.Words),
		len(libBytes), float64(len(libBytes))/(1<<20), libLM.UnigramCount(), libLM.BigramCount(), libLM.TrigramParentCount(), libLM.TrigramCount(),
		len(wxBytes), float64(len(wxBytes))/(1<<20), wxLM.UnigramCount(), wxLM.BigramCount(), wxLM.TrigramParentCount(), wxLM.TrigramCount())

	sharedIdx := newBenchBaseIndex(basePack)
	dBase := &viterbiBenchDecoder{benchBaseIndex: sharedIdx, lm: nil}
	dLib := &viterbiBenchDecoder{benchBaseIndex: sharedIdx, lm: libLM}
	dWx := &viterbiBenchDecoder{benchBaseIndex: sharedIdx, lm: wxLM}
	runtime.GC()

	type evalResult struct {
		name      string
		exact     int
		charHit   int
		charTotal int
		latencies []time.Duration
		outputs   []string
	}
	eval := func(name string, dec *viterbiBenchDecoder) evalResult {
		r := evalResult{
			name:      name,
			latencies: make([]time.Duration, 0, len(longPinyinBenchmarkCases)),
			outputs:   make([]string, len(longPinyinBenchmarkCases)),
		}
		// Warm up OS page cache and Go runtime once before timing steady-state decode latency.
		for _, tc := range longPinyinBenchmarkCases {
			_ = dec.decodeTop1(tc.pinyin)
		}
		for i, tc := range longPinyinBenchmarkCases {
			t0 := time.Now()
			got := dec.decodeTop1(tc.pinyin)
			dur := time.Since(t0)
			r.latencies = append(r.latencies, dur)
			r.outputs[i] = got
			if got == tc.want {
				r.exact++
			}
			m, tot := charAccuracy(got, tc.want)
			r.charHit += m
			r.charTotal += tot
		}
		slices.Sort(r.latencies)
		return r
	}

	rBase := eval("base-zh only", dBase)
	rLib := eval("libime-only", dLib)
	rWx := eval("libime+wanxiang", dWx)

	total := len(longPinyinBenchmarkCases)
	for _, r := range []evalResult{rBase, rLib, rWx} {
		p50 := r.latencies[len(r.latencies)/2]
		p95 := r.latencies[int(float64(len(r.latencies)-1)*0.95)]
		t.Logf("%-16s exact=%2d/%2d (%.1f%%)  char=%3d/%3d (%.2f%%)  p50=%v  p95=%v",
			r.name, r.exact, total, 100*float64(r.exact)/float64(total),
			r.charHit, r.charTotal, 100*float64(r.charHit)/float64(r.charTotal), p50, p95)
	}

	var gains, regressions []string
	for i, tc := range longPinyinBenchmarkCases {
		if rLib.outputs[i] != rWx.outputs[i] {
			tag := "DIFF"
			if rWx.outputs[i] == tc.want && rLib.outputs[i] != tc.want {
				tag = "GAIN"
				gains = append(gains, tc.want)
			} else if rLib.outputs[i] == tc.want && rWx.outputs[i] != tc.want {
				tag = "REGR"
				regressions = append(regressions, tc.want)
			}
			t.Logf("  [%s][%s] %s | want=%s | base=%s | libime=%s | wx=%s",
				tag, tc.category, tc.pinyin, tc.want, rBase.outputs[i], rLib.outputs[i], rWx.outputs[i])
		} else if rWx.outputs[i] != tc.want {
			t.Logf("  [MISS][%s] %s | want=%s | base=%s | both=%s",
				tc.category, tc.pinyin, tc.want, rBase.outputs[i], rWx.outputs[i])
		}
	}
	t.Logf("Gains (%d): %v | Regressions (%d): %v", len(gains), gains, len(regressions), regressions)

	if os.Getenv("IME_BENCH_DIAG") == "1" {
		diagPairs := [][2]string{
			{"真好", "适合"}, {"适合", "出去"}, {"真好", "是"}, {"是", "和"}, {"和", "出去"},
			{"早上", "八点"}, {"早上", "吧"}, {"吧", "点"}, {"八点", "在"},
			{"在", "机场"}, {"机场", "见"}, {"在", "及"}, {"及", "常见"},
			{"我", "实在"}, {"实在", "不知道"}, {"我市", "在"}, {"在", "不知道"},
			{"结果", "十分"}, {"十分", "理想"}, {"结果", "是"}, {"是", "分"}, {"分", "理想"},
			{"一台", "轻薄"}, {"轻薄", "笔记本"}, {"轻薄", "笔记本电脑"}, {"一台", "情报"}, {"情报", "笔记本电脑"},
			{"外卖", "多加冰"}, {"外卖", "多"}, {"多", "加冰"}, {"外卖", "多家"}, {"多家", "并"},
			{"我", "把"}, {"把", "结果"}, {"握把", "结果"},
			{"这个", "接口"}, {"接口", "的"}, {"的", "响应"}, {"这个", "借口"}, {"借口", "的"},
		}
		for _, p := range diagPairs {
			lw1, lok1 := libLM.WordID(p[0])
			lw2, lok2 := libLM.WordID(p[1])
			ww1, wok1 := wxLM.WordID(p[0])
			ww2, wok2 := wxLM.WordID(p[1])
			lb, lsc, lbo := int32(-1), int32(0), 0
			if lok1 && lok2 {
				lb = libLM.BigramIndex(lw1, lw2)
				lsc = libLM.Score2Q(lw1, lw2)
				lbo = libLM.TransitionBoost(lw1, lw2)
			}
			wb, wsc, wbo := int32(-1), int32(0), 0
			if wok1 && wok2 {
				wb = wxLM.BigramIndex(ww1, ww2)
				wsc = wxLM.Score2Q(ww1, ww2)
				wbo = wxLM.TransitionBoost(ww1, ww2)
			}
			t.Logf("DIAG %-6s -> %-8s | lib(bi=%v q=%6d boost=%3d) | wx(bi=%v q=%6d boost=%3d)",
				p[0], p[1], lb >= 0, lsc, lbo, wb >= 0, wsc, wbo)
		}
	}

	wxP95 := rWx.latencies[int(float64(len(rWx.latencies)-1)*0.95)]
	if wxP95 > 1500*time.Microsecond {
		t.Errorf("libime+wanxiang p95 latency %v exceeds 1.5ms budget", wxP95)
	}
	if len(regressions) > 0 {
		t.Errorf("libime+wanxiang regressed on %d sentences vs libime-only: %v", len(regressions), regressions)
	}
}
