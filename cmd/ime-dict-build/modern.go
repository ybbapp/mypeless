package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

type sources map[string][]byte

func (src sources) load(cache, dir string) error {
	var lock struct {
		Files map[string]struct{ URL, SHA256 string }
	}
	b, err := os.ReadFile(filepath.Join("third_party", dir, "lock.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &lock); err != nil {
		return err
	}
	for id, f := range lock.Files {
		name := filepath.Base(f.URL)
		data, err := os.ReadFile(filepath.Join(cache, name))
		download := os.IsNotExist(err)
		if download {
			client := http.Client{Timeout: 5 * time.Minute}
			res, e := client.Get(f.URL)
			if e != nil {
				return e
			}
			if res.StatusCode != 200 {
				res.Body.Close()
				return fmt.Errorf("%s: %s", name, res.Status)
			}
			data, err = io.ReadAll(io.LimitReader(res.Body, 100<<20))
			res.Body.Close()
		}
		if err != nil {
			return err
		}
		if digest(data) != f.SHA256 {
			return fmt.Errorf("%s: unexpected SHA-256 %s", name, digest(data))
		}
		if download {
			if err = publish(cache, name, data); err != nil {
				return err
			}
		}
		src[id] = data
	}
	return nil
}

func english(text string, freq int) entry {
	key := strings.ToLower(strings.ReplaceAll(text, " ", ""))
	return entry{text, key, float64(freq), imepack.Reading{Full: key, Short: key}}
}

func chinese(text, spelling string, freq int) (entry, error) {
	spelling = strings.Map(func(c rune) rune {
		switch c {
		case 'ü', 'ǖ', 'ǘ', 'ǚ', 'ǜ':
			return 'v'
		case '\'':
			return ' '
		}
		if c > 127 {
			return []rune(norm.NFD.String(string(c)))[0]
		}
		return c
	}, strings.ToLower(spelling))
	parts := strings.Fields(spelling)
	key, err := imepack.Syllables(parts)
	return entry{text, strings.Join(parts, " "), float64(freq), key}, err
}

func han(text string) bool {
	return text != "" && strings.IndexFunc(text, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) < 0
}

func bmpHanOnly(text string) bool {
	return text != "" && strings.IndexFunc(text, func(r rune) bool { return r < 0x4E00 || r > 0x9FFF }) < 0
}

func containsHan(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

// Verified Traditional-only duplicates (none in GB2312 Simplified, except 後 -> 后)
// that otherwise pollute Simplified Chinese single-character candidates (e.g. gei -> 給).
var traditionalDuplicateChars = func() map[rune]bool {
	const chars = "給說這個們學時機電來誰讓麼內丟倆準別熱軟寬賊湊孃喲曬潤誒噴釀篩" +
		"萬還過點國對錯覺發開當買從論門該裝車評賣贊為會經業實見長問動進頭間樣種關現後體與無產區馬風飛鳥魚龍書畫語話詞認記試請謝變錢銀鐵銅鋼錄聞聽聲職聯聰興舉舊葉號蟲術補製裏複觀計討訊訪設許詩詳誤課調談諸講謹識證譯議護讀豐貝貞負財貢貧貨販貪貫責貯貴貸費貼貿賀資賈賦質賬賭賴賺賽贈贏" +
		"愛備邊標參層廠場稱處傳創達帶單導東獨斷隊飯費紛復蓋幹剛構購顧廣歸規漢華懷歡環換黃積極際繼紀價駕監堅簡檢將獎節結傑緊驚競靜鏡據劇絕軍墾庫誇塊礦況虧擴藍覽勞樂類離禮歷勵麗聯連練糧兩療遼臨鄰靈領劉樓陸羅嗎邁滿夢滅廟難腦擬寧農歐盤憑齊啟氣棄遷簽潛淺槍強橋親輕傾慶窮驅趨權勸確榮銳殺傷賞燒審滲勝師駛勢釋適樹數帥雙稅順碩絲蘇訴肅雖隨歲孫損縮鎖態湯騰題條廳統圖團脫網圍維衛溫穩務誤習戲細蝦峽狹廈鮮纖賢顯險縣線憲鄉響項蕭銷曉協寫選尋訓壓亞煙嚴顏驗陽揚楊養藥爺頁醫儀藝億憶異陰飲隱應營擁優憂郵猶娛獄預禦員園圓遠願約躍雲運雜災載暫臟擇則戰張漲帳趙針偵鎮陣爭鄭執紙滯鍾鐘終眾週軸晝諸築駐專轉壯狀總縱組鑽" +
		"紑妚"
	m := make(map[rune]bool, len(chars)/3)
	for _, r := range chars {
		m[r] = true
	}
	return m
}()

// Well-known balanced polyphone secondary readings that stay below the 8% ratio threshold
// because their primary reading is ultra-high frequency (e.g., 得 de/dei, 乐 le/yue).
// Rare archaic secondary readings (的/di, 不/fou, 了/liao, 和/hu, 提/di, 内/na, 戏/hu, 核/hu)
// are deliberately excluded so they never inherit primary-reading weights and hijack syllables.
var balancedPolyphoneReadings = map[string][]string{
	"长": {"chang", "zhang"},
	"行": {"xing", "hang"},
	"重": {"zhong", "chong"},
	"乐": {"le", "yue"},
	"还": {"hai", "huan"},
	"得": {"de", "dei"},
	"着": {"zhe", "zhao", "zhuo"},
	"没": {"mei", "mo"},
	"都": {"dou", "du"},
	"会": {"hui", "kuai"},
	"觉": {"jue", "jiao"},
	"调": {"tiao", "diao"},
	"差": {"cha", "chai"},
	"地": {"de", "di"},
	"卡": {"ka", "qia"},
	"模": {"mo", "mu"},
	"埋": {"mai", "man"},
	"秘": {"mi", "bi"},
	"血": {"xue", "xie"},
	"藏": {"cang", "zang"},
	"折": {"zhe", "she"},
	"朝": {"chao", "zhao"},
	"率": {"lv", "shuai"},
	"似": {"si", "shi"},
	"宿": {"su", "xiu"},
	"省": {"sheng", "xing"},
	"盛": {"sheng", "cheng"},
	"塞": {"sai", "se"},
	"厦": {"sha", "xia"},
	"系": {"xi", "ji"},
	"削": {"xue", "xiao"},
	"爪": {"zhua", "zhao"},
	"择": {"ze", "zhai"},
	"粘": {"zhan", "nian"},
}

// Everyday modern/conversational/mobile frequency floors so daily words win cleanly.
var everydayFreqFloor = map[string]int{
	"输入法":  120000,
	"不好意思": 150000,
	"没关系":  120000,
	"怎么样":  150000,
	"应该":   300000,
	"知道":   300000,
	"时候":   250000,
	"觉得":   280000,
	"一下":   500000,
	"一点":   300000,
	"可以":   1500000,
	"没有":   1100000,
	"现在":   900000,
	"然后":   900000,
	"确实":   250000,
	"问题":   520000,
	"测试":   180000,
	"手机":   220000,
	"电脑":   160000,
	"你好":   180000,
	"我们":   1500000,
	"什么":   400000,
	"喜欢":   260000,
	"明天":   120000,
	"今天":   260000,
	"昨天":   120000,
	"天气":   120000,
	"方便":   150000,
	"谢谢":   200000,
	"对不起":  140000,
	"所以":   1700000,
	"因为":   600000,
	"但是":   600000,
	"如果":   500000,
	"已经":   500000,
	"比较":   300000,
	"非常":   300000,
	"或者":   250000,
	"自己":   500000,
	"大家":   300000,
	"东西":   250000,
	"时间":   400000,
	"工作":   300000,
	"公司":   250000,
	"朋友":   220000,
	"电话":   150000,
	"地址":   120000,
	"快递":   100000,
	"外卖":   100000,
	"密码":   120000,
	"验证码":  100000,
	"链接":   120000,
	"截图":   100000,
	"语音":   120000,
	"键盘":   100000,
	"系统":   180000,
	"更新":   150000,
	"升级":   120000,
	"下载":   150000,
	"安装":   120000,
	"登录":   120000,
	"设置":   150000,
	"月":    1200000, // Keep 月 ahead of polyphone 乐(yue)
	"快":    1200000,
	"度":    1300000,
	"模":    220000,
	"拆":    80000,
	"聊":    40000,
	"否":    20000,
	"略":    8000,
}

// Secondary readings whose corpus ratio is slightly above 8% due to fixed idioms
// (e.g. 南无阿弥陀佛) but hijack everyday syllables when typing single characters.
var rareSecondaryBlocklist = map[string][]string{
	"南": {"na"},
}

func keepSingleReading(ch, py string, freq, maxFreq int) bool {
	if freq == maxFreq {
		return true
	}
	if slices.Contains(rareSecondaryBlocklist[ch], py) {
		return false
	}
	if slices.Contains(balancedPolyphoneReadings[ch], py) {
		return true
	}
	return freq >= 100 && float64(freq) >= float64(maxFreq)*0.08
}

func filterSingleChars(ziRows map[string]map[string]int, jichuChars map[rune]bool, lm *languageModel) []entry {
	// Ensure Grade-1 simplified characters missing from both lm_sc.arpa and top jichu are retained.
	essentialChars := map[rune]bool{'谆': true}
	chars := make([]string, 0, len(ziRows))
	for ch := range ziRows {
		chars = append(chars, ch)
	}
	slices.Sort(chars)

	var out []entry
	for _, ch := range chars {
		r, size := utf8.DecodeRuneInString(ch)
		if size != len(ch) || r < 0x4E00 || r > 0x9FFF || traditionalDuplicateChars[r] {
			continue
		}
		readings := ziRows[ch]
		rawMaxFreq := 0
		for _, f := range readings {
			rawMaxFreq = max(rawMaxFreq, f)
		}
		if rawMaxFreq <= 5 && !jichuChars[r] && !essentialChars[r] {
			continue
		}
		var lmCap int
		if lm != nil {
			prob, inLM := lm.unigramProb(ch)
			if !jichuChars[r] && !essentialChars[r] && !inLM {
				continue
			}
			// Damp wildly inflated single-char frequencies in zi.dict.yaml (e.g. 灾=2.45M, 载=3.4M, 乐=690k)
			// when libime-lm confirms the character is not ultra-high-frequency.
			if inLM && prob < -4.2 {
				lmCap = max(100, int(math.Pow(10, float64(prob)+9.5)))
			}
		} else if !jichuChars[r] && !essentialChars[r] && rawMaxFreq < 50 {
			continue
		}
		floor := everydayFreqFloor[ch]
		// Keep readings sorted deterministically.
		pys := make([]string, 0, len(readings))
		for py := range readings {
			pys = append(pys, py)
		}
		slices.Sort(pys)
		for _, py := range pys {
			freq := readings[py]
			if !keepSingleReading(ch, py, freq, rawMaxFreq) {
				continue
			}
			key, err := imepack.Syllables([]string{py})
			if err != nil {
				continue
			}
			// Preserve primary reading freq (with LM sanity cap and optional everyday floor).
			effFreq := freq
			if lmCap > 0 && effFreq > lmCap {
				effFreq = lmCap
			}
			if freq == rawMaxFreq && floor > effFreq {
				effFreq = floor
			}
			out = append(out, entry{ch, py, float64(effFreq), key})
		}
	}
	return out
}

//go:embed modern_supplement.tsv
var modernSupplementTSV string

// Soft size ceiling for base-zh.pack so it stays safely below imepack.MaxBase (40 MiB)
// even with full libime-lm edge fusion enabled.
const (
	baseSoftLimit   = 36 << 20
	jichuQuotaLimit = 400000
)

func parseModernSupplement(raw string) ([]entry, map[string]int, error) {
	var out []entry
	floors := map[string]int{}
	seen := map[string]bool{}
	for lineNo, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		f := strings.Split(trimmed, "\t")
		if len(f) != 3 {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: expected 3 columns, got %d", lineNo+1, len(f))
		}
		text, spelling, weight := f[0], f[1], f[2]
		if !norm.NFC.IsNormalString(text) || len(text) == 0 || len(text) > 144 || !bmpHanOnly(text) {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: invalid text %q", lineNo+1, text)
		}
		if seen[text] {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: duplicate text %q", lineNo+1, text)
		}
		seen[text] = true
		freq, err := strconv.Atoi(weight)
		if err != nil || freq < 1 || freq > 2147483647 {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: invalid freq %q", lineNo+1, weight)
		}
		parts := strings.Split(spelling, " ")
		if len(parts) != utf8.RuneCountInString(text) {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: syllable count mismatch for %q: %q", lineNo+1, text, spelling)
		}
		for _, p := range parts {
			if !imepack.Letters(p) {
				return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: non-MPY1 syllable %q for %q", lineNo+1, p, text)
			}
		}
		x, err := chinese(text, spelling, freq)
		if err != nil {
			return nil, nil, fmt.Errorf("modern_supplement.tsv:%d: %w", lineNo+1, err)
		}
		out = append(out, x)
		if freq > floors[text] {
			floors[text] = freq
		}
	}
	return out, floors, nil
}

// Rank compact raw rows before allocating readings for the retained quota.
func (src sources) entries(aosp []entry, lm *languageModel) ([]entry, []entry, map[string][]entry, error) {
	var zh, en []entry
	supplement, suppFloors, err := parseModernSupplement(modernSupplementTSV)
	if err != nil {
		return nil, nil, nil, err
	}
	ziReadings := map[string]map[string]int{}
	addZi := func(ch, py string, freq int) {
		if !bmpHanOnly(ch) || utf8.RuneCountInString(ch) != 1 || freq < 1 {
			return
		}
		m := ziReadings[ch]
		if m == nil {
			m = map[string]int{}
			ziReadings[ch] = m
		}
		m[py] += freq
	}

	type row struct {
		text, code string
		freq       int
	}
	var jichuRows, mixedRows []row
	for _, id := range []string{"zi", "mixed", "jichu", "en"} {
		for line := range strings.Lines(string(src[id])) {
			text, tail, ok := strings.Cut(strings.TrimSpace(line), "\t")
			if !ok || strings.HasPrefix(text, "#") || len(text) > 144 || !norm.NFC.IsNormalString(text) {
				continue
			}
			code, weight, _ := strings.Cut(tail, "\t")
			freq, err := strconv.Atoi(weight)
			if id == "mixed" {
				freq = 1500
			} else if err != nil {
				continue
			}
			switch id {
			case "en":
				x := english(text, max(1, freq))
				if imepack.Letters(x.key.Full) {
					en = append(en, x)
				}
			case "zi":
				if utf8.RuneCountInString(text) != 1 || !bmpHanOnly(text) {
					continue
				}
				x, e := chinese(text, code, max(1, freq))
				if e == nil && len(x.key.Short) == 1 {
					addZi(text, x.key.Full, max(1, freq))
				}
			case "jichu":
				if !bmpHanOnly(text) || utf8.RuneCountInString(text) > 10 {
					continue
				}
				jichuRows = append(jichuRows, row{text, code, max(1, freq)})
			case "mixed":
				if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
					continue
				}
				mixedRows = append(mixedRows, row{text, code, freq})
			}
		}
	}

	// Fill any BMP single char present in AOSP but absent from zi.dict.yaml.
	for _, x := range aosp {
		if utf8.RuneCountInString(x.text) == 1 && bmpHanOnly(x.text) && ziReadings[x.text] == nil {
			addZi(x.text, x.key.Full, rounded(x.freq))
		}
	}

	// Apply everyday and modern supplement frequency floors before ranking jichu top-K.
	for i := range jichuRows {
		if floor, ok := everydayFreqFloor[jichuRows[i].text]; ok && floor > jichuRows[i].freq {
			jichuRows[i].freq = floor
		}
		if floor, ok := suppFloors[jichuRows[i].text]; ok && floor > jichuRows[i].freq {
			jichuRows[i].freq = floor
		}
	}
	slices.SortFunc(jichuRows, func(a, b row) int {
		return cmp.Or(cmp.Compare(b.freq, a.freq), strings.Compare(a.text, b.text), strings.Compare(a.code, b.code))
	})
	jichuRows = jichuRows[:min(len(jichuRows), jichuQuotaLimit)]

	jichuChars := make(map[rune]bool, 6000)
	for _, r := range jichuRows {
		for _, ch := range r.text {
			jichuChars[ch] = true
		}
		x, e := chinese(r.text, r.code, r.freq)
		if e == nil {
			zh = append(zh, x)
		}
	}
	for _, r := range mixedRows {
		x, e := chinese(r.text, r.code, r.freq)
		if e != nil {
			continue
		}
		// Never give pure-ASCII/non-Han phrases (e.g. "iPad Air" -> "IPadAir") a 1-letter short key!
		if !containsHan(r.text) {
			x.key.Short = x.key.Full
		}
		zh = append(zh, x)
	}
	zh = append(zh, filterSingleChars(ziReadings, jichuChars, lm)...)
	zh = append(zh, supplement...)

	domains := map[string][]entry{}
	for line := range strings.Lines(string(src["terms"])) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		f := strings.Split(trimmed, "\t")
		if len(f) < 3 || len(f) > 4 {
			return nil, nil, nil, fmt.Errorf("invalid term %q", line)
		}
		x := english(f[2], 500000)
		if len(f) == 4 {
			var err error
			x, err = chinese(f[2], f[3], 500000)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("invalid term %q", line)
			}
		}
		if f[1] == "base" {
			zh = append(zh, x)
			if len(f) == 3 {
				en = append(en, x)
			}
		}
		if f[0] != "common" {
			x.freq = 1000000
			domains[f[0]] = append(domains[f[0]], x)
		}
	}
	return zh, en, domains, nil
}

func sorted(entries []entry) []entry {
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.text, b.text), cmp.Compare(b.freq, a.freq), strings.Compare(a.spelling, b.spelling))
	})
	return entries
}

func (src sources) build(aosp []byte, host string) (map[string][]byte, error) {
	return src.buildProfile(aosp, host, profileFull)
}

func (src sources) buildProfile(aosp []byte, host, profile string) (map[string][]byte, error) {
	return src.buildProfileWithOptions(aosp, host, profile, false)
}

func (src sources) buildProfileWithOptions(aosp []byte, host, profile string, noLM bool) (map[string][]byte, error) {
	if err := validateProfile(profile); err != nil {
		return nil, err
	}
	old, err := parse(aosp)
	if err != nil {
		return nil, err
	}
	var lm *languageModel
	if src["lm"] != nil {
		lm, err = loadLanguageModel(src["lm"])
		if err != nil {
			return nil, fmt.Errorf("model parse (use --no-assoc to skip): %w", err)
		}
	}
	zh, en, domains, err := src.entries(old, lm)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	var words []imepack.Word
	if profile == profileSeed {
		words = dictionaryWithBudget(sorted(zh), seedBaseLimit, lm, seedBaseMultiCharCap, seedBaseEdgeReserve, seedBaseMaxEdges, false)
	} else {
		words = dictionaryWithLM(sorted(zh), baseSoftLimit, lm)
	}
	files["base-zh.pack"], err = imepack.Encode(false, 1, words)
	if err != nil {
		return nil, err
	}
	if profile == profileSeed && len(files["base-zh.pack"]) > seedBaseLimit {
		return nil, fmt.Errorf("seed base-zh.pack %d exceeds limit %d", len(files["base-zh.pack"]), seedBaseLimit)
	}
	// The desktop resolves Latin runs directly and expects one syllable per Han rune.
	var tsv bytes.Buffer
	seen := map[imepack.Reading]bool{}
	prev := ""
	rows := 0
	for _, x := range zh {
		if !han(x.text) || strings.Count(x.spelling, " ")+1 != utf8.RuneCountInString(x.text) {
			continue
		}
		if prev != x.text {
			clear(seen)
			prev = x.text
		}
		if seen[x.key] {
			continue
		}
		seen[x.key] = true
		fmt.Fprintf(&tsv, "%s\t%s\t%d\n", x.text, x.spelling, rounded(x.freq))
		rows++
	}
	files["readings.tsv"] = tsv.Bytes()
	var enWords []imepack.Word
	if profile == profileSeed {
		enWords = dictionaryWithCap(sorted(en), seedEnglishLimit, seedEnglishMaxWords)
	} else {
		enWords = dictionary(sorted(en), imepack.MaxEnglish)
	}
	files["base-en.pack"], err = imepack.Encode(false, 1, enWords)
	if err != nil {
		return nil, err
	}
	if profile == profileSeed && len(files["base-en.pack"]) > seedEnglishLimit {
		return nil, fmt.Errorf("seed base-en.pack %d exceeds limit %d", len(files["base-en.pack"]), seedEnglishLimit)
	}
	var packs []imepack.Recommendation
	for _, id := range []string{"tech-ai-dev", "tech-semi-ee"} {
		name := "pack-" + id + ".pack"
		b, e := imepack.Encode(false, 1, dictionary(sorted(domains[id]), imepack.MaxDomain))
		if e != nil {
			return nil, e
		}
		files[name] = b
		packs = append(packs, imepack.Recommendation{ID: id, Rev: "1", Bytes: len(b), SHA: digest(b), URL: strings.TrimRight(host, "/") + "/" + name})
	}
	if !imepack.ValidRecommendations(packs) {
		return nil, fmt.Errorf("invalid domain URL %q", host)
	}
	files["domains-manifest.json"], err = json.MarshalIndent(map[string]any{"packs": packs}, "", "  ")
	if err != nil {
		return nil, err
	}
	if lm != nil {
		if profile == profileSeed {
			files["assoc-zh.pack"], err = associationsFromLMBudget(lm, words, seedAssocMaxEdges, seedAssocMinEdges, seedAssocLimit)
		} else {
			files["assoc-zh.pack"], err = associationsFromLM(lm, words)
		}
		if err != nil {
			return nil, fmt.Errorf("association build (use --no-assoc to skip): %w", err)
		}
		if profile == profileFull && !noLM {
			files["lm-zh.pack"], err = buildLMPack(lm, words)
			if err != nil {
				return nil, fmt.Errorf("lm build (use --no-lm to skip): %w", err)
			}
		}
	}
	files[imeBaseManifestFile], err = encodeIMEBaseManifest(profile, files)
	if err != nil {
		return nil, err
	}
	hashes := map[string]any{}
	for name, b := range files {
		hashes[name] = map[string]any{"sha256": digest(b), "bytes": len(b)}
	}
	base := files["base-zh.pack"]
	files["manifest.json"], err = json.MarshalIndent(map[string]any{
		"format": 1, "baseVersion": 1, "words": len(words), "rows": rows,
		"bytes": len(base), "sha256": digest(base),
		"readingsSha256": digest(tsv.Bytes()), "files": hashes,
	}, "", "  ")
	return files, err
}
