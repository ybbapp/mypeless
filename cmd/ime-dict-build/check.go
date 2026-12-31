package main

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func checkSeed(files map[string][]byte, d imepack.Decoder) error {
	var err error
	baseBytes := len(files["base-zh.pack"])
	enBytes := len(files["base-en.pack"])
	assocBytes := len(files["assoc-zh.pack"])
	totalBytes := baseBytes + enBytes + assocBytes
	if baseBytes > seedBaseLimit {
		return fmt.Errorf("seed base-zh.pack %d exceeds limit %d", baseBytes, seedBaseLimit)
	}
	if enBytes > seedEnglishLimit {
		return fmt.Errorf("seed base-en.pack %d exceeds limit %d", enBytes, seedEnglishLimit)
	}
	if assocBytes > seedAssocLimit {
		return fmt.Errorf("seed assoc-zh.pack %d exceeds limit %d", assocBytes, seedAssocLimit)
	}
	if totalBytes > seedTotalLimit {
		return fmt.Errorf("seed total pack size %d exceeds limit %d", totalBytes, seedTotalLimit)
	}
	if files["lm-zh.pack"] != nil {
		return fmt.Errorf("seed profile must not include lm-zh.pack")
	}
	if err = verifyIMEBaseManifest(files[imeBaseManifestFile], profileSeed, files); err != nil {
		return err
	}

	d.English, err = imepack.ParseEnglish(files["base-en.pack"])
	if err != nil {
		return err
	}
	singleCount, edgeCount := 0, 0
	singleSet := make(map[string]bool, 9000)
	for _, w := range d.Base.Words {
		if utf8.RuneCountInString(w.Text) == 1 {
			singleCount++
			singleSet[w.Text] = true
		}
		edgeCount += len(w.Edges)
	}
	fmt.Printf("seed zh=%d (single=%d, multi=%d, edges=%d, bytes=%d) en=%d (bytes=%d) assoc=%d total=%d\n",
		len(d.Base.Words), singleCount, len(d.Base.Words)-singleCount, edgeCount, baseBytes,
		len(d.English.Words), enBytes, assocBytes, totalBytes)
	if singleCount < 6000 || singleCount > 10000 {
		return fmt.Errorf("unexpected seed single-char count: %d", singleCount)
	}
	for _, ch := range strings.Fields("的 我 你 是 了 在 不 有 这 那 中 国 人 大 来 去 说 看 好 谢 机 脑 输 入 法 什 么 可 以") {
		if !singleSet[ch] {
			return fmt.Errorf("seed base-zh.pack missing essential single char %q", ch)
		}
	}
	if len(d.Base.Words)-singleCount < 15000 {
		return fmt.Errorf("seed multi-char word count too small: %d", len(d.Base.Words)-singleCount)
	}
	if len(d.English.Words) < 5000 {
		return fmt.Errorf("seed English word count too small: %d", len(d.English.Words))
	}
	for _, term := range strings.Fields("GitHub Docker OpenAI iPhone") {
		got := d.CompleteEnglish(strings.ToLower(term), 1)
		if len(got) != 1 || got[0].Text != term {
			return fmt.Errorf("seed English lookup %s: %v", term, got)
		}
	}
	if b := files["assoc-zh.pack"]; b != nil {
		d.Assoc, err = imepack.ParseAssoc(b)
		if err != nil {
			return err
		}
		fmt.Println("seed assoc edges", binary.LittleEndian.Uint32(b[16:]))
		for _, src := range []string{"今天", "微信", "手机"} {
			links := d.Next(src, 5)
			fmt.Println(src, links)
			for _, target := range reviewed[src] {
				if !slices.ContainsFunc(links, func(e imepack.Edge) bool { return e.Target == target }) {
					return fmt.Errorf("seed missing %s -> %s", src, target)
				}
			}
		}
	}
	for _, tc := range []struct{ key, want string }{
		{"nihao", "你好"},
		{"women", "我们"},
		{"jintian", "今天"},
		{"shijian", "时间"},
		{"gongzuo", "工作"},
		{"shouji", "手机"},
		{"diannao", "电脑"},
		{"shurufa", "输入法"},
		{"xiexie", "谢谢"},
		{"buhaoyisi", "不好意思"},
		{"shenme", "什么"},
		{"keyi", "可以"},
	} {
		got := d.Decode(tc.key, "", 5)
		if len(got) == 0 || got[0].Text != tc.want || got[0].Consumed != len(tc.key) {
			return fmt.Errorf("seed expected %s first for %s, got %v", tc.want, tc.key, got)
		}
		fmt.Printf("%s → %s #1\n", tc.key, tc.want)
	}
	return nil
}

func checkModern(files map[string][]byte, d imepack.Decoder) error {
	var err error
	d.English, err = imepack.ParseEnglish(files["base-en.pack"])
	if err != nil {
		return err
	}
	fmt.Printf("zh=%d en=%d\n", len(d.Base.Words), len(d.English.Words))
	if len(d.Base.Words) < 350000 || len(d.Base.Words) > 430000 || len(d.English.Words) < 69000 {
		return fmt.Errorf("unexpected dictionary size: zh=%d en=%d", len(d.Base.Words), len(d.English.Words))
	}
	if len(files["base-zh.pack"]) > baseSoftLimit {
		return fmt.Errorf("base-zh.pack %d exceeds soft limit %d", len(files["base-zh.pack"]), baseSoftLimit)
	}
	for _, term := range strings.Fields("GitHub Docker Kubernetes OpenAI ChatGPT LLM CUDA iPhone") {
		got := d.CompleteEnglish(strings.ToLower(term), 1)
		if len(got) != 1 || got[0].Text != term {
			return fmt.Errorf("English lookup %s: %v", term, got)
		}
	}
	if b := files["assoc-zh.pack"]; b != nil {
		d.Assoc, err = imepack.ParseAssoc(b)
		if err != nil {
			return err
		}
		fmt.Println("edges", binary.LittleEndian.Uint32(b[16:]))
		for _, src := range []string{"今天", "微信", "手机"} {
			links := d.Next(src, 5)
			fmt.Println(src, links)
			for _, target := range reviewed[src] {
				if !slices.ContainsFunc(links, func(e imepack.Edge) bool { return e.Target == target }) {
					return fmt.Errorf("missing %s -> %s", src, target)
				}
			}
		}
	}
	if b := files["lm-zh.pack"]; b != nil {
		lmPack, err := imepack.OpenLM(b, true)
		if err != nil {
			return fmt.Errorf("open lm-zh.pack: %w", err)
		}
		if err := lmPack.Validate(); err != nil {
			return fmt.Errorf("validate lm-zh.pack: %w", err)
		}
		fmt.Printf("lm-zh: bytes=%d unigrams=%d bigrams=%d parents=%d trigrams=%d pool=%d unkProbQ=%d\n",
			len(b), lmPack.UnigramCount(), lmPack.BigramCount(), lmPack.TrigramParentCount(),
			lmPack.TrigramCount(), lmPack.PoolBytes(), lmPack.UnkProbQ())
		if lmPack.UnigramCount() < 50000 || lmPack.BigramCount() < 2000000 || lmPack.TrigramCount() < 1000000 {
			return fmt.Errorf("unexpected lm-zh.pack counts: V=%d B=%d P=%d T=%d",
				lmPack.UnigramCount(), lmPack.BigramCount(), lmPack.TrigramParentCount(), lmPack.TrigramCount())
		}
		wToday, ok1 := lmPack.WordID("今天")
		wWeather, ok2 := lmPack.WordID("天气")
		if !ok1 || !ok2 || lmPack.BigramIndex(wToday, wWeather) < 0 || lmPack.TransitionBoost(wToday, wWeather) <= 0 {
			return fmt.Errorf("lm-zh.pack missing expected bigram 今天 -> 天气")
		}
	}
	check := func(key, want string) error {
		got := d.Decode(key, "", 5)
		for i, c := range got {
			if c.Text == want && c.Consumed == len(key) {
				fmt.Printf("%s → %s #%d\n", key, want, i+1)
				return nil
			}
		}
		return fmt.Errorf("%s missing %s: %v", key, want, got)
	}
	for _, term := range strings.Fields("CoWoS HBM EUV FinFET GAA MOSFET PCB BGA LoRA RAG MoE GitHub Docker Kubernetes OpenAI ChatGPT LLM CUDA iPhone") {
		if err = check(strings.ToLower(term), term); err != nil {
			return err
		}
	}
	for _, item := range [][2]string{
		{"kvcache", "KV Cache"},
		{"liupian", "流片"},
		{"guangkejiao", "光刻胶"},
		{"shike", "蚀刻"},
		{"xianjinfengzhuang", "先进封装"},
		{"dayuyanmoxing", "大语言模型"},
		{"laquqingqiu", "拉取请求"},
		{"weixin", "微信"},
		{"douyin", "抖音"},
		{"xiaohongshu", "小红书"},
		{"suanli", "算力"},
		{"aimoxing", "AI模型"},
		{"yongdocker", "用Docker"},
		{"gith", "GitHub"},
		{"githbu", "GitHub"},
		// R74 modern/workplace/tech/IME checks
		{"songchigan", "松弛感"},
		{"qingxujiazhi", "情绪价值"},
		{"tishici", "提示词"},
		{"xiangliangshujuku", "向量数据库"},
		{"huidufabu", "灰度发布"},
		{"damoxingyingyong", "大模型应用"},
		{"tuilijiasu", "推理加速"},
		{"liantiao", "联调"},
		{"jiantieban", "剪贴板"},
		{"rongcuo", "容错"},
		{"zhinengti", "智能体"},
		{"ciku", "词库"},
		{"citywalk", "citywalk"},
		// Everyday & whole-sentence checks
		{"shurufa", "输入法"},
		{"buhaoyisi", "不好意思"},
		{"jintiantianqizhenhao", "今天天气真好"},
		{"womendouhenxihuan", "我们都很喜欢"},
		// Fuzzy pinyin & typo recovery checks
		{"yingai", "应该"},
		{"zidao", "知道"},
		{"sihou", "时候"},
		{"zende", "真的"},
		{"zenmeyan", "怎么样"},
		{"shuoyi", "所以"},
		{"jvede", "觉得"},
		{"nhiao", "你好"},
		{"womne", "我们"},
		{"shenem", "什么"},
		{"buhaoyis", "不好意思"},
		{"niihao", "你好"},
		{"kyei", "可以"},
		{"woken", "我们"},
		{"xihuna", "喜欢"},
		{"yingagi", "应该"},
		{"nihoa", "你好"},
		{"shenne", "什么"},
		{"wommen", "我们"},
	} {
		if err = check(item[0], item[1]); err != nil {
			return err
		}
	}
	// Polyphone & 2-letter English/Traditional anti-hijack regressions
	for _, item := range []struct {
		key       string
		wantFirst string
		forbidTop []string
	}{
		{"di", "地", []string{"的", "di", "提"}},
		{"fou", "否", []string{"不", "妚", "紑"}},
		{"liao", "聊", []string{"了", "liam", "liar", "Lao"}},
		{"hu", "户", []string{"和", "戏", "核"}},
		{"na", "那", []string{"Na", "内", "南"}},
		{"he", "和", []string{"He", "he"}},
		{"gei", "给", []string{"給"}},
	} {
		got := d.Decode(item.key, "", 5)
		if len(got) == 0 || got[0].Text != item.wantFirst {
			return fmt.Errorf("%s expected first %s, got %v", item.key, item.wantFirst, got)
		}
		for _, bad := range item.forbidTop {
			if slices.ContainsFunc(got, func(c imepack.Candidate) bool { return c.Text == bad }) {
				return fmt.Errorf("%s top-5 hijacked by %s: %v", item.key, bad, got)
			}
		}
	}
	for _, id := range []string{"tech-ai-dev", "tech-semi-ee"} {
		if err = d.AddDomain(files["pack-"+id+".pack"]); err != nil {
			return err
		}
	}
	if err = check("dizhishipei", "低秩适配"); err != nil {
		return err
	}
	return check("quoudianrong", "去耦电容")
}
