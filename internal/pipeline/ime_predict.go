package pipeline

import (
	"context"
	"errors"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
	"weak"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	imePredictServerTimeout    = 1200 * time.Millisecond
	imePredictBreakerThreshold = 3
	imePredictBreakerCooldown  = 60 * time.Second
)

var _ domain.IMEPredictBackend = (*Controller)(nil)

type imePredictBreaker struct {
	consecutiveTimeouts atomic.Int32
	openUntilUnixNano   atomic.Int64
	timeoutOverrideNano atomic.Int64
}

func (b *imePredictBreaker) effectiveTimeout() time.Duration {
	if b != nil {
		if d := b.timeoutOverrideNano.Load(); d > 0 {
			return time.Duration(d)
		}
	}
	return imePredictServerTimeout
}

func (b *imePredictBreaker) isOpen(now time.Time) bool {
	if b == nil {
		return false
	}
	until := b.openUntilUnixNano.Load()
	return until > 0 && now.UnixNano() < until
}

func (b *imePredictBreaker) recordSuccess() {
	if b == nil {
		return
	}
	b.consecutiveTimeouts.Store(0)
	b.openUntilUnixNano.Store(0)
}

func (b *imePredictBreaker) recordTimeout(now time.Time) {
	if b == nil {
		return
	}
	if b.consecutiveTimeouts.Add(1) >= imePredictBreakerThreshold {
		b.openUntilUnixNano.Store(now.Add(imePredictBreakerCooldown).UnixNano())
	}
}

var (
	imePredictBreakersMu sync.Mutex
	imePredictBreakers   = make(map[weak.Pointer[Controller]]*imePredictBreaker)
)

func (c *Controller) imePredictBreaker() *imePredictBreaker {
	if c == nil {
		return nil
	}
	wp := weak.Make(c)
	imePredictBreakersMu.Lock()
	defer imePredictBreakersMu.Unlock()
	if b, ok := imePredictBreakers[wp]; ok {
		return b
	}
	b := &imePredictBreaker{}
	imePredictBreakers[wp] = b
	runtime.AddCleanup(c, func(key weak.Pointer[Controller]) {
		imePredictBreakersMu.Lock()
		delete(imePredictBreakers, key)
		imePredictBreakersMu.Unlock()
	}, wp)
	return b
}

// CanIMEPredict reports whether the controller currently has a fast non-Codex
// LLM configured and approved for low-latency IME sentence candidate prediction.
func (c *Controller) CanIMEPredict() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return false
	}
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	client, ok := c.deps.LLM.(domain.IMEPredictClient)
	if !ok || client == nil {
		return false
	}
	if !client.CanIMEPredict(settings) {
		return false
	}
	llmCfg := settings.LLM
	if resolved, err := settings.ResolveLLM(settings.LLM); err == nil {
		llmCfg = resolved
	}
	if c.checkEndpoints(context.Background(), domain.Settings{LLM: llmCfg}) != nil {
		return false
	}
	return true
}

// PredictIMECandidate runs a bounded-latency, side-effect-free IME sentence
// rerank request. It enforces a 1200ms server timeout, an adaptive 3-timeout
// 60s circuit breaker, strict output sanitization, and writes ZERO history,
// ZERO capsule mutations, and ZERO text/pinyin logs.
func (c *Controller) PredictIMECandidate(ctx context.Context, req domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
	if c == nil {
		return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
	}
	started := c.now()
	if err := domain.ValidateAndNormalizeIMEPredictRequest(&req); err != nil {
		return domain.IMEPredictResponse{}, err
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return domain.IMEPredictResponse{}, context.Canceled
	}
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	client, ok := c.deps.LLM.(domain.IMEPredictClient)
	if !ok || client == nil || !client.CanIMEPredict(settings) {
		return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
	}

	breaker := c.imePredictBreaker()
	if breaker.isOpen(c.now()) {
		return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
	}

	llmCfg := settings.LLM
	if resolved, err := settings.ResolveLLM(settings.LLM); err == nil {
		llmCfg = resolved
	}
	if err := c.checkEndpoints(ctx, domain.Settings{LLM: llmCfg}); err != nil {
		return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
	}

	callCtx, cancel := context.WithTimeout(ctx, breaker.effectiveTimeout())
	defer cancel()

	raw, err := client.PredictIMECandidate(callCtx, settings, req)
	if err != nil {
		if errors.Is(err, domain.ErrIMEPredictSkipped) {
			return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
		}
		if errors.Is(err, context.DeadlineExceeded) || (ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded)) {
			breaker.recordTimeout(c.now())
			return domain.IMEPredictResponse{}, context.DeadlineExceeded
		}
		return domain.IMEPredictResponse{}, err
	}

	breaker.recordSuccess()
	latencyMs := max(int64(0), c.now().Sub(started).Milliseconds())
	clean, valid := sanitizeIMEPredictOutput(raw, req)
	if !valid {
		return domain.IMEPredictResponse{
			OK:        true,
			LatencyMs: latencyMs,
		}, nil
	}
	return domain.IMEPredictResponse{
		OK: true,
		Candidates: []domain.IMEPredictCandidate{
			{Text: clean, Reason: "natural"},
		},
		LatencyMs: latencyMs,
	}, nil
}

var (
	imePredictThinkRe            = regexp.MustCompile(`(?is)<think\b[^>]*>.*?</think>`)
	imePredictThinkOpenRe        = regexp.MustCompile(`(?is)<think\b[^>]*>.*$`)
	imePredictThinkCloseRe       = regexp.MustCompile(`(?is)^.*</think>`)
	imePredictCandidateIndexRe   = regexp.MustCompile(`^[1-3]\s*[:：.、]\s*`)
	imePredictExplanationPrefix  = []string{"好的", "建议", "候选", "答案"}
	imePredictValidPinyinSyllSet = buildValidPinyinSyllableSet()
)

func stripIMEPredictThinking(raw string) string {
	s := imePredictThinkRe.ReplaceAllString(raw, "")
	if imePredictThinkCloseRe.MatchString(s) {
		s = imePredictThinkCloseRe.ReplaceAllString(s, "")
	}
	s = imePredictThinkOpenRe.ReplaceAllString(s, "")
	return s
}

func sanitizeIMEPredictOutput(raw string, req domain.IMEPredictRequest) (string, bool) {
	s := stripIMEPredictThinking(raw)
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	// First line only.
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	// Strip control chars and trim surrounding whitespace, quotes, and backticks.
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = trimIMEPredictWrappers(s)
	s = imePredictCandidateIndexRe.ReplaceAllString(s, "")
	s = trimIMEPredictWrappers(s)
	if req.ContextBefore != "" && strings.HasPrefix(s, req.ContextBefore) {
		s = trimIMEPredictWrappers(strings.TrimPrefix(s, req.ContextBefore))
	}
	if s == "" {
		return "", false
	}
	// Reject KEEP (case-insensitive, with or without trailing punctuation).
	if strings.EqualFold(s, "KEEP") || strings.EqualFold(strings.TrimRight(s, ".!。！"), "KEEP") {
		return "", false
	}
	// Reject explanation prefixes.
	for _, prefix := range imePredictExplanationPrefix {
		if strings.HasPrefix(s, prefix) {
			return "", false
		}
	}
	// Require at least one Hanzi character.
	hasHan := false
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			hasHan = true
			break
		}
	}
	if !hasHan {
		return "", false
	}
	// Reject normalized duplicate of topLocal[0].
	norm := normalizeIMEPredictText(s)
	if norm == "" {
		return "", false
	}
	if len(req.TopLocal) > 0 {
		topNorm := normalizeIMEPredictText(req.TopLocal[0])
		if norm == topNorm {
			return "", false
		}
		if req.SelectedPrefix != "" && norm == normalizeIMEPredictText(req.SelectedPrefix+req.TopLocal[0]) {
			return "", false
		}
	}
	// Length plausibility check against estimated syllable count S: [max(2, S-2), S*2+4].
	syllables := estimatePinyinSyllables(req.RawPinyin)
	minRunes := max(2, syllables-2)
	maxRunes := syllables*2 + 4
	runeCount := utf8.RuneCountInString(s)
	if runeCount < minRunes || runeCount > maxRunes {
		return "", false
	}
	return s, true
}

func trimIMEPredictWrappers(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		switch r {
		case '"', '\'', '`', '“', '”', '‘', '’', '「', '」':
			return true
		default:
			return false
		}
	})
}

func normalizeIMEPredictText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// estimatePinyinSyllables estimates the Mandarin syllable count for a validated
// [a-z'] rawPinyin string (supporting continuous pinyin, apostrophe-delimited
// pinyin, and consonant-initial jianpin) with floor max(2, cleanLen/6).
func estimatePinyinSyllables(rawPinyin string) int {
	cleanLen := 0
	for i := 0; i < len(rawPinyin); i++ {
		if rawPinyin[i] != '\'' {
			cleanLen++
		}
	}
	floor := max(2, cleanLen/6)
	total := 0
	for _, seg := range strings.Split(rawPinyin, "'") {
		if seg == "" {
			continue
		}
		total += countSegmentSyllables(seg)
	}
	return max(floor, total)
}

func countSegmentSyllables(seg string) int {
	count := 0
	for i := 0; i < len(seg); {
		matched := 0
		limit := min(6, len(seg)-i)
		for l := limit; l >= 1; l-- {
			cand := seg[i : i+l]
			if _, ok := imePredictValidPinyinSyllSet[cand]; ok {
				// Avoid stealing an initial consonant (e.g. 'n' or 'g') from a
				// following vowel-starting syllable when a shorter valid syllable exists.
				if l > 1 && i+l < len(seg) && isASCIIVowel(seg[i+l]) && (cand[l-1] == 'n' || cand[l-1] == 'g' || cand[l-1] == 'r') {
					if _, shorter := imePredictValidPinyinSyllSet[seg[i:i+l-1]]; shorter {
						continue
					}
				}
				matched = l
				break
			}
		}
		if matched > 0 {
			i += matched
			count++
			continue
		}
		// Jianpin initial fallback (zh/ch/sh or single consonant).
		if i+2 <= len(seg) && (seg[i:i+2] == "zh" || seg[i:i+2] == "ch" || seg[i:i+2] == "sh") {
			i += 2
		} else {
			i++
		}
		count++
	}
	return count
}

func isASCIIVowel(b byte) bool {
	return b == 'a' || b == 'e' || b == 'i' || b == 'o' || b == 'u' || b == 'v'
}

func buildValidPinyinSyllableSet() map[string]struct{} {
	const list = "" +
		"a ai an ang ao " +
		"ba bai ban bang bao bei ben beng bi bian biao bie bin bing bo bu " +
		"ca cai can cang cao ce cen ceng cha chai chan chang chao che chen cheng chi chong chou chu chua chuai chuan chuang chui chun chuo ci cong cou cu cuan cui cun cuo " +
		"da dai dan dang dao de dei den deng di dia dian diao die ding diu dong dou du duan dui dun duo " +
		"e ei en eng er " +
		"fa fan fang fei fen feng fo fou fu " +
		"ga gai gan gang gao ge gei gen geng gong gou gu gua guai guan guang gui gun guo " +
		"ha hai han hang hao he hei hen heng hong hou hu hua huai huan huang hui hun huo " +
		"ji jia jian jiang jiao jie jin jing jiong jiu ju juan jue jun " +
		"ka kai kan kang kao ke kei ken keng kong kou ku kua kuai kuan kuang kui kun kuo " +
		"la lai lan lang lao le lei leng li lia lian liang liao lie lin ling liu lo long lou lu luan lue lun luo lv lve " +
		"ma mai man mang mao me mei men meng mi mian miao mie min ming miu mo mou mu " +
		"na nai nan nang nao ne nei nen neng ni nian niang niao nie nin ning niu nong nou nu nuan nue nun nuo nv nve " +
		"o ou " +
		"pa pai pan pang pao pei pen peng pi pian piao pie pin ping po pou pu " +
		"qi qia qian qiang qiao qie qin qing qiong qiu qu quan que qun " +
		"ran rang rao re ren reng ri rong rou ru rua ruan rui run ruo " +
		"sa sai san sang sao se sen seng sha shai shan shang shao she shei shen sheng shi shou shu shua shuai shuan shuang shui shun shuo si song sou su suan sui sun suo " +
		"ta tai tan tang tao te tei teng ti tian tiao tie ting tong tou tu tuan tui tun tuo " +
		"wa wai wan wang wei wen weng wo wu " +
		"xi xia xian xiang xiao xie xin xing xiong xiu xu xuan xue xun " +
		"ya yan yang yao ye yi yin ying yo yong you yu yuan yue yun " +
		"za zai zan zang zao ze zei zen zeng zha zhai zhan zhang zhao zhe zhei zhen zheng zhi zhong zhou zhu zhua zhuai zhuan zhuang zhui zhun zhuo zi zong zou zu zuan zui zun zuo"
	fields := strings.Fields(list)
	set := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		set[f] = struct{}{}
	}
	return set
}
