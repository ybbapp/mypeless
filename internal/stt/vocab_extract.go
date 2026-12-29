package stt

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

const identifier = `[A-Za-z][A-Za-z0-9]*(?:[-_./][A-Za-z0-9]+)*(?:\+\+)?`

var englishWord = regexp.MustCompile(`\b` + identifier)
var fullIdentifier = regexp.MustCompile(`^` + identifier + `$`)
var diffToken = regexp.MustCompile(`(?s)` + identifier + `|.`)
var termSuffixes = strings.Fields("模型 引擎 接口 框架 组件 协议 插件 服务 数据库 客户端 服务器 编译器 识别 语音 算法")
var filler = regexp.MustCompile(`我|你|他|她|它|这|那|今天|明天|昨天|刚才|时候|周[一二三四五六日天末]|上午|下午|晚上|早上|马上|左右|之前|之后|一下|然后|就是|其实|可以|需要|请|的|了|吗|吧|啊|嗯|呃|所以|因为|已经|现在|还是|非常|这样|怎么|什么|觉得|认为|东西|方案|问题|事项|接着|使用|打开|关闭|改成|换成|更新|检查|一个|还有|说|想|要|做|给|用|不|把|去|是|在|好|先|再|直接|项目|产品|软件|工具|系统`)

func wordSet(words string) map[string]bool {
	set := make(map[string]bool)
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

var everyday = wordSet(`a an the and or but if so because as at by for with from in on to of out off up down into over under through after before between around about during without within against across along until since among behind near above below past inside outside upon per toward
i me my mine myself we us our ours ourselves you your yours yourself he him his himself she her hers herself they them their theirs themselves it its itself this that these those who whom whose which what when where why how whatever someone somebody anyone anything something everyone everything nothing nobody one two three four five six seven eight nine ten first second third next last other another both each every all any some many much few most less more least enough several either neither no none only same such own
am is are was were be been being has have had having do does did done doing will would can could shall should may might must need needs needed want wants wanted wanting like likes liked love hate prefer try tries tried trying seem seems feel feels felt think thinks thought thinking know knows knew known believe understand remember forget mean means meant guess hope wish expect agree decide plan plans
go goes going went gone get gets getting got gotten give gives gave given make makes made making take takes took taken taking come comes coming came see sees saw seen look looks looking looked watch read reading write writing wrote written say says saying said tell told speak talk talking ask asked answer reply send sends sent sending call called calling meet meeting meetings work works working worked play run runs running ran walk stop start started starting finish finished end change changes changed changing add added adding remove removed delete keep kept leave left put set sets setting settings move moved moving bring find found use uses used using help helps helped helping show shows shown open opened close closed turn let lets allow wait stay live buy pay spend build built building create created creating check checks checked checking update updates updated updating fix fixes fixed fixing test tests testing tested review reviewed reviewing choose follow learn learning learned share save saved copy paste search click press type select install download upload support provide include includes including continue happen happens happening happened become became hold reach drive eat drink sleep
yes yeah yep okay ok sure fine thanks thank hello hi hey bye goodbye welcome please sorry great good better best bad worse worst well nice happy sad hard easy big small little large long short tall high low new old young early late important different right wrong true false free real clear simple fast slow quick ready correct full empty possible useful perfect cool awesome amazing beautiful special common general normal public private available main final latest current exact specific
not never always often sometimes usually now then today tomorrow yesterday tonight morning afternoon evening night day days week weeks weekend month months year years time times hour hours minute minutes second seconds later soon already still yet just ever once twice really very too quite almost also even here there back away together probably maybe actually simply finally especially exactly definitely certainly basically however instead rather again please pretty totally quickly easily currently recently immediately anyway perhaps already else further far forward
people person man woman child children friend friends family world life name names place home house school office job team company group part side point way thing things idea ideas question questions problem problems issue issues matter case fact reason result results information example examples number numbers word words sentence text message messages email mail phone computer app application file files folder document page website link data code project projects product service system model user users account password key value list item items version release process status error errors feature features button window screen design request task tasks order report note notes detail details stuff story water food money business customer customers language english chinese monday tuesday wednesday thursday friday saturday sunday january february march april june july august september october november december`)

var brands = wordSet(`Mypeless mygo Codex Xcode Cursor Claude Gemini Qwen GitLab Slack Discord Telegram Notion Obsidian Redis Kubernetes Linux Windows Rust Chrome JetBrains WeChat`)
var chineseNames = regexp.MustCompile(`剪贴板|微信支付|微信|飞书|钉钉|腾讯云|腾讯|阿里云|阿里巴巴|百度|字节跳动|抖音|小红书|华为|小米|通义千问|深度求索|豆包|文心一言|支付宝|淘宝|美团|鸿蒙|微软|谷歌|苹果公司|科大讯飞|企业微信|哔哩哔哩`)
var hanWord = regexp.MustCompile(`^\p{Han}{2,10}$`)
var namedEntity = regexp.MustCompile(`^(?:[赵钱孙李周吴郑王冯陈褚卫蒋沈韩杨朱秦许何吕张孔曹严华金魏陶姜谢邹苏潘范彭鲁马方唐罗梁宋刘林徐黄胡郭高董萧程袁邓傅曾肖叶杜丁钟陆汪余邱顾侯孟龙段雷白江]\p{Han}{1,2}|\p{Han}{2,6}(?:科技|大学|研究院|集团|银行|云计算))$`)
var mixedAlias = regexp.MustCompile(`^(\p{Han}{2,5})([A-Za-z0-9]{2,8})$`)
var transliteration = regexp.MustCompile(`[威伯麦迈派皮莱勒斯克德科扣温沃艾欧姆弗罗瑞普迪特奥蒂埃西吉维布尔贝塔卡纳诺洛拉格巴塞泰雷阿比安达波伊博韦杰凯索]`)

func commonEnglish(word string) bool {
	return everyday[strings.ToLower(word)]
}

func technical(word string, allowTitle bool) bool {
	if len(word) < 2 || len(word) > 32 || !fullIdentifier.MatchString(word) {
		return false
	}
	if brands[word] || slices.Contains(seeds, word) {
		return true
	}
	if commonEnglish(word) {
		return false
	}
	if strings.ContainsAny(word, "0123456789_+") || strings.ContainsAny(word[1:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return true
	}
	if strings.ContainsAny(word, "-./") {
		for _, part := range strings.FieldsFunc(word, func(char rune) bool { return strings.ContainsRune("-./", char) }) {
			if !commonEnglish(part) {
				return true
			}
		}
		return false
	}
	return allowTitle && unicode.IsUpper(rune(word[0]))
}

func candidates(text string) []string {
	words := chineseNames.FindAllString(text, 128)
	for _, span := range englishWord.FindAllStringIndex(text, 512) {
		word := text[span[0]:span[1]]
		prefix := strings.TrimRight(text[:span[0]], " \t　\"'“‘（(")
		prev, _ := utf8.DecodeLastRuneInString(prefix)
		if !technical(word, prefix != "" && !strings.ContainsRune("。！？.!?\r\n", prev)) {
			continue
		}
		words = append(words, word)
		for _, suffix := range termSuffixes {
			if strings.HasPrefix(text[span[1]:], suffix) {
				words = append(words, word+suffix)
				break
			}
		}
	}
	return words
}

func asciiPart(char rune) bool {
	return char < utf8.RuneSelf && (unicode.IsLetter(char) || unicode.IsDigit(char) || char == '-' || char == '_')
}

func nearSpelling(from, to string) bool {
	normalize := func(word string) string {
		return strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "").Replace(word))
	}
	left, right := normalize(from), normalize(to)
	if left == right {
		return true
	}
	if strings.ContainsAny(left+right, "0123456789") {
		return false
	}
	if min(len(left), len(right)) < 3 {
		return false
	}
	distance := make([]int, len(right)+1)
	for index := range distance {
		distance[index] = index
	}
	for row := range left {
		previous := distance[0]
		distance[0]++
		for col := range right {
			cost := 0
			if left[row] != right[col] {
				cost = 1
			}
			previous, distance[col+1] = distance[col+1], min(previous+cost, distance[col]+1, distance[col+1]+1)
		}
	}
	return distance[len(right)] <= min(2, min(len(left), len(right))/3)
}

var homophones = map[string]string{"绘画": "会话", "多看": "多开", "剪切吧": "剪贴板", "剪切板": "剪贴板"}

func crediblePair(from, to string) bool {
	if from == to || !validWord(from) || !validWord(to) {
		return false
	}
	if homophones[from] == to {
		return true
	}
	if hanWord.MatchString(to) && chineseNames.FindString(to) == to && hanWord.MatchString(from) && !filler.MatchString(from) {
		left, right := []rune(from), []rune(to)
		if len(left) != len(right) {
			return false
		}
		different := 0
		for index := range left {
			if left[index] != right[index] {
				different++
			}
		}
		return different == 1
	}
	if !technical(to, false) {
		return false
	}
	if !strings.EqualFold(from, to) && (brands[from] || slices.Contains(seeds, from)) {
		return false
	}
	if mixed := mixedAlias.FindStringSubmatch(from); mixed != nil && strings.HasSuffix(strings.ToLower(to), strings.ToLower(mixed[2])) {
		from = mixed[1]
	}
	if hanWord.MatchString(from) {
		length := utf8.RuneCountInString(from)
		return !filler.MatchString(from) && chineseNames.FindString(from) == "" && length <= min(6, len(to)) && len(transliteration.FindAllString(from, -1))*2 >= length
	}
	return len(from) >= 2 && len(from) <= 32 && fullIdentifier.MatchString(from) && !commonEnglish(from) && nearSpelling(from, to)
}

func AdditionalVocabulary(raw, processed string, terms []string, pairs map[string]string) ([]string, map[string]string) {
	local := candidates(processed)
	identifiers := englishWord.FindAllString(processed, 512)
	known := extractCorrections(raw, processed)
	var extra []string
	for _, word := range terms {
		if !validWord(word) || slices.Contains(local, word) {
			continue
		}
		if slices.Contains(identifiers, word) || (hanWord.MatchString(word) && strings.Contains(processed, word)) {
			extra = append(extra, word)
		}
	}
	additional := make(map[string]string)
	for from, to := range pairs {
		if known[from] != "" || !crediblePair(from, to) || !strings.Contains(raw, from) || !strings.Contains(processed, to) {
			continue
		}
		if strings.Trim(strings.Replace(raw, from, to, 1), " 。.!！?") == strings.Trim(processed, " 。.!！?") {
			additional[from] = to
		}
	}
	return extra, additional
}

func extractCorrections(raw, processed string) map[string]string {
	if raw == processed || raw == "" || processed == "" || len(raw)+len(processed) > 16384 {
		return nil
	}
	trim := func(char rune) bool { return unicode.IsPunct(char) || unicode.IsSpace(char) }
	raw = strings.TrimFunc(raw, trim)
	processed = strings.TrimFunc(processed, trim)
	if crediblePair(raw, processed) {
		return map[string]string{raw: processed}
	}
	left := diffToken.FindAllString(raw, -1)
	right := diffToken.FindAllString(processed, -1)
	start := 0
	for start < min(len(left), len(right)) && left[start] == right[start] {
		start++
	}
	endLeft, endRight := len(left), len(right)
	for endLeft > start && endRight > start && left[endLeft-1] == right[endRight-1] {
		endLeft--
		endRight--
	}
	if endLeft == start || endRight == start || (endLeft-start)*(endRight-start) > 65536 {
		return nil
	}
	lcs := make([][]int, endLeft+1)
	for row := endLeft; row >= start; row-- {
		lcs[row] = make([]int, endRight-start+1)
		if row == endLeft {
			continue
		}
		for col := endRight - 1; col >= start; col-- {
			offset := col - start
			if left[row] == right[col] {
				lcs[row][offset] = 1 + lcs[row+1][offset+1]
			} else {
				lcs[row][offset] = max(lcs[row+1][offset], lcs[row][offset+1])
			}
		}
	}
	matched := start + lcs[start][0] + len(left) - endLeft
	if matched*2 < max(len(left), len(right)) {
		return nil
	}
	pairs := make(map[string]string)
	for row, col := start, start; row < endLeft && col < endRight; {
		if left[row] == right[col] {
			row++
			col++
			continue
		}
		beginLeft, beginRight := row, col
		for row < endLeft || col < endRight {
			if row < endLeft && col < endRight && left[row] == right[col] {
				break
			}
			if col == endRight || (row < endLeft && lcs[row+1][col-start] >= lcs[row][col-start+1]) {
				row++
			} else {
				col++
			}
		}
		if row == beginLeft || col == beginRight {
			continue
		}
		from := strings.TrimSpace(strings.Join(left[beginLeft:row], ""))
		to := strings.TrimSpace(strings.Join(right[beginRight:col], ""))
		single := utf8.RuneCountInString(to) == 1 || utf8.RuneCountInString(from) == 1
		if single || strings.HasSuffix(from, "吧") {
			if beginLeft > 0 && beginRight > 0 && row < len(left) && col < len(right) && crediblePair(left[beginLeft-1]+from+left[row], right[beginRight-1]+to+right[col]) {
				from, to = left[beginLeft-1]+from+left[row], right[beginRight-1]+to+right[col]
			} else if beginLeft > 0 && beginRight > 0 && crediblePair(left[beginLeft-1]+from, right[beginRight-1]+to) {
				from, to = left[beginLeft-1]+from, right[beginRight-1]+to
			} else if row < len(left) && col < len(right) {
				from, to = from+left[row], to+right[col]
			}
		}
		if crediblePair(from, to) {
			pairs[strings.Clone(from)] = strings.Clone(to)
		}
	}
	if matched*3 < 2*max(len(left), len(right)) {
		revised := raw
		for from, to := range pairs {
			revised = strings.ReplaceAll(revised, from, to)
		}
		if revised != processed {
			return nil
		}
	}
	return pairs
}

func (snap VocabularySnapshot) record(from, to string, now int64, device string, pinned bool) bool {
	entry := snap.Corrections[from]
	key := strings.ToLower(to)
	item := snap.Terms[key]
	if !pinned && (entry.Blocked || item.Blocked || (entry.To != "" && entry.To != to)) {
		return false
	}
	if entry.To != to {
		entry = CorrectionEntry{From: from, To: to, DeviceID: device, UpdatedAt: max(now, entry.UpdatedAt)}
	}
	entry.Last = now
	if pinned {
		entry.Pinned, entry.Blocked, entry.Deleted = true, false, false
		entry.UpdatedAt, entry.DeviceID = max(now, entry.UpdatedAt+1), device
	} else {
		entry.Count++
	}
	snap.Corrections[from] = entry
	if item.Text == "" {
		item.Text, item.DeviceID, item.UpdatedAt = to, device, now
	}
	item.Last, item.Count = now, item.Count+3
	item.Aliases = unionAliases(item.Aliases, []string{from})
	snap.Terms[key] = item
	return true
}

func (v *Vocabulary) SetCorrection(from, to string, pinned bool) error {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if !validWord(from) || (pinned && (!validWord(to) || from == to)) {
		return domain.ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.syncMarkdown(); err != nil {
		return err
	}
	next := v.state.clone()
	now := time.Now().UnixNano()
	if pinned {
		next.record(from, to, now, v.deviceID, true)
	} else {
		entry := next.Corrections[from]
		entry.From, entry.Pinned, entry.Blocked = from, false, true
		entry.UpdatedAt, entry.DeviceID = max(now, entry.UpdatedAt+1), v.deviceID
		next.Corrections[from] = entry
	}
	if err := v.save(next); err != nil {
		return err
	}
	v.refreshGlossaryLocked()
	return nil
}

func (v *Vocabulary) BlockCorrection(from string) error {
	return v.SetCorrection(from, "", false)
}

func (snap VocabularySnapshot) enabled(entry CorrectionEntry) bool {
	return snap.canApply(entry) && !snap.Terms[strings.ToLower(entry.From)].Blocked
}

func (snap VocabularySnapshot) canApply(entry CorrectionEntry) bool {
	source := snap.Terms[strings.ToLower(entry.From)]
	return !entry.Blocked && !snap.Terms[strings.ToLower(entry.To)].inactive() && !source.Flagged && (!source.Blocked || source.RejectedBy != "")
}

// PromptGlossary formats the published deterministic glossary snapshot within
// limit runes. Ordering depends solely on Pinned priority and canonical
// lexicographical order (never mutable counts or timestamps) so prompt cache
// prefixes remain byte-identical across dictations.
func (v *Vocabulary) PromptGlossary(limit int) string {
	const prefix = "个人词库与纠错偏好："
	remaining := limit - utf8.RuneCountInString(prefix)
	if remaining <= 0 {
		return ""
	}
	snap := v.glossarySnapshot()
	var entries []CorrectionEntry
	for _, entry := range snap.Corrections {
		if snap.enabled(entry) {
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(left, right CorrectionEntry) int {
		if left.Pinned != right.Pinned {
			if left.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(left.From), strings.ToLower(right.From)),
			strings.Compare(left.From, right.From),
			strings.Compare(left.To, right.To),
		)
	})
	var terms []term
	for _, item := range snap.Terms {
		if !item.inactive() && (item.Pinned || item.Count >= 2) {
			terms = append(terms, item)
		}
	}
	slices.SortFunc(terms, func(left, right term) int {
		if left.Pinned != right.Pinned {
			if left.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(left.Text), strings.ToLower(right.Text)),
			strings.Compare(left.Text, right.Text),
		)
	})
	var parts []string
	seen := map[string]bool{}
	add := func(part, target string) {
		length := utf8.RuneCountInString(part)
		if length <= remaining {
			parts = append(parts, part)
			remaining -= length + 1
			seen[strings.ToLower(target)] = true
		}
	}
	for _, entry := range entries {
		add(entry.From+"→"+entry.To, entry.To)
	}
	for _, item := range terms {
		if !seen[strings.ToLower(item.Text)] {
			add(item.Text, item.Text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return prefix + strings.Join(parts, "；")
}

func (v *Vocabulary) ApplyCorrections(text string) string {
	snap := v.ExportSnapshot()
	var result strings.Builder
	for start := 0; start < len(text); {
		_, width := utf8.DecodeRuneInString(text[start:])
		var best CorrectionEntry
		for _, entry := range snap.Corrections {
			if (!entry.Pinned && entry.Count < 3) || len(entry.From) <= len(best.From) || !strings.HasPrefix(text[start:], entry.From) || !snap.canApply(entry) {
				continue
			}
			end := start + len(entry.From)
			if start > 0 && asciiPart(rune(text[start-1])) && asciiPart(rune(text[start])) || end < len(text) && asciiPart(rune(text[end-1])) && asciiPart(rune(text[end])) {
				continue
			}
			best = entry
		}
		if best.From != "" {
			result.WriteString(best.To)
			start += len(best.From)
		} else {
			result.WriteString(text[start : start+width])
			start += width
		}
	}
	return result.String()
}
