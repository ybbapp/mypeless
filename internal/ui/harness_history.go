package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	harnessWideContentBreakpoint float32 = 680
	harnessListWidth             float32 = 276
	harnessContextLimitTokens    int64   = 64000
	harnessListFetchLimit                = 50
)

func init() {
	renderHarnessHistoryHook = renderHarnessHistoryPage
}

// harnessT resolves key from the i18n catalog and falls back to matching
// Chinese/English copy when the key is not yet registered in locales/*.json.
func harnessT(tr *i18n.Translator, lang domain.Language, key, zhFallback, enFallback string, args ...any) string {
	if got := t(tr, lang, key, args...); got != key {
		return got
	}
	fb := enFallback
	if strings.HasPrefix(strings.ToLower(string(lang)), "zh") {
		fb = zhFallback
	}
	if len(args) == 0 {
		return fb
	}
	return fmt.Sprintf(fb, args...)
}

type harnessSessionView struct {
	Session              domain.HarnessSession
	Turns                []domain.HarnessTurn
	TurnsLoaded          bool
	AppName              string
	SceneID              string
	PrimaryKind          string
	Kinds                map[string]bool
	LatestInputTokens    int64
	EarlyExitCount       int
	ErrorCount           int
	AvgDurationMS        int64
	TotalInput           int64
	TotalCached          int64
	TotalOutput          int64
	CacheKnown           bool
	CachePct             int
	SystemContextSummary string
	Preview              string
}

func buildHarnessSessionView(sess domain.HarnessSession, turns []domain.HarnessTurn, loaded bool) harnessSessionView {
	sorted := slices.Clone(turns)
	slices.SortStableFunc(sorted, func(a, b domain.HarnessTurn) int {
		if a.TurnIndex != b.TurnIndex {
			if a.TurnIndex < b.TurnIndex {
				return -1
			}
			return 1
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	view := harnessSessionView{
		Session:     sess,
		Turns:       sorted,
		TurnsLoaded: loaded,
		Kinds:       make(map[string]bool),
		CachePct:    -1,
		Preview:     strings.TrimSpace(sess.Preview),
	}

	var (
		turnIn      int64
		turnOut     int64
		knownIn     int64
		knownCached int64
		knownCount  int
		durSum      int64
		durCount    int64
	)

	for _, turn := range sorted {
		if view.AppName == "" && strings.TrimSpace(turn.AppName) != "" {
			view.AppName = strings.TrimSpace(turn.AppName)
		}
		if view.SceneID == "" && strings.TrimSpace(turn.SceneID) != "" {
			view.SceneID = strings.TrimSpace(turn.SceneID)
		}
		if k := strings.TrimSpace(turn.Kind); k != "" {
			view.Kinds[k] = true
			view.PrimaryKind = k
		}
		if view.SystemContextSummary == "" && strings.TrimSpace(turn.ContextSummary) != "" {
			view.SystemContextSummary = strings.TrimSpace(turn.ContextSummary)
		}
		if turn.EarlyExit {
			view.EarlyExitCount++
		}
		if strings.TrimSpace(turn.ErrorMessage) != "" {
			view.ErrorCount++
		}
		if turn.DurationMS > 0 {
			durSum += turn.DurationMS
			durCount++
		}
		if turn.InputTokens > 0 {
			turnIn += turn.InputTokens
			view.LatestInputTokens = turn.InputTokens
			if turn.CachedTokens >= 0 {
				knownIn += turn.InputTokens
				knownCached += turn.CachedTokens
				knownCount++
			}
		}
		if turn.OutputTokens > 0 {
			turnOut += turn.OutputTokens
		}
	}

	if durCount > 0 {
		view.AvgDurationMS = (durSum + durCount/2) / durCount
	}

	if loaded && len(sorted) > 0 {
		view.TotalInput = turnIn
		if view.TotalInput == 0 && sess.TotalInputTokens > 0 {
			view.TotalInput = sess.TotalInputTokens
		}
		view.TotalOutput = turnOut
		if view.TotalOutput == 0 && sess.TotalOutputTokens > 0 {
			view.TotalOutput = sess.TotalOutputTokens
		}
		if knownCount > 0 && knownIn > 0 {
			view.CacheKnown = true
			view.TotalCached = knownCached
			view.CachePct = calcCachePct(knownIn, knownCached)
		} else {
			view.CacheKnown = false
			view.TotalCached = -1
			view.CachePct = -1
		}
	} else {
		if sess.TotalInputTokens > 0 {
			view.TotalInput = sess.TotalInputTokens
		}
		if sess.TotalOutputTokens > 0 {
			view.TotalOutput = sess.TotalOutputTokens
		}
		if sess.TurnCount <= 1 && sess.TotalInputTokens > 0 {
			view.LatestInputTokens = sess.TotalInputTokens
		}
		if sess.TotalInputTokens > 0 && sess.TotalCachedTokens >= 0 {
			view.CacheKnown = true
			view.TotalCached = sess.TotalCachedTokens
			view.CachePct = calcCachePct(sess.TotalInputTokens, sess.TotalCachedTokens)
		} else {
			view.CacheKnown = false
			view.TotalCached = -1
			view.CachePct = -1
		}
	}

	if view.Preview == "" && len(sorted) > 0 {
		for i := len(sorted) - 1; i >= 0; i-- {
			if raw := strings.TrimSpace(sorted[i].RawInput); raw != "" {
				view.Preview = raw
				break
			}
		}
	}
	return view
}

func calcCachePct(inputTokens, cachedTokens int64) int {
	if inputTokens <= 0 || cachedTokens < 0 {
		return -1
	}
	pct := int((cachedTokens*100 + inputTokens/2) / inputTokens)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func turnCacheState(turn domain.HarnessTurn) (known bool, pct int) {
	if turn.InputTokens <= 0 || turn.CachedTokens < 0 {
		return false, -1
	}
	return true, calcCachePct(turn.InputTokens, turn.CachedTokens)
}

func harnessModelName(sess domain.HarnessSession) string {
	if formatted := domain.FormatModelDisplayName(sess.Model, ""); formatted != "" {
		return formatted
	}
	if m := strings.TrimSpace(sess.Model); m != "" {
		return m
	}
	if h := strings.TrimSpace(sess.Harness); h != "" {
		return harnessProviderDisplayName(h)
	}
	if p := strings.TrimSpace(sess.Provider); p != "" {
		return harnessProviderDisplayName(p)
	}
	return "Codex"
}

func harnessProviderDisplayName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "codex":
		return "Codex"
	case "openai":
		return "OpenAI"
	case "deepseek":
		return "DeepSeek"
	case "gemini", "google":
		return "Gemini"
	case "openrouter":
		return "OpenRouter"
	case "groq":
		return "Groq"
	default:
		return strings.TrimSpace(raw)
	}
}

func harnessReasoningLabel(tr *i18n.Translator, lang domain.Language, effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "auto", "default":
		return ""
	case "none", "off":
		return harnessT(tr, lang, "history.harness.effort.none", "不思考", "No reasoning")
	case "low", "minimal":
		return harnessT(tr, lang, "history.harness.effort.low", "低思考", "Low effort")
	case "medium":
		return harnessT(tr, lang, "history.harness.effort.medium", "中思考", "Medium effort")
	case "high":
		return harnessT(tr, lang, "history.harness.effort.high", "高思考", "High effort")
	default:
		return strings.TrimSpace(effort)
	}
}

func harnessRotationBadge(tr *i18n.Translator, lang domain.Language, reason string, ended bool) (string, badgeTone) {
	r := strings.ToLower(strings.TrimSpace(reason))
	switch r {
	case "", "reuse", "cold_start", "start":
		if !ended {
			return harnessT(tr, lang, "history.harness.rotation.reuse", "活跃", "Active"), toneSuccess
		}
		if r == "reuse" {
			return harnessT(tr, lang, "history.harness.rotation.ended", "已结束", "Ended"), toneNeutral
		}
		return harnessT(tr, lang, "history.harness.rotation.cold_start", "已完成", "Completed"), toneNeutral
	case "token_limit", "context_limit":
		return harnessT(tr, lang, "history.harness.rotation.context_limit", "达上下文上限", "Context limit"), toneWarning
	case "turn_limit":
		return harnessT(tr, lang, "history.harness.rotation.turn_limit", "达轮次上限", "Turn limit"), toneInfo
	case "idle_expired", "idle":
		return harnessT(tr, lang, "history.harness.rotation.idle", "空闲轮换", "Idle reset"), toneNeutral
	case "config_changed":
		return harnessT(tr, lang, "history.harness.rotation.config_changed", "配置变更", "Config changed"), toneInfo
	case "rules":
		return harnessT(tr, lang, "history.harness.rotation.rules", "规则变更", "Rules changed"), toneInfo
	case "error_recovery", "dirty":
		return harnessT(tr, lang, "history.harness.rotation.dirty", "异常重置", "Recovered"), toneDanger
	case "timeout":
		return harnessT(tr, lang, "history.harness.rotation.timeout", "超时轮换", "Timed out"), toneDanger
	case "interrupt":
		return harnessT(tr, lang, "history.harness.rotation.interrupt", "中断轮换", "Interrupted"), toneDanger
	case "manual_reset", "reset":
		return harnessT(tr, lang, "history.harness.rotation.manual_reset", "手动重置", "Manual reset"), toneNeutral
	case "session":
		return harnessT(tr, lang, "history.harness.rotation.session", "切换会话", "Session switch"), toneNeutral
	default:
		return reason, toneNeutral
	}
}

func harnessTurnRotationBadge(tr *i18n.Translator, lang domain.Language, reason string) (string, badgeTone, bool) {
	r := strings.ToLower(strings.TrimSpace(reason))
	if r == "" || r == "reuse" || r == "cold_start" || r == "start" {
		return "", toneNeutral, false
	}
	label, tone := harnessRotationBadge(tr, lang, r, true)
	return label, tone, true
}

func harnessTurnKindBadge(tr *i18n.Translator, lang domain.Language, kind string) (string, badgeTone, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "live_canvas", "live_polish":
		return harnessT(tr, lang, "history.harness.kind.live", "实时字幕", "Live Captions"), toneInfo, true
	case "final_canvas":
		return harnessT(tr, lang, "history.harness.kind.final", "最终润色", "Final Polish"), toneAccent, true
	case "direct_polish", "polish":
		return harnessT(tr, lang, "history.harness.kind.direct", "直出润色", "Direct Polish"), toneSuccess, true
	case "buffer_merge":
		return harnessT(tr, lang, "history.harness.kind.buffer", "草稿合并", "Draft Merge"), toneInfo, true
	case "":
		return "", toneNeutral, false
	default:
		return strings.TrimSpace(kind), toneNeutral, true
	}
}

func harnessCacheBadge(tr *i18n.Translator, lang domain.Language, known bool, pct int) (string, badgeTone) {
	if !known || pct < 0 {
		return harnessT(tr, lang, "history.harness.cacheUnknown", "缓存 未知", "Cache unknown"), toneNeutral
	}
	label := harnessT(tr, lang, "history.harness.cachePct", "缓存 %[1]v%%", "Cache %[1]v%%", pct)
	switch {
	case pct >= 60:
		return label, toneSuccess
	case pct >= 20:
		return label, toneInfo
	default:
		return label, toneWarning
	}
}

func harnessFormatTokenSummary(tr *i18n.Translator, lang domain.Language, input, cached, output int64, cacheKnown bool, cachePct int) string {
	inStr := compactTokens(max(0, input))
	outStr := compactTokens(max(0, output))
	if !cacheKnown {
		if input <= 0 && output <= 0 {
			return harnessT(tr, lang, "history.harness.tokensUnknown", "Token 未知 · 缓 未知", "Tokens unknown")
		}
		return harnessT(tr, lang, "history.harness.tokenLineUnknown",
			"入 %[1]v · 缓 未知 · 出 %[2]v",
			"In %[1]v · Cache unknown · Out %[2]v",
			inStr, outStr,
		)
	}
	cachedStr := compactTokens(max(0, cached))
	return harnessT(tr, lang, "history.harness.tokenLine",
		"入 %[1]v · 缓 %[2]v (%[3]v%%) · 出 %[4]v",
		"In %[1]v · Cache %[2]v (%[3]v%%) · Out %[4]v",
		inStr, cachedStr, cachePct, outStr,
	)
}

func harnessFormatTurnMetrics(tr *i18n.Translator, lang domain.Language, turn domain.HarnessTurn) string {
	known, pct := turnCacheState(turn)
	parts := make([]string, 0, 4)
	if turn.InputTokens > 0 || turn.OutputTokens > 0 || known {
		inStr := formatIntWithCommas(int(max(0, turn.InputTokens)))
		outStr := formatIntWithCommas(int(max(0, turn.OutputTokens)))
		if known {
			cStr := formatIntWithCommas(int(max(0, turn.CachedTokens)))
			parts = append(parts, harnessT(tr, lang, "history.harness.turnTokens",
				"入 %[1]v · 缓 %[2]v (%[3]v%%) · 出 %[4]v",
				"In %[1]v · Cache %[2]v (%[3]v%%) · Out %[4]v",
				inStr, cStr, pct, outStr,
			))
		} else {
			parts = append(parts, harnessT(tr, lang, "history.harness.turnTokensUnknown",
				"入 %[1]v · 缓 未知 · 出 %[2]v",
				"In %[1]v · Cache unknown · Out %[2]v",
				inStr, outStr,
			))
		}
	} else {
		parts = append(parts, harnessT(tr, lang, "history.harness.cacheUnknownShort", "缓 未知", "Cache unknown"))
	}
	if turn.DurationMS > 0 {
		parts = append(parts, fmt.Sprintf("%s ms", formatIntWithCommas(int(turn.DurationMS))))
	}
	return strings.Join(parts, " · ")
}

func harnessRelativeTime(tr *i18n.Translator, lang domain.Language, at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	diff := now.Sub(at)
	if diff >= 0 && diff < time.Minute {
		return harnessT(tr, lang, "history.harness.justNow", "刚刚", "Just now")
	}
	if diff >= time.Minute && diff < time.Hour {
		mins := int(diff / time.Minute)
		return harnessT(tr, lang, "history.harness.minsAgo", "%[1]v 分钟前", "%[1]vm ago", mins)
	}
	if diff >= time.Hour && diff < 6*time.Hour {
		hrs := int(diff / time.Hour)
		return harnessT(tr, lang, "history.harness.hoursAgo", "%[1]v 小时前", "%[1]vh ago", hrs)
	}
	return formatTimestamp(tr, lang, at, now)
}

func harnessShortThreadID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "—"
	}
	if utf8.RuneCountInString(id) <= 10 {
		return id
	}
	runes := []rune(id)
	return string(runes[:6]) + "…" + string(runes[len(runes)-3:])
}

func harnessSceneTag(tr *i18n.Translator, lang domain.Language, appName, sceneID string) string {
	app := strings.TrimSpace(appName)
	sc := ""
	if sid := strings.TrimSpace(sceneID); sid != "" {
		sc = localizedSceneName(tr, lang, sid, sid)
		if sc == sid {
			switch sid {
			case "plain", "default", "polish":
				sc = t(tr, lang, "scenes.builtin.polish")
			}
		}
	}
	if app != "" && sc != "" {
		return app + " · " + sc
	}
	if app != "" {
		return app
	}
	return sc
}

func harnessFilterMatches(view harnessSessionView, kindFilter int, query string) bool {
	if kindFilter > 0 {
		matchedKind := false
		for k := range view.Kinds {
			switch kindFilter {
			case 1: // Polish
				if k == "direct_polish" || k == "polish" || k == "final_canvas" {
					matchedKind = true
				}
			case 2: // Live captions
				if k == "live_canvas" || k == "live_polish" {
					matchedKind = true
				}
			case 3: // Buffer merge
				if k == "buffer_merge" {
					matchedKind = true
				}
			}
		}
		if !matchedKind {
			return false
		}
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	candidates := []string{
		view.Session.ID,
		view.Session.ThreadID,
		view.Session.Model,
		harnessModelName(view.Session),
		view.Session.Provider,
		view.Session.Harness,
		view.Session.Preview,
		view.Session.LastRotationReason,
		view.AppName,
		view.SceneID,
	}
	for _, c := range candidates {
		if c != "" && strings.Contains(strings.ToLower(c), q) {
			return true
		}
	}
	for _, turn := range view.Turns {
		if strings.Contains(strings.ToLower(turn.RawInput), q) ||
			strings.Contains(strings.ToLower(turn.OutputText), q) ||
			strings.Contains(strings.ToLower(turn.AppName), q) ||
			strings.Contains(strings.ToLower(turn.SceneID), q) ||
			strings.Contains(strings.ToLower(turn.ErrorMessage), q) {
			return true
		}
	}
	return false
}

func harnessPrettyJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "{}" {
		return trimmed
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
		return trimmed
	}
	return buf.String()
}

func harnessExportJSON(view harnessSessionView) string {
	payload := struct {
		Session domain.HarnessSession `json:"session"`
		Turns   []domain.HarnessTurn  `json:"turns"`
	}{
		Session: view.Session,
		Turns:   view.Turns,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return ""
	}
	return string(data)
}

func isLongHarnessBlock(text string, maxRunes, maxLines int) bool {
	return utf8.RuneCountInString(text) > maxRunes || strings.Count(text, "\n") >= maxLines
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

func harnessSummaryStatsText(tr *i18n.Translator, lang domain.Language, views []harnessSessionView) string {
	sessCount := len(views)
	totalTurns := 0
	var knownIn, knownCached int64
	knownSessions := 0
	for _, v := range views {
		tc := v.Session.TurnCount
		if len(v.Turns) > tc {
			tc = len(v.Turns)
		}
		totalTurns += tc
		if v.CacheKnown && v.TotalInput > 0 && v.TotalCached >= 0 {
			knownIn += v.TotalInput
			knownCached += v.TotalCached
			knownSessions++
		}
	}
	if knownSessions > 0 && knownIn > 0 {
		avgPct := calcCachePct(knownIn, knownCached)
		return harnessT(tr, lang, "history.harness.summaryWithCache",
			"共 %[1]v 次会话 · %[2]v 轮 · 平均缓存命中 %[3]v%%",
			"%[1]v sessions · %[2]v turns · avg cache hit %[3]v%%",
			sessCount, totalTurns, avgPct,
		)
	}
	return harnessT(tr, lang, "history.harness.summary",
		"共 %[1]v 次会话 · %[2]v 轮",
		"%[1]v sessions · %[2]v turns",
		sessCount, totalTurns,
	)
}

func harnessWindowWidth(s *appState) float32 {
	if s != nil && s.uiCtx != nil {
		return s.uiCtx.Size().Get().Width
	}
	if cur := mygoui.Current(); cur != nil {
		return cur.Size().Get().Width
	}
	return 980
}

// renderHarnessHistoryPage renders View D (Agent multi-turn session history).
func renderHarnessHistoryPage(s *appState, lang domain.Language) {
	icons := getIcons()
	reader, hasReader := s.ctrl.(domain.HarnessHistoryReader)

	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)

	sessions := mygoui.NewSignalFunc([]harnessSessionView(nil), nil)
	loadedOnce := mygoui.NewSignal(!hasReader || reader == nil)
	loading := mygoui.NewSignal(hasReader && reader != nil)
	loadErr := mygoui.NewSignal("")
	query := mygoui.NewSignal("")
	kindFilter := mygoui.NewSignal(0)
	selectedID := mygoui.NewSignal("")
	narrowDetailOpen := mygoui.NewSignal(false)

	var reqGen uint64
	loadAll := func(fromEvent bool) {
		if !hasReader || reader == nil {
			if fromEvent {
				loadedOnce.Set(true)
				sessions.Set(nil)
			}
			return
		}
		reqGen++
		gen := reqGen
		if fromEvent {
			loading.Set(true)
			loadErr.Set("")
		}
		s.runAsync(func() {
			list, err := reader.ListHarnessSessions(ctx, harnessListFetchLimit, 0)
			if err != nil {
				s.post(func() {
					if ctx.Err() != nil || gen != reqGen {
						return
					}
					loading.Set(false)
					loadedOnce.Set(true)
					loadErr.Set(err.Error())
				})
				return
			}
			views := make([]harnessSessionView, 0, len(list))
			for _, sess := range list {
				turns, turnErr := reader.GetHarnessSessionTurns(ctx, sess.ID)
				views = append(views, buildHarnessSessionView(sess, turns, turnErr == nil))
			}
			s.post(func() {
				if ctx.Err() != nil || gen != reqGen {
					return
				}
				loading.Set(false)
				loadedOnce.Set(true)
				sessions.Set(views)
				cur := selectedID.Peek()
				found := false
				for _, v := range views {
					if v.Session.ID == cur {
						found = true
						break
					}
				}
				if !found {
					if len(views) > 0 {
						selectedID.Set(views[0].Session.ID)
					} else {
						selectedID.Set("")
						narrowDetailOpen.Set(false)
					}
				}
			})
		})
	}

	loadSessionTurns := func(sessionID string) {
		if !hasReader || reader == nil || sessionID == "" {
			return
		}
		s.runAsync(func() {
			turns, err := reader.GetHarnessSessionTurns(ctx, sessionID)
			if err != nil {
				return
			}
			s.post(func() {
				if ctx.Err() != nil {
					return
				}
				cur := sessions.Peek()
				next := make([]harnessSessionView, len(cur))
				changed := false
				for i, v := range cur {
					if v.Session.ID == sessionID {
						next[i] = buildHarnessSessionView(v.Session, turns, true)
						changed = true
					} else {
						next[i] = v
					}
				}
				if changed {
					sessions.Set(next)
				}
			})
		})
	}

	filtered := mygoui.NewMemoFunc(func() []harnessSessionView {
		all := sessions.Get()
		kf := kindFilter.Get()
		q := query.Get()
		out := make([]harnessSessionView, 0, len(all))
		for _, v := range all {
			if harnessFilterMatches(v, kf, q) {
				out = append(out, v)
			}
		}
		return out
	}, nil)

	isWide := mygoui.NewMemo(func() bool {
		return harnessWindowWidth(s)-sidebarWidth >= harnessWideContentBreakpoint
	})

	selectedView := mygoui.NewMemo(func() *harnessSessionView {
		list := filtered.Get()
		id := selectedID.Get()
		for i := range list {
			if list[i].Session.ID == id {
				cp := list[i]
				return &cp
			}
		}
		if len(list) > 0 {
			cp := list[0]
			return &cp
		}
		return nil
	})

	mygoui.Watch(func() string {
		list := filtered.Get()
		ids := make([]string, len(list))
		for i, v := range list {
			ids[i] = v.Session.ID
		}
		return strings.Join(ids, "\x00")
	}, func(_, _ string) {
		list := filtered.Peek()
		cur := selectedID.Peek()
		for _, v := range list {
			if v.Session.ID == cur {
				return
			}
		}
		if len(list) > 0 {
			selectedID.Set(list[0].Session.ID)
		} else {
			selectedID.Set("")
			narrowDetailOpen.Set(false)
		}
	})

	watchChange(func() uint64 { return s.snap.Get().LibraryRevision }, func(uint64) {
		loadAll(true)
	})
	loadAll(false)

	selectSession := func(v harnessSessionView) {
		selectedID.Set(v.Session.ID)
		if !isWide.Peek() {
			narrowDetailOpen.Set(true)
		}
		if !v.TurnsLoaded {
			loadSessionTurns(v.Session.ID)
		}
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Top toolbar: search, kind filter, refresh button, and summary line.
		mygoui.Column().Style(
			style.Width(style.Fill),
			style.Padding(10, 20),
			style.Gap(7),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			renderSearch := func() {
				mygoui.SearchField(query).
					Placeholder(harnessT(s.tr, lang, "history.harness.searchPlaceholder",
						"搜索会话内容、应用或模型…",
						"Search sessions, apps, or models…",
					)).
					Label(harnessT(s.tr, lang, "history.harness.searchLabel",
						"搜索 Agent 会话",
						"Search Agent sessions",
					)).
					Style(style.Grow(1), style.MinWidth(160))
			}
			renderFilter := func() {
				mygoui.Segmented(
					kindFilter,
					harnessT(s.tr, lang, "history.harness.filter.all", "全部", "All"),
					harnessT(s.tr, lang, "history.harness.filter.polish", "润色", "Polish"),
					harnessT(s.tr, lang, "history.harness.filter.live", "实时字幕", "Live"),
					harnessT(s.tr, lang, "history.harness.filter.buffer", "草稿合并", "Merge"),
				).Label(harnessT(s.tr, lang, "history.harness.filter.label", "按类型筛选", "Filter by kind")).
					Style(style.NoShrink(true))
			}
			renderRefresh := func() {
				mygoui.Button(harnessT(s.tr, lang, "common.refresh", "刷新", "Refresh")).
					Label(harnessT(s.tr, lang, "history.harness.refresh", "刷新会话列表", "Refresh sessions")).
					Disabled(func() bool { return loading.Get() }).
					Style(style.NoShrink(true), style.Padding(5, 11)).
					OnClick(func() { loadAll(true) })
			}

			mygoui.Show(isWide, func() {
				mygoui.Row().Style(
					style.Width(style.Fill),
					style.Align(style.Center),
					style.Gap(10),
				).Children(func() {
					renderSearch()
					renderFilter()
					renderRefresh()
				})
			}, func() {
				mygoui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
					mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
						renderSearch()
						renderRefresh()
					})
					mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
						renderFilter()
					})
				})
			})

			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(8),
			).Children(func() {
				mygoui.Text(func() string {
					if !loadedOnce.Get() && loading.Get() {
						return harnessT(s.tr, lang, "history.harness.loading", "正在读取会话记录…", "Loading sessions…")
					}
					return harnessSummaryStatsText(s.tr, lang, filtered.Get())
				}).Style(mutedTextStyle, style.FontFeatures("tnum"))

				mygoui.Show(func() bool { return loadErr.Get() != "" }, func() {
					statusBadge(harnessT(s.tr, lang, "history.harness.loadFailed", "读取失败", "Load failed"), toneDanger)
				})
			})
		})

		// Main body: empty state vs responsive master-detail.
		mygoui.Box().Style(
			style.Grow(1),
			style.Width(style.Fill),
			style.Height(0),
		).Children(func() {
			mygoui.Show(func() bool { return loadedOnce.Get() && len(sessions.Get()) == 0 }, func() {
				renderHarnessEmptyState(s, lang, icons)
			}, func() {
				mygoui.Show(func() bool { return loadedOnce.Get() && len(filtered.Get()) == 0 }, func() {
					renderHarnessFilteredEmptyState(s, lang, icons, func() {
						query.Set("")
						kindFilter.Set(0)
					})
				}, func() {
					mygoui.Show(isWide, func() {
						// Wide mode: split pane (fixed left list + adaptive right detail).
						mygoui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
							mygoui.Column().Style(
								style.Width(harnessListWidth),
								style.Height(style.Fill),
								style.NoShrink(true),
								style.BorderWidth(0, 1, 0, 0),
								style.BorderColor(style.Palette.Border),
								style.Background(style.LightDark(lightTokens.WindowBg, darkTokens.WindowBg)),
							).Children(func() {
								renderHarnessSessionList(s, lang, filtered, selectedID, selectSession)
							})

							mygoui.Column().Style(
								style.Grow(1),
								style.Width(0),
								style.Height(style.Fill),
							).Children(func() {
								mygoui.DynamicOn(selectedView.Get, func(view *harnessSessionView) {
									if view == nil {
										return
									}
									renderHarnessSessionDetail(s, lang, *view, false, nil)
								})
							})
						})
					}, func() {
						// Narrow mode: single-column drill-down (list -> detail with back bar).
						mygoui.Show(narrowDetailOpen, func() {
							mygoui.DynamicOn(selectedView.Get, func(view *harnessSessionView) {
								if view == nil {
									return
								}
								renderHarnessSessionDetail(s, lang, *view, true, func() {
									narrowDetailOpen.Set(false)
								})
							})
						}, func() {
							renderHarnessSessionList(s, lang, filtered, selectedID, selectSession)
						})
					})
				})
			})
		})
	})
}

func renderHarnessEmptyState(s *appState, lang domain.Language, icons appIcons) {
	mygoui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Column().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.Padding(56, 24),
			style.Gap(10),
		).Children(func() {
			mygoui.Icon(icons.history).Style(
				style.Width(28),
				style.Height(28),
				style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
			)
			mygoui.Text(harnessT(s.tr, lang, "history.harness.emptyTitle",
				"还没有 Agent 会话记录",
				"No Agent sessions yet",
			)).Style(sectionTitleStyle)
			mygoui.Text(harnessT(s.tr, lang, "history.harness.emptyHint",
				"开启 AI 润色或实时字幕后，每轮上下文、缓存命中和耗时都会记在这里。",
				"Turn on AI polish or live captions to inspect multi-turn context, cache hits, and latency here.",
			)).Style(mutedTextStyle, style.MaxWidth(400), style.TextAlign(style.Center), style.LineHeight(1.5))

			mygoui.Box().Style(style.Height(4))

			mygoui.PrimaryButton(harnessT(s.tr, lang, "history.harness.goSettings",
				"前往配置中心",
				"Open Setup",
			)).Label(harnessT(s.tr, lang, "history.harness.goSettings",
				"前往配置中心",
				"Open Setup",
			)).OnClick(func() {
				s.settingsTab.Set(0)
				s.page.Set(PageSettings)
			})
		})
	})
}

func renderHarnessFilteredEmptyState(s *appState, lang domain.Language, icons appIcons, onClear func()) {
	mygoui.Column().Style(
		style.Width(style.Fill),
		style.Align(style.Center),
		style.Padding(56, 24),
		style.Gap(10),
	).Children(func() {
		mygoui.Icon(icons.history).Style(
			style.Width(24),
			style.Height(24),
			style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
		)
		mygoui.Text(harnessT(s.tr, lang, "history.harness.noMatches",
			"没有匹配的 Agent 会话",
			"No matching Agent sessions",
		)).Style(sectionTitleStyle)
		mygoui.Button(harnessT(s.tr, lang, "history.harness.clearFilter",
			"清除筛选",
			"Clear filters",
		)).OnClick(onClear)
	})
}

func renderHarnessSessionList(
	s *appState,
	lang domain.Language,
	list *mygoui.Memo[[]harnessSessionView],
	selectedID *mygoui.Signal[string],
	onSelect func(harnessSessionView),
) {
	now := s.opts.Now()
	mygoui.ScrollView().Style(style.Width(style.Fill), style.Grow(1)).Children(func() {
		mygoui.Column().Style(
			style.Width(style.Fill),
			style.Padding(10, 10, 24, 10),
			style.Gap(8),
		).Children(func() {
			mygoui.For(
				list.Get,
				func(v harnessSessionView) string {
					return fmt.Sprintf("%s:%d:%d:%v:%d", v.Session.ID, len(v.Turns), v.LatestInputTokens, v.CacheKnown, v.CachePct)
				},
				func(item harnessSessionView) {
					view := item
					renderHarnessSessionListItem(s, lang, view, now, selectedID, func() {
						onSelect(view)
					})
				},
			)
		})
	})
}

func renderHarnessSessionListItem(
	s *appState,
	lang domain.Language,
	view harnessSessionView,
	now time.Time,
	selectedID *mygoui.Signal[string],
	onClick func(),
) {
	sess := view.Session
	modelTitle := harnessModelName(sess)
	relTime := harnessRelativeTime(s.tr, lang, sess.UpdatedAt, now)
	turns := sess.TurnCount
	if len(view.Turns) > turns {
		turns = len(view.Turns)
	}

	metaParts := make([]string, 0, 3)
	if view.AppName != "" {
		metaParts = append(metaParts, view.AppName)
	}
	metaParts = append(metaParts, harnessT(s.tr, lang, "history.harness.turnsCount", "%[1]v 轮", "%[1]v turns", turns))
	if view.LatestInputTokens > 0 {
		metaParts = append(metaParts, harnessT(s.tr, lang, "history.harness.watermarkShort",
			"水位 %[1]v tok", "%[1]v tok", compactTokens(view.LatestInputTokens),
		))
	}
	metaLine := strings.Join(metaParts, " · ")

	rotLabel, rotTone := harnessRotationBadge(s.tr, lang, sess.LastRotationReason, !sess.EndedAt.IsZero())
	cacheLabel, cacheTone := harnessCacheBadge(s.tr, lang, view.CacheKnown, view.CachePct)
	accessLabel := fmt.Sprintf("会话 %s", sess.ID)

	mygoui.ButtonBase().
		Label(accessLabel).
		OnClick(onClick).
		Style(
			style.Width(style.Fill),
			style.Direction(style.Vertical),
			style.Align(style.Stretch),
			style.Padding(10, 12),
			style.Radius(10),
			style.BorderWidth(1),
			style.Gap(5),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			style.Dynamic(func() style.Attr {
				tk := TokensFor(mygoui.Current().Theme().Dark)
				if selectedID.Get() == sess.ID {
					return style.Of(
						style.Background(tk.AccentSoft),
						style.BorderColor(tk.Accent.Alpha(0.45)),
					)
				}
				return style.Of(
					style.Background(tk.CardBg),
					style.BorderColor(tk.Border),
				)
			}),
		).
		Children(func() {
			// Row 1: formal model name + relative time
			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(6),
			).Children(func() {
				mygoui.Text(modelTitle).Style(
					style.Grow(1),
					style.Width(0),
					style.FontSize(13),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
				if relTime != "" {
					mygoui.Text(relTime).Style(
						style.FontSize(11),
						style.TextColor(style.Palette.TextMuted),
						style.FontFeatures("tnum"),
						style.NoShrink(true),
					)
				}
			})

			// Row 2: app · turn count · latest context watermark
			mygoui.Text(metaLine).Style(
				style.Width(style.Fill),
				style.FontSize(11.5),
				style.TextColor(style.Palette.TextMuted),
				style.FontFeatures("tnum"),
				style.SingleLine(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)

			// Row 3: rotation reason badge + cache hit badge
			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Wrap(true),
				style.Gap(5),
			).Children(func() {
				statusBadge(rotLabel, rotTone)
				statusBadge(cacheLabel, cacheTone)
			})

			// Row 4: single-line preview
			if view.Preview != "" {
				mygoui.Text(strings.ReplaceAll(view.Preview, "\n", " ")).Style(
					style.Width(style.Fill),
					style.FontSize(11.5),
					style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
			}
		})
}

func renderHarnessSessionDetail(
	s *appState,
	lang domain.Language,
	view harnessSessionView,
	narrow bool,
	onBack func(),
) {
	sess := view.Session
	modelTitle := harnessModelName(sess)
	shortID := harnessShortThreadID(sess.ThreadID)
	if shortID == "—" {
		shortID = harnessShortThreadID(sess.ID)
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		if narrow && onBack != nil {
			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Gap(10),
				style.Padding(10, 16),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(style.Palette.Border),
				style.Background(style.Palette.Surface),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Button(harnessT(s.tr, lang, "history.harness.backToList",
					"← 返回会话列表",
					"← Back to sessions",
				)).Label(harnessT(s.tr, lang, "history.harness.backToList",
					"← 返回会话列表",
					"← Back to sessions",
				)).Style(style.NoShrink(true), style.Padding(4, 10)).OnClick(onBack)

				mygoui.Text(modelTitle).Style(
					style.Grow(1),
					style.Width(0),
					style.FontSize(13.5),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)

				mygoui.Text(shortID).Style(
					style.Font("Menlo"),
					style.FontSize(11),
					style.TextColor(style.Palette.TextMuted),
					style.NoShrink(true),
				)
			})
		}

		mygoui.ScrollView().Style(style.Width(style.Fill), style.Grow(1)).Children(func() {
			mygoui.Column().Style(
				style.Width(style.Fill),
				style.Padding(12, 18, 28, 18),
				style.Gap(12),
			).Children(func() {
				renderHarnessSummaryCard(s, lang, view, shortID)
				renderHarnessTimeline(s, lang, view)
			})
		})
	})
}

func renderHarnessSummaryCard(
	s *appState,
	lang domain.Language,
	view harnessSessionView,
	shortID string,
) {
	sess := view.Session
	now := s.opts.Now()
	modelTitle := harnessModelName(sess)
	rotLabel, rotTone := harnessRotationBadge(s.tr, lang, sess.LastRotationReason, !sess.EndedAt.IsZero())

	providerParts := make([]string, 0, 2)
	if p := harnessProviderDisplayName(sess.Provider); p != "" {
		providerParts = append(providerParts, p)
	} else if h := harnessProviderDisplayName(sess.Harness); h != "" {
		providerParts = append(providerParts, h)
	}
	if eff := harnessReasoningLabel(s.tr, lang, sess.ReasoningEffort); eff != "" {
		providerParts = append(providerParts, eff)
	}
	providerPill := strings.Join(providerParts, " · ")

	copiedJSON := mygoui.NewSignal(false)
	var cancelCopyJSON func()
	mygoui.OnCleanup(func() {
		if cancelCopyJSON != nil {
			cancelCopyJSON()
		}
	})
	copySessionJSON := func() {
		payload := harnessExportJSON(view)
		if payload == "" {
			return
		}
		s.writeClipboard(payload)
		copiedJSON.Set(true)
		if cancelCopyJSON != nil {
			cancelCopyJSON()
		}
		if s.uiCtx != nil {
			cancelCopyJSON = s.uiCtx.After(1500*time.Millisecond, func() {
				copiedJSON.Set(false)
			})
		}
	}

	sysCtxOpen := mygoui.NewSignal(false)

	turns := sess.TurnCount
	if len(view.Turns) > turns {
		turns = len(view.Turns)
	}
	turnSub := harnessT(s.tr, lang, "history.harness.allCompleted", "全部完成", "All completed")
	if view.EarlyExitCount > 0 && view.ErrorCount > 0 {
		turnSub = harnessT(s.tr, lang, "history.harness.earlyAndErr",
			"含 %[1]v 次早退 · %[2]v 次报错",
			"%[1]v early exit · %[2]v errors",
			view.EarlyExitCount, view.ErrorCount,
		)
	} else if view.EarlyExitCount > 0 {
		turnSub = harnessT(s.tr, lang, "history.harness.earlyExitCount",
			"含 %[1]v 次早退",
			"%[1]v early exit",
			view.EarlyExitCount,
		)
	} else if view.ErrorCount > 0 {
		turnSub = harnessT(s.tr, lang, "history.harness.errorCount",
			"含 %[1]v 次报错",
			"%[1]v errors",
			view.ErrorCount,
		)
	}

	watermarkVal := harnessT(s.tr, lang, "history.harness.unknown", "未知", "Unknown")
	watermarkSub := harnessT(s.tr, lang, "history.harness.capHint", "64k 上限", "64k cap")
	watermarkWarn := false
	if view.LatestInputTokens > 0 {
		watermarkVal = compactTokens(view.LatestInputTokens) + " tok"
		pctCap := int((view.LatestInputTokens*100 + harnessContextLimitTokens/2) / harnessContextLimitTokens)
		watermarkSub = harnessT(s.tr, lang, "history.harness.capPct",
			"64k 上限 · 占 %[1]v%%",
			"%[1]v%% of 64k cap",
			pctCap,
		)
		watermarkWarn = pctCap >= 80
	}

	totalTokenVal := harnessFormatTokenSummary(
		s.tr, lang, view.TotalInput, view.TotalCached, view.TotalOutput, view.CacheKnown, view.CachePct,
	)
	cacheNote := harnessT(s.tr, lang, "history.harness.cacheReported", "基于已上报轮次累计", "Summed from reported turns")
	if !view.CacheKnown {
		cacheNote = harnessT(s.tr, lang, "history.harness.cacheNotReported", "上游未上报缓存命中", "Cache metric not reported")
	} else if view.CachePct == 0 {
		cacheNote = harnessT(s.tr, lang, "history.harness.cacheZeroNote", "实测未命中缓存", "Measured 0% cache hit")
	}

	avgDurVal := "—"
	if view.AvgDurationMS > 0 {
		avgDurVal = fmt.Sprintf("%s ms", formatIntWithCommas(int(view.AvgDurationMS)))
	}
	lifecycleStatus := harnessT(s.tr, lang, "history.harness.stateActive", "活跃中", "Active")
	if !sess.EndedAt.IsZero() {
		lifecycleStatus = harnessT(s.tr, lang, "history.harness.stateRotated", "已轮换", "Rotated")
	}
	latencySub := fmt.Sprintf("%s · %s", shortID, lifecycleStatus)

	timeRangeParts := make([]string, 0, 3)
	if sceneTag := harnessSceneTag(s.tr, lang, view.AppName, view.SceneID); sceneTag != "" {
		timeRangeParts = append(timeRangeParts, sceneTag)
	}
	if !sess.StartedAt.IsZero() {
		startStr := formatTimestamp(s.tr, lang, sess.StartedAt, now)
		if !sess.EndedAt.IsZero() {
			endStr := sess.EndedAt.In(now.Location()).Format("15:04")
			timeRangeParts = append(timeRangeParts, fmt.Sprintf("%s – %s", startStr, endStr))
		} else {
			timeRangeParts = append(timeRangeParts, harnessT(s.tr, lang, "history.harness.startedAt",
				"开始于 %[1]v", "Started %[1]v", startStr,
			))
		}
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Padding(12, 16), style.Gap(9)).Children(func() {
		// Top row: model title + provider pill + rotation badge + copy JSON
		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			mygoui.Row().Style(
				style.Align(style.Center),
				style.Gap(8),
				style.Wrap(true),
				style.Grow(1),
				style.MinWidth(160),
			).Children(func() {
				mygoui.Text(modelTitle).Style(
					style.FontSize(15.5),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
				if providerPill != "" {
					statusBadge(providerPill, toneNeutral)
				}
				statusBadge(rotLabel, rotTone)
			})

			mygoui.Button(func() string {
				if copiedJSON.Get() {
					return harnessT(s.tr, lang, "history.harness.copied", "已复制", "Copied")
				}
				return harnessT(s.tr, lang, "history.harness.copyJSON", "复制 JSON", "Copy JSON")
			}).Label(harnessT(s.tr, lang, "history.harness.copyJSONLabel", "复制会话 JSON", "Copy session JSON")).
				Style(style.NoShrink(true), style.Padding(4, 10), style.FontSize(11.5)).
				OnClick(copySessionJSON)
		})

		if len(timeRangeParts) > 0 {
			mygoui.Text(strings.Join(timeRangeParts, " · ")).Style(
				style.Width(style.Fill),
				mutedTextStyle,
				style.FontFeatures("tnum"),
			)
		}

		// 4-tile KPI strip (Wrap true)
		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Wrap(true),
			style.Gap(7),
		).Children(func() {
			renderHarnessKPITile(
				harnessT(s.tr, lang, "history.harness.kpi.turns", "对话轮数", "Turns"),
				harnessT(s.tr, lang, "history.harness.turnsCount", "%[1]v 轮", "%[1]v turns", turns),
				turnSub,
				false,
				1,
				120,
			)
			renderHarnessKPITile(
				harnessT(s.tr, lang, "history.harness.contextWatermark", "最近单轮水位", "Latest Turn Context"),
				watermarkVal,
				watermarkSub,
				watermarkWarn,
				1,
				132,
			)
			renderHarnessKPITile(
				harnessT(s.tr, lang, "history.harness.kpi.tokens", "累计 Token", "Total Tokens"),
				totalTokenVal,
				cacheNote,
				false,
				1.6,
				248,
			)
			renderHarnessKPITile(
				harnessT(s.tr, lang, "history.harness.kpi.latency", "平均单轮耗时", "Avg Turn Latency"),
				avgDurVal,
				latencySub,
				false,
				0.9,
				124,
			)
		})

		// Collapsible session system context summary (if present)
		if view.SystemContextSummary != "" {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
				mygoui.ButtonBase().
					Label(harnessT(s.tr, lang, "history.harness.toggleSystemContext", "查看会话系统上下文", "Toggle session context")).
					OnClick(func() { sysCtxOpen.Set(!sysCtxOpen.Peek()) }).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.Start),
						style.Gap(4),
						style.Padding(2, 0),
						style.Cursor(style.CursorPointer),
					).
					Children(func() {
						mygoui.Text(func() string {
							if sysCtxOpen.Get() {
								return "▾ " + harnessT(s.tr, lang, "history.harness.hideSystemContext", "收起本会话系统上下文", "Hide session context")
							}
							return "▸ " + harnessT(s.tr, lang, "history.harness.showSystemContext", "查看本会话系统上下文", "View session context")
						}).Style(
							style.FontSize(12),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.Accent),
						)
					})

				mygoui.Show(sysCtxOpen, func() {
					mygoui.Column().Style(
						style.Width(style.Fill),
						style.BorderWidth(0, 0, 0, 2),
						style.BorderColor(style.LightDark(lightTokens.QuoteBar, darkTokens.QuoteBar)),
						style.Padding(4, 0, 4, 10),
						style.Gap(4),
					).Children(func() {
						mygoui.Text(view.SystemContextSummary).Style(
							style.Width(style.Fill),
							style.FontSize(12),
							style.LineHeight(1.45),
							style.TextColor(style.Palette.TextMuted),
						)
					})
				})
			})
		}
	})
}

func renderHarnessKPITile(label, value, sub string, warn bool, grow, minW float32) {
	mygoui.Column().Style(
		subtleCardStyle,
		style.Grow(grow),
		style.MinWidth(minW),
		style.Padding(7, 10),
		style.Gap(2),
	).Children(func() {
		mygoui.Text(label).Style(
			style.Width(style.Fill),
			style.FontSize(11),
			style.FontWeight(style.Medium),
			style.TextColor(style.Palette.TextMuted),
		)
		valColor := style.Palette.Text
		if warn {
			valColor = style.LightDark(lightTokens.Warning, darkTokens.Warning)
		}
		mygoui.Text(value).Style(
			style.Width(style.Fill),
			style.FontSize(12),
			style.FontWeight(style.Semibold),
			style.TextColor(valColor),
			style.FontFeatures("tnum"),
			style.LineHeight(1.3),
		)
		if sub != "" {
			mygoui.Text(sub).Style(
				style.Width(style.Fill),
				style.FontSize(11),
				style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
				style.FontFeatures("tnum"),
				style.LineHeight(1.25),
			)
		}
	})
}

func renderHarnessTimeline(s *appState, lang domain.Language, view harnessSessionView) {
	turns := view.Turns
	mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
		).Children(func() {
			mygoui.Text(harnessT(s.tr, lang, "history.harness.timelineTitle",
				"多轮上下文时间轴",
				"Multi-turn Context Timeline",
			)).Style(smallLabelStyle)

			if len(turns) > 0 {
				mygoui.Text(harnessT(s.tr, lang, "history.harness.timelineOrder",
					"按 TurnIndex 1…%[1]v 升序",
					"Turns 1…%[1]v ascending",
					turns[len(turns)-1].TurnIndex,
				)).Style(
					style.FontSize(11),
					style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
					style.FontFeatures("tnum"),
				)
			}
		})

		if len(turns) == 0 {
			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Align(style.Center), style.Padding(24, 16)).Children(func() {
				mygoui.Text(harnessT(s.tr, lang, "history.harness.noTurns",
					"该会话暂无轮次明细",
					"No turn records in this session",
				)).Style(mutedTextStyle)
			})
			return
		}

		for i, turn := range turns {
			renderHarnessTurnItem(s, lang, turn, i == len(turns)-1)
		}
	})
}

func renderHarnessTurnItem(s *appState, lang domain.Language, turn domain.HarnessTurn, isLast bool) {
	now := s.opts.Now()
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	timeStr := ""
	if !turn.CreatedAt.IsZero() {
		timeStr = turn.CreatedAt.In(loc).Format("15:04:05")
	}

	kindLabel, kindTone, hasKind := harnessTurnKindBadge(s.tr, lang, turn.Kind)
	rotLabel, rotTone, hasRot := harnessTurnRotationBadge(s.tr, lang, turn.RotationReason)
	sceneTag := harnessSceneTag(s.tr, lang, turn.AppName, turn.SceneID)
	metricsText := harnessFormatTurnMetrics(s.tr, lang, turn)

	dotTone := toneAccent
	if strings.TrimSpace(turn.ErrorMessage) != "" {
		dotTone = toneDanger
	} else if turn.EarlyExit || hasRot && (rotTone == toneWarning || rotTone == toneDanger) {
		dotTone = toneWarning
	} else if isLast {
		dotTone = toneSuccess
	}

	rawExpanded := mygoui.NewSignal(false)
	ctxExpanded := mygoui.NewSignal(false)
	detailsOpen := mygoui.NewSignal(false)
	copiedOut := mygoui.NewSignal(false)

	var cancelCopyOut func()
	mygoui.OnCleanup(func() {
		if cancelCopyOut != nil {
			cancelCopyOut()
		}
	})

	copyOutput := func() {
		text := strings.TrimSpace(turn.OutputText)
		if text == "" {
			return
		}
		s.writeClipboard(text)
		copiedOut.Set(true)
		if cancelCopyOut != nil {
			cancelCopyOut()
		}
		if s.uiCtx != nil {
			cancelCopyOut = s.uiCtx.After(1500*time.Millisecond, func() {
				copiedOut.Set(false)
			})
		}
	}

	rawText := strings.TrimSpace(turn.RawInput)
	ctxSummary := strings.TrimSpace(turn.ContextSummary)
	outText := strings.TrimSpace(turn.OutputText)
	rawLong := isLongHarnessBlock(rawText, 220, 4)
	ctxLong := isLongHarnessBlock(ctxSummary, 110, 2)

	mygoui.Row().Style(
		style.Width(style.Fill),
		style.Align(style.Stretch),
		style.Gap(10),
	).Children(func() {
		// Left timeline rail: semantic dot + vertical line
		mygoui.Column().Style(
			style.Width(16),
			style.Align(style.Center),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Box().Style(style.Height(14), style.NoShrink(true))
			mygoui.Box().Style(
				style.Width(10),
				style.Height(10),
				style.Radius(5),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					fg, _ := toneColors(mygoui.Current().Theme().Dark, dotTone)
					return style.Background(fg)
				}),
			)
			if !isLast {
				mygoui.Box().Style(
					style.Width(1.5),
					style.Grow(1),
					style.Margin(4, 0, 0, 0),
					style.Background(style.Palette.Border),
				)
			}
		})

		// Right turn card
		mygoui.Column().Style(
			cardStyle,
			style.Grow(1),
			style.Width(0),
			style.Padding(12, 14),
			style.Gap(9),
		).Children(func() {
			// Turn header row
			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(6),
				style.Wrap(true),
			).Children(func() {
				mygoui.Row().Style(
					style.Align(style.Center),
					style.Gap(6),
					style.Wrap(true),
				).Children(func() {
					statusBadge(fmt.Sprintf("#%d", turn.TurnIndex), toneNeutral)
					if timeStr != "" {
						mygoui.Text(timeStr).Style(
							style.FontSize(11.5),
							style.TextColor(style.Palette.TextMuted),
							style.FontFeatures("tnum"),
							style.NoShrink(true),
						)
					}
					if hasKind {
						statusBadge(kindLabel, kindTone)
					}
					if sceneTag != "" {
						statusBadge(sceneTag, toneNeutral)
					}
					if turn.EarlyExit {
						statusBadge(harnessT(s.tr, lang, "history.harness.earlyExit", "早退", "Early exit"), toneWarning)
					}
					if hasRot {
						statusBadge(rotLabel, rotTone)
					}
					if strings.TrimSpace(turn.ErrorMessage) != "" {
						statusBadge(harnessT(s.tr, lang, "history.harness.errorTag", "报错", "Error"), toneDanger)
					}
				})

				mygoui.Text(metricsText).Style(
					style.FontSize(11.5),
					style.TextColor(style.Palette.TextMuted),
					style.FontFeatures("tnum"),
					style.NoShrink(true),
				)
			})

			// Input block (2px QuoteBar left accent)
			if rawText != "" || ctxSummary != "" {
				mygoui.Column().Style(
					style.Width(style.Fill),
					style.BorderWidth(0, 0, 0, 2),
					style.BorderColor(style.LightDark(lightTokens.QuoteBar, darkTokens.QuoteBar)),
					style.Padding(2, 0, 2, 10),
					style.Gap(4),
				).Children(func() {
					mygoui.Text(harnessT(s.tr, lang, "history.harness.inputLabel", "输入", "Input")).Style(
						style.FontSize(11),
						style.FontWeight(style.Medium),
						style.TextColor(style.Palette.TextMuted),
					)
					if rawText != "" {
						if rawLong {
							mygoui.Text(func() string {
								if rawExpanded.Get() {
									return rawText
								}
								return truncateRunes(rawText, 200)
							}).Style(
								style.Width(style.Fill),
								style.FontSize(12.5),
								style.LineHeight(1.5),
								style.TextColor(style.Palette.Text),
							)
							mygoui.ButtonBase().
								Label(fmt.Sprintf("展开输入 %d", turn.TurnIndex)).
								OnClick(func() { rawExpanded.Set(!rawExpanded.Peek()) }).
								Style(
									style.Direction(style.Horizontal),
									style.Justify(style.Start),
									style.Cursor(style.CursorPointer),
									style.Padding(1, 0),
								).
								Children(func() {
									mygoui.Text(func() string {
										if rawExpanded.Get() {
											return harnessT(s.tr, lang, "history.harness.collapse", "收起", "Collapse")
										}
										return harnessT(s.tr, lang, "history.harness.expandInput", "展开全文", "Expand")
									}).Style(style.FontSize(11.5), style.TextColor(style.Palette.Accent))
								})
						} else {
							mygoui.Text(rawText).Style(
								style.Width(style.Fill),
								style.FontSize(12.5),
								style.LineHeight(1.5),
								style.TextColor(style.Palette.Text),
							)
						}
					}
					if ctxSummary != "" {
						if ctxLong {
							mygoui.Text(func() string {
								prefix := harnessT(s.tr, lang, "history.harness.contextPrefix", "上下文：", "Context: ")
								if ctxExpanded.Get() {
									return prefix + ctxSummary
								}
								return prefix + truncateRunes(strings.ReplaceAll(ctxSummary, "\n", " "), 100)
							}).Style(
								style.Width(style.Fill),
								style.FontSize(11.5),
								style.LineHeight(1.4),
								style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
							)
							mygoui.ButtonBase().
								Label(fmt.Sprintf("展开上下文 %d", turn.TurnIndex)).
								OnClick(func() { ctxExpanded.Set(!ctxExpanded.Peek()) }).
								Style(
									style.Direction(style.Horizontal),
									style.Justify(style.Start),
									style.Cursor(style.CursorPointer),
									style.Padding(1, 0),
								).
								Children(func() {
									mygoui.Text(func() string {
										if ctxExpanded.Get() {
											return harnessT(s.tr, lang, "history.harness.collapseContext", "收起上下文", "Hide context")
										}
										return harnessT(s.tr, lang, "history.harness.expandContext", "展开上下文", "Show full context")
									}).Style(style.FontSize(11), style.TextColor(style.Palette.Accent))
								})
						} else {
							mygoui.Text(harnessT(s.tr, lang, "history.harness.contextPrefix", "上下文：", "Context: ")+ctxSummary).Style(
								style.Width(style.Fill),
								style.FontSize(11.5),
								style.LineHeight(1.4),
								style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
							)
						}
					}
				})
			}

			// Output block (2px Accent left border + Copy button)
			mygoui.Column().Style(
				style.Width(style.Fill),
				style.BorderWidth(0, 0, 0, 2),
				style.BorderColor(style.LightDark(lightTokens.Accent, darkTokens.Accent)),
				style.Padding(2, 0, 2, 10),
				style.Gap(4),
			).Children(func() {
				mygoui.Row().Style(
					style.Width(style.Fill),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(8),
				).Children(func() {
					mygoui.Text(harnessT(s.tr, lang, "history.harness.outputLabel", "输出", "Output")).Style(
						style.FontSize(11),
						style.FontWeight(style.Medium),
						style.TextColor(style.Palette.Accent),
					)
					if outText != "" {
						mygoui.Button(func() string {
							if copiedOut.Get() {
								return harnessT(s.tr, lang, "history.harness.copied", "已复制", "Copied")
							}
							return harnessT(s.tr, lang, "history.harness.copy", "复制", "Copy")
						}).Label(fmt.Sprintf("复制输出 %d", turn.TurnIndex)).
							Style(style.NoShrink(true), style.Padding(2, 8), style.FontSize(11)).
							OnClick(copyOutput)
					}
				})

				if outText != "" {
					mygoui.Text(outText).Style(
						style.Width(style.Fill),
						style.FontSize(13),
						style.LineHeight(1.55),
						style.TextColor(style.Palette.Text),
					)
				} else if strings.TrimSpace(turn.ErrorMessage) != "" {
					mygoui.Text(harnessT(s.tr, lang, "history.harness.errorOutput",
						"调用失败：%[1]v", "Call failed: %[1]v", strings.TrimSpace(turn.ErrorMessage),
					)).Style(
						style.Width(style.Fill),
						style.FontSize(12.5),
						style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
					)
				} else {
					mygoui.Text(harnessT(s.tr, lang, "history.harness.noOutput", "无文本输出", "No text output")).Style(
						style.Width(style.Fill),
						mutedTextStyle,
					)
				}
			})

			// Collapsible call details: PromptDelta, ToolCallsJSON, RotationReason, ErrorMessage, DictationID
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				mygoui.ButtonBase().
					Label(fmt.Sprintf("查看调用明细 %d", turn.TurnIndex)).
					OnClick(func() { detailsOpen.Set(!detailsOpen.Peek()) }).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.Start),
						style.Gap(4),
						style.Padding(2, 0),
						style.Cursor(style.CursorPointer),
					).
					Children(func() {
						mygoui.Text(func() string {
							if detailsOpen.Get() {
								return "▾ " + harnessT(s.tr, lang, "history.harness.hideDetails", "收起调用明细", "Hide call details")
							}
							return "▸ " + harnessT(s.tr, lang, "history.harness.showDetails", "查看调用明细", "View call details")
						}).Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.TextMuted),
						)
					})

				mygoui.Show(detailsOpen, func() {
					renderHarnessTurnDetails(s, lang, turn)
				})
			})
		})
	})
}

func renderHarnessTurnDetails(s *appState, lang domain.Language, turn domain.HarnessTurn) {
	monoStyle := style.Of(
		style.Width(style.Fill),
		style.Font("Menlo"),
		style.FontSize(11),
		style.LineHeight(1.45),
		style.TextColor(style.Palette.Text),
	)
	monoMuted := style.Of(
		style.Width(style.Fill),
		style.Font("Menlo"),
		style.FontSize(11),
		style.LineHeight(1.4),
		style.TextColor(style.Palette.TextMuted),
	)

	metaItems := make([]string, 0, 4)
	if r := strings.TrimSpace(turn.RotationReason); r != "" {
		metaItems = append(metaItems, fmt.Sprintf("rotation=%s", r))
	} else {
		metaItems = append(metaItems, "rotation=none")
	}
	if turn.EarlyExit {
		metaItems = append(metaItems, "early_exit=true")
	} else {
		metaItems = append(metaItems, "early_exit=false")
	}
	if turn.DictationID > 0 {
		metaItems = append(metaItems, fmt.Sprintf("dictation_id=#%d", turn.DictationID))
	} else {
		metaItems = append(metaItems, "dictation_id=—")
	}
	if turn.DurationMS > 0 {
		metaItems = append(metaItems, fmt.Sprintf("duration=%dms", turn.DurationMS))
	}

	mygoui.Column().Style(
		subtleCardStyle,
		style.Width(style.Fill),
		style.Padding(10, 12),
		style.Gap(8),
	).Children(func() {
		mygoui.Text(strings.Join(metaItems, "  ·  ")).Style(monoMuted, style.FontFeatures("tnum"))

		if errMsg := strings.TrimSpace(turn.ErrorMessage); errMsg != "" {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				mygoui.Text(harnessT(s.tr, lang, "history.harness.detail.error", "错误信息", "Error")).Style(
					style.FontSize(11),
					style.FontWeight(style.Semibold),
					style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
				)
				mygoui.Text(errMsg).Style(
					monoStyle,
					style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
				)
			})
		}

		if delta := strings.TrimSpace(turn.PromptDelta); delta != "" {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				mygoui.Text(harnessT(s.tr, lang, "history.harness.detail.promptDelta", "Prompt Delta", "Prompt Delta")).Style(
					style.FontSize(11),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.TextMuted),
				)
				mygoui.Text(delta).Style(monoStyle)
			})
		}

		if tools := harnessPrettyJSON(turn.ToolCallsJSON); tools != "" {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				mygoui.Text(harnessT(s.tr, lang, "history.harness.detail.toolCalls", "Tool Calls JSON", "Tool Calls JSON")).Style(
					style.FontSize(11),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.TextMuted),
				)
				mygoui.Text(tools).Style(monoStyle)
			})
		}
	})
}
