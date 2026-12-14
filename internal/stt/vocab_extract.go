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

var englishWord = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*(?:[-_][A-Za-z0-9]+)*\b`)
var diffToken = regexp.MustCompile(`(?s)[A-Za-z0-9_-]+|.`)
var termSuffixes = strings.Fields("模型 引擎 接口 框架 组件 协议 插件 服务 数据库 客户端 服务器 编译器 识别 语音 算法")
var filler = regexp.MustCompile(`我|你|他|她|我们|这个|那个|今天|明天|一下|然后|就是|其实|可以|需要|请|的|了|吗|吧$|啊|嗯|呃|所以|因为|已经|现在|还是|非常|这样|怎么|什么`)

func commonEnglish(word string) bool {
	switch strings.ToLower(word) {
	case "the", "an", "and", "or", "is", "of", "to", "it", "that", "this", "in", "on", "we", "you", "he", "she", "as", "are", "be", "for", "with", "my", "at", "not", "please", "can", "do", "have", "will", "from", "but", "so", "just", "was":
		return true
	}
	return false
}

func candidates(text string) []string {
	var words []string
	for _, span := range englishWord.FindAllStringIndex(text, 512) {
		word := text[span[0]:span[1]]
		if len(word) < 2 || len(word) > 32 || commonEnglish(word) {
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

func plausible(text string) bool {
	length := utf8.RuneCountInString(text)
	if length < 2 || length > 12 || commonEnglish(text) || filler.MatchString(text) {
		return false
	}
	letters := false
	for _, char := range text {
		if !asciiPart(char) && !unicode.Is(unicode.Han, char) {
			return false
		}
		letters = letters || unicode.IsLetter(char)
	}
	return letters
}

func extractCorrections(raw, processed string) map[string]string {
	if raw == processed || raw == "" || processed == "" || len(raw)+len(processed) > 16384 {
		return nil
	}
	trim := func(char rune) bool { return unicode.IsPunct(char) || unicode.IsSpace(char) }
	left := diffToken.FindAllString(strings.TrimFunc(raw, trim), -1)
	right := diffToken.FindAllString(strings.TrimFunc(processed, trim), -1)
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
	if matched*3 < max(len(left), len(right)) && max(len(left), len(right)) > 4 {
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
		from, to := strings.Join(left[beginLeft:row], ""), strings.Join(right[beginRight:col], "")
		single := utf8.RuneCountInString(to) == 1 || utf8.RuneCountInString(from) == 1
		if beginLeft > 0 && beginRight > 0 && (single || strings.HasSuffix(from, "吧") || (beginRight == 1 && len(right) == 4 && len(left) == 4)) {
			from, to = left[beginLeft-1]+from, right[beginRight-1]+to
		} else if single && row < len(left) && col < len(right) {
			from, to = from+left[row], to+right[col]
		}
		if plausible(strings.TrimSuffix(from, "吧")) && plausible(to) && !strings.EqualFold(from, to) && utf8.RuneCountInString(from) <= 12 {
			pairs[strings.Clone(from)] = strings.Clone(to)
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
		entry.Pinned, entry.Blocked = true, false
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
	return v.save(next)
}

func (v *Vocabulary) BlockCorrection(from string) error {
	return v.SetCorrection(from, "", false)
}

func (snap VocabularySnapshot) enabled(entry CorrectionEntry) bool {
	return !entry.Blocked && !snap.Terms[strings.ToLower(entry.To)].Blocked && !snap.Terms[strings.ToLower(entry.From)].Blocked
}

func (v *Vocabulary) PromptGlossary(limit int) string {
	const prefix = "个人词库与纠错偏好："
	remaining := limit - utf8.RuneCountInString(prefix)
	snap := v.ExportSnapshot()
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
		return cmp.Or(cmp.Compare(right.Count, left.Count), cmp.Compare(right.Last, left.Last), strings.Compare(left.From, right.From))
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
	for _, item := range ranked(snap.Terms) {
		if !seen[strings.ToLower(item.Text)] && (item.Pinned || item.Count >= 2) {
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
			if (!entry.Pinned && entry.Count < 3) || len(entry.From) <= len(best.From) || !strings.HasPrefix(text[start:], entry.From) || !snap.enabled(entry) {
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
