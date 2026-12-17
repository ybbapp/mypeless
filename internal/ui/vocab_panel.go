package ui

import (
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

func (s *appState) refreshVocabulary() { s.vocabRevision.Set(s.vocabRevision.Peek() + 1) }
func (s *appState) maintenanceRunning() bool {
	task := s.session.Peek().Task
	return task.Status == "running" && task.Source == agentcli.SourceMaintenance
}

func renderVocabularyPanel(s *appState, lang domain.Language, editor domain.VocabularyEditor) {
	input := mygoui.NewSignal("")
	filter := mygoui.NewSignal(domain.VocabCardNone)
	details := mygoui.NewSignal(false)
	lockedUntil := map[string]time.Time{}
	update := func(err error) bool {
		if err != nil {
			s.toastError(s.TPeek("vocab.failed"))
			return false
		}
		s.refreshVocabulary()
		return true
	}
	add := func() {
		word := strings.TrimSpace(input.Peek())
		if word == "" {
			return
		}
		if err := editor.SetWord(word, true); err != nil {
			s.toastError(s.TPeek("settings.vocab.error"))
			return
		}
		input.Set("")
		filter.Set(domain.VocabCardNone)
		update(nil)
	}
	mygoui.Row().Style(style.Gap(8)).Children(func() {
		label := s.TPeek("settings.vocab.input")
		mygoui.TextInput(input).OnSubmit(add).Placeholder(label).Label(label).Style(style.Grow(1))
		mygoui.Button(s.TPeek("settings.vocab.add")).OnClick(add)
	})
	type revision struct {
		edit    int
		library uint64
		filter  domain.VocabCard
		busy    bool
	}
	mygoui.DynamicOn(func() revision {
		task := s.session.Get().Task
		return revision{s.vocabRevision.Get(), s.snap.Get().LibraryRevision, filter.Get(), task.Status == "running" && task.Source == agentcli.SourceMaintenance}
	}, func(rev revision) {
		words, blocked := editor.Words(), editor.ListBlocked()
		var pending []domain.VocabularyWord
		for _, word := range words {
			if word.Card == domain.VocabCardYellow {
				pending = append(pending, word)
			}
		}
		selected := rev.filter
		if selected == domain.VocabCardYellow && len(pending) == 0 || selected == domain.VocabCardRed && len(blocked) == 0 {
			selected = domain.VocabCardNone
			s.post(func() {
				if filter.Peek() == rev.filter {
					filter.Set(domain.VocabCardNone)
				}
			})
		}
		// Keep the first word at the same height when filters appear.
		mygoui.Row().Style(style.Height(34), style.Align(style.Center), style.Gap(6)).Children(func() {
			tab := func(card domain.VocabCard, label string) {
				b := mygoui.Button(label).Style(style.Radius(15), style.Padding(4, 10)).OnClick(func() { filter.Set(card) })
				if selected == card {
					b.Style(style.Background(currentTokens().AccentSoft), style.TextColor(currentTokens().Accent))
				}
			}
			if len(pending)+len(blocked) == 0 {
				mygoui.Text(s.TPeek("settings.vocab.title")).Style(smallLabelStyle)
				return
			}
			tab(domain.VocabCardNone, s.TPeek("vocab.all"))
			if len(pending) > 0 {
				tab(domain.VocabCardYellow, s.TPeek("vocab.pending", len(pending)))
			}
			if len(blocked) > 0 {
				tab(domain.VocabCardRed, s.TPeek("vocab.blocked", len(blocked)))
			}
			if len(pending) > 0 {
				mygoui.Box().Style(style.Grow(1))
				label := s.TPeek("vocab.review")
				if rev.busy {
					label = s.TPeek("vocab.reviewing", len(pending))
				}
				mygoui.Button(label).OnClick(func() {
					if !rev.busy {
						s.startMaintenance(lang)
					}
					if s.opts.AgentPresenter != nil && s.floating() {
						s.opts.AgentPresenter.Float()
						return
					}
					s.page.Set(PageAgent)
					s.agentTab.Set(0)
				})
			}
		})
		if result := editor.LastResolution(); result != nil && len(result.Items) > 0 && !result.Dismissed && !rev.busy {
			renderResolution(s, result, details)
		}
		chip := func(w domain.VocabularyWord) {
			name := w.Text
			flagged := s.TPeek("vocab.flagged", name)
			removed := s.TPeek("vocab.deleted", name)
			unflag := func() {
				if s.maintenanceRunning() {
					s.toast(s.TPeek("vocab.checking"))
					return
				}
				s.dismissToast(flagged)
				update(editor.UnflagWord(name))
			}
			click := func() {
				switch w.Card {
				case domain.VocabCardRed:
					s.dismissToast(removed)
					update(editor.RestoreWord(name))
				case domain.VocabCardYellow:
					if s.maintenanceRunning() || s.uiCtx.Now().Before(lockedUntil[name]) {
						return
					}
					if !update(editor.RejectWord(name)) {
						return
					}
					s.dismissToast(flagged)
					undo := func() {
						if undoer, ok := editor.(interface{ UndoRejectWord(string) error }); ok {
							update(undoer.UndoRejectWord(name))
							return
						}
						if update(editor.RestoreWord(name)) {
							update(editor.FlagWord(name))
						}
					}
					s.pushToast(removed, false, 4600*time.Millisecond, undo)
				default:
					if !update(editor.FlagWord(name)) {
						return
					}
					lockedUntil[name] = s.uiCtx.Now().Add(350 * time.Millisecond)
					s.pushToast(flagged, false, 2800*time.Millisecond, unflag)
				}
			}
			renderWordChip(s, w, rev.busy, lockedUntil[name], click, unflag)
		}
		switch selected {
		case domain.VocabCardRed:
			wordRow(blocked, chip)
		case domain.VocabCardYellow:
			for _, w := range pending {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
					chip(w)
					context, _, _ := strings.Cut(w.FlagContext, "\n")
					if context == "" {
						context = s.TPeek("vocab.noContext")
					}
					mygoui.Text(context).Style(mutedTextStyle, style.MaxLines(1), style.Ellipsis("…"), style.Grow(1)).TooltipTruncated()
				})
			}
		default:
			var pinned, learned, seeds []domain.VocabularyWord
			for _, w := range words {
				switch {
				case w.Pinned:
					pinned = append(pinned, w)
				case w.Seed:
					seeds = append(seeds, w)
				default:
					learned = append(learned, w)
				}
			}
			if len(pinned)+len(learned) == 0 {
				mygoui.Text(s.TPeek("vocab.empty")).Style(mutedTextStyle)
			}
			group := func(key string, items []domain.VocabularyWord) {
				if len(items) > 0 {
					mygoui.Text(s.TPeek("settings.vocab." + key)).Style(smallLabelStyle)
					wordRow(items, chip)
				}
			}
			group("pinned", pinned)
			group("learned", learned)
			group("seed", seeds)
		}
	})
}

func wordRow(words []domain.VocabularyWord, chip func(domain.VocabularyWord)) {
	mygoui.Row().Style(style.Wrap(true), style.Gap(6)).Children(func() {
		for _, w := range words {
			chip(w)
		}
	})
}

func renderWordChip(s *appState, w domain.VocabularyWord, busy bool, until time.Time, click, unflag func()) {
	tk := currentTokens()
	bg, border, fg, mark := tk.CardSubtleBg, tk.Border, tk.Text, style.Transparent
	hint := "vocab.flag"
	locked := busy && w.Card == domain.VocabCardYellow
	switch {
	case w.Card == domain.VocabCardYellow:
		bg, border, fg, mark = tk.WarningSoft, tk.Warning.Alpha(.45), tk.Warning, tk.Warning
		hint = "vocab.reject"
		if locked {
			hint = "vocab.checking"
		}
	case w.Card == domain.VocabCardRed:
		bg, border, fg, mark = tk.DangerSoft, tk.Danger.Alpha(.3), tk.TextMuted, tk.Danger
		hint = "vocab.restore"
	case w.Seed:
		fg, border = tk.TextMuted, tk.BorderSubtle
	case !w.Pinned:
		bg, border = style.Transparent, tk.BorderSubtle
	}
	leaving := mygoui.NewSignal(false)
	b := mygoui.ButtonBase().Label(w.Text).Tooltip(s.TPeek(hint)).Style(
		style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(5),
		style.MaxWidth(220), style.Height(28), style.Padding(3, 12, 3, 5), style.Radius(14),
		style.BorderWidth(1), style.BorderColor(border), style.Background(bg),
		mygoui.Animate(&mygoui.Transition{Animation: mygoui.Snappy, Opacity: true, Pose: true}),
		style.Dynamic(func() style.Attr {
			if leaving.Get() {
				return style.Of(style.Opacity(0), style.Scale(.75))
			}
			return style.Attr{}
		}))
	if !locked {
		b.Style(style.Cursor(style.CursorPointer), style.Hover(style.BorderColor(tk.Accent)))
		if w.Card == domain.VocabCardYellow {
			var cancel func()
			held := false
			b.OnPress(func(down bool) {
				if cancel != nil {
					cancel()
					cancel = nil
				}
				if down {
					held = false
					cancel = s.uiCtx.After(450*time.Millisecond, func() { held = true; unflag() })
				}
			})
			mygoui.OnCleanup(func() {
				if cancel != nil {
					cancel()
				}
			})
			remove := func() {
				if held || leaving.Peek() || s.uiCtx.Now().Before(until) {
					return
				}
				leaving.Set(true)
				s.uiCtx.After(145*time.Millisecond, func() { click(); leaving.Set(false) })
			}
			b.ContextMenu(func(m *mygoui.Menu) {
				m.Item(s.TPeek("vocab.unflag")).OnClick(unflag)
				m.Item(s.TPeek("vocab.delete")).OnClick(remove)
			})
			b.OnClick(remove)
		} else {
			b.OnClick(click)
		}
	}
	b.Children(func() {
		pulseMark(3, 10, mark, locked)
		mygoui.Text(w.Text).Style(style.FontSize(13), style.TextColor(fg), style.MaxLines(1), style.Ellipsis("…")).TooltipTruncated()
		if w.Card == domain.VocabCardRed {
			mygoui.Text(s.TPeek("vocab.restore")).Style(style.TextColor(tk.Accent), style.FontSize(12))
		}
	})
}

func renderResolution(s *appState, result *domain.VocabResolution, details *mygoui.Signal[bool]) {
	id := result.RunID + result.ResolvedAt.String()
	if id == s.dismissedResolution {
		return
	}
	counts := map[string]int{}
	for _, item := range result.Items {
		counts[item.Action]++
	}
	mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		for _, key := range []string{"corrected", "removed", "kept_valid", "kept_yellow"} {
			if counts[key] > 0 {
				color := currentTokens().Success
				if key == "removed" {
					color = currentTokens().TextMuted
				}
				if key == "kept_yellow" {
					color = currentTokens().Warning
				}
				mygoui.Row().Style(style.Align(style.Center), style.Gap(5), style.Margin(0, 6, 0, 0)).Children(func() {
					pulseMark(6, 6, color, false)
					mygoui.Text(s.TPeek("vocab."+key, counts[key])).Style(style.FontSize(12), style.TextColor(currentTokens().Text))
				})
			}
		}
		mygoui.Box().Style(style.Grow(1))
		mygoui.Button(s.TPeek("vocab.details")).OnClick(func() { details.Set(!details.Peek()) })
		if s.opts.AgentPresenter != nil {
			mygoui.Button(s.TPeek("agent.float.undo")).OnClick(s.opts.AgentPresenter.Revert)
		}
		mygoui.Button("×").Label(s.TPeek("common.close")).OnClick(func() { s.dismissedResolution = id; s.refreshVocabulary() })
	})
	mygoui.Show(details, func() {
		for _, item := range result.Items {
			text := item.Word + " · " + s.TPeek("vocab.action."+item.Action)
			if item.Target != "" {
				text = item.Word + " → " + item.Target
			}
			if item.Note != "" {
				text += " · " + item.Note
			}
			mygoui.Text(text).Style(mutedTextStyle, style.MaxLines(1)).TooltipTruncated()
		}
	})
}
