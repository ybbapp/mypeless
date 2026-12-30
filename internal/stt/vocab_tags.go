package stt

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

const (
	tagDev     = "开发"
	tagProduct = "产品"
	tagComm    = "沟通"
)

// untaggedUniversal lists cross-scene, unambiguous tools, OS names, formats,
// and consumer brands that should stay untagged by default.
var untaggedUniversal = wordSet(`pdf excel word powerpoint ppt doc docx xls xlsx csv txt md
github gitlab git macos ios ipados windows linux android icloud iphone ipad macbook airpods youtube linkedin
chrome safari firefox edge zoom teams slack discord telegram wechat qq notion obsidian
api url http https dns vpn ui ux ai cpu gpu dmg pr ci cd ssh cli sdk json html css sql sqlite
openai claude gemini qwen
微信 飞书 钉钉 企业微信 抖音 小红书 支付宝 淘宝 美团 哔哩哔哩 百度 腾讯 阿里巴巴 华为 小米 微软 谷歌 苹果公司`)

var productAcronyms = wordSet(`okr kpi prd mrd brd sop roi gmv dau mau arpu cac ltv nps sla pmf mvp ued`)
var productSuffixes = []string{"需求", "原型", "指标", "看板", "评审", "迭代", "埋点", "漏斗", "留存", "转化率", "路线图", "排期"}
var commAcronyms = wordSet(`faq rfq po nda mou fyi eod ooo rsvp cc bcc`)

var codeFileExts = []string{
	".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".kt", ".java",
	".cpp", ".hpp", ".cc", ".h", ".sql", ".json", ".yaml", ".yml", ".toml", ".sh", ".pb",
}

func normalizeTags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		clean := strings.TrimSpace(tag)
		if clean == "" || strings.ContainsFunc(clean, unicode.IsControl) {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		clean := strings.TrimSpace(tag)
		if clean == "" {
			continue
		}
		if strings.ContainsFunc(clean, unicode.IsControl) {
			return nil, domain.ErrInvalidConfig
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func (item term) effectiveTags() []string {
	if len(item.Tags) > 0 {
		return normalizeTags(item.Tags)
	}
	if cat := strings.TrimSpace(item.Category); cat != "" {
		return []string{cat}
	}
	return nil
}

func (item *term) applyTags(tags []string, now int64, locked bool) bool {
	cleaned := normalizeTags(tags)
	cat := ""
	if len(cleaned) > 0 {
		cat = cleaned[0]
	}
	changed := !slices.Equal(item.Tags, cleaned) || item.Category != cat
	if changed {
		item.Tags = cleaned
		item.Category = cat
		item.TagsUpdatedAt = now
		item.CategoryUpdatedAt = now
	}
	if locked && !item.TagsLocked {
		item.TagsLocked = true
		if !changed {
			// Ensure LWW propagates explicit lock/clear decisions too.
			item.TagsUpdatedAt = now
			item.CategoryUpdatedAt = now
			changed = true
		}
	}
	return changed
}

func hasStrongCodeShape(word string) bool {
	if !fullIdentifier.MatchString(word) {
		return false
	}
	lower := strings.ToLower(word)
	if strings.ContainsAny(word, "_+") {
		return true
	}
	for _, ext := range codeFileExts {
		if strings.HasSuffix(lower, ext) && len(lower) > len(ext) {
			return true
		}
	}
	if strings.Contains(word, "/") {
		parts := strings.Split(word, "/")
		return len(parts) == 2 && parts[0] != "" && parts[1] != "" && (!commonEnglish(parts[0]) || !commonEnglish(parts[1]))
	}
	if strings.Contains(word, "-") {
		return true
	}
	if strings.ContainsAny(word, "0123456789") {
		return true
	}
	// Internal uppercase transition (e.g., AVAudioEngine, gRPC, oMLX, CoreAudio, SwiftUI).
	if len(word) >= 3 && strings.ContainsAny(word[1:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		hasLower := false
		for _, r := range word {
			if unicode.IsLower(r) {
				hasLower = true
				break
			}
		}
		return hasLower
	}
	return false
}

func hasProductSignal(word string) bool {
	lower := strings.ToLower(word)
	if productAcronyms[lower] {
		return true
	}
	for _, suffix := range productSuffixes {
		if strings.HasSuffix(word, suffix) {
			return true
		}
	}
	return false
}

func hasAppContext(app domain.ActiveAppContext) bool {
	return strings.TrimSpace(app.AppName) != "" ||
		strings.TrimSpace(app.BundleID) != "" ||
		strings.TrimSpace(app.WindowTitle) != ""
}

// inferAutoTags returns restrained, high-confidence tags for newly auto-learned
// terms. Generic, everyday, seed, and universal brand words return nil.
func inferAutoTags(word string, app domain.ActiveAppContext) []string {
	clean := strings.TrimSpace(word)
	if clean == "" {
		return nil
	}
	lower := strings.ToLower(clean)
	if untaggedUniversal[lower] || commonEnglish(clean) || containsFold(seeds, clean) {
		return nil
	}
	if hasProductSignal(clean) {
		return []string{tagProduct}
	}
	if hasStrongCodeShape(clean) {
		return []string{tagDev}
	}
	if !hasAppContext(app) {
		return nil
	}
	switch scenes.Classify(app) {
	case domain.SceneCodeComment:
		if isAllLowerASCIIIdent(clean) && len(clean) >= 4 && !brands[clean] {
			return []string{tagDev}
		}
		for _, suffix := range termSuffixes {
			if strings.HasSuffix(clean, suffix) {
				return []string{tagDev}
			}
		}
	case domain.SceneEmail, domain.SceneSocialReply:
		if commAcronyms[lower] {
			return []string{tagComm}
		}
	}
	return nil
}

func isAllLowerASCIIIdent(word string) bool {
	if !fullIdentifier.MatchString(word) {
		return false
	}
	hasLetter := false
	for i := 0; i < len(word); i++ {
		c := word[i]
		if c >= 'A' && c <= 'Z' {
			return false
		}
		if c >= 'a' && c <= 'z' {
			hasLetter = true
		}
	}
	return hasLetter
}

func sceneMatchTags(app domain.ActiveAppContext) []string {
	if !hasAppContext(app) {
		return nil
	}
	switch scenes.Classify(app) {
	case domain.SceneCodeComment:
		return []string{tagDev, "dev", "code", "工程"}
	case domain.SceneEmail, domain.SceneSocialReply:
		return []string{tagComm, "chat", "comm", "邮件"}
	case domain.SceneMeetingNotes:
		return []string{tagProduct, "product", "文档"}
	default:
		return nil
	}
}

func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func tagMatchesWindowTitle(tag, titleLower string) bool {
	if titleLower == "" || utf8.RuneCountInString(tag) < 2 {
		return false
	}
	needle := strings.ToLower(strings.TrimSpace(tag))
	if needle == "" {
		return false
	}
	if !isASCIIOnly(needle) {
		return strings.Contains(titleLower, needle)
	}
	for start := 0; start < len(titleLower); {
		idx := strings.Index(titleLower[start:], needle)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(needle)
		leftOK := pos == 0 || !isASCIIAlphaNum(titleLower[pos-1])
		rightOK := end == len(titleLower) || !isASCIIAlphaNum(titleLower[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func itemTagMatchScore(item term, sceneTags []string, titleLower string) int {
	tags := item.effectiveTags()
	if len(tags) == 0 {
		return 0
	}
	sceneMatched := false
	titleMatched := false
	for _, tag := range tags {
		if !sceneMatched && len(sceneTags) > 0 && containsFold(sceneTags, tag) {
			sceneMatched = true
		}
		if !titleMatched && titleLower != "" && tagMatchesWindowTitle(tag, titleLower) {
			titleMatched = true
		}
		if sceneMatched && titleMatched {
			break
		}
	}
	score := 0
	if sceneMatched {
		score += 1
	}
	if titleMatched {
		score += 2
	}
	return score
}

// prioritizeForTarget stably promotes items whose tags match the current scene
// or window title when items exceed the remaining Top-100 hint slots.
// Untagged items keep their exact relative order without penalty.
func prioritizeForTarget(items []term, target domain.ActiveAppContext, remaining int) []term {
	if remaining <= 0 || len(items) <= remaining {
		return items
	}
	sceneTags := sceneMatchTags(target)
	titleLower := strings.ToLower(strings.TrimSpace(target.WindowTitle))
	if len(sceneTags) == 0 && titleLower == "" {
		return items
	}
	scores := make([]int, len(items))
	hasMatch := false
	for i, item := range items {
		scores[i] = itemTagMatchScore(item, sceneTags, titleLower)
		if scores[i] > 0 {
			hasMatch = true
		}
	}
	if !hasMatch {
		return items
	}
	type scoredTerm struct {
		item  term
		score int
		index int
	}
	rankedItems := make([]scoredTerm, len(items))
	for i, item := range items {
		rankedItems[i] = scoredTerm{item: item, score: scores[i], index: i}
	}
	slices.SortStableFunc(rankedItems, func(a, b scoredTerm) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if a.index < b.index {
			return -1
		}
		if a.index > b.index {
			return 1
		}
		return 0
	})
	out := make([]term, len(items))
	for i, s := range rankedItems {
		out[i] = s.item
	}
	return out
}
