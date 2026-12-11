package ui

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// Page identifies a top-level destination in the main window sidebar.
type Page string

const (
	PageHome       Page = "home"
	PageHistory    Page = "history"
	PageDictionary Page = "dictionary"
	PageScenes     Page = "scenes"
	PageSettings   Page = "settings"
)

// Navigator allows external callers (such as the system tray) to switch
// pages on an already-mounted main view safely from any goroutine.
type Navigator struct {
	mu      sync.Mutex
	pending *Page
	onPage  func(Page)
}

// Navigate switches the main window to page p.
func (n *Navigator) Navigate(p Page) {
	if n == nil {
		return
	}
	n.mu.Lock()
	fn := n.onPage
	if fn == nil {
		cp := p
		n.pending = &cp
	}
	n.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func (n *Navigator) attach(fn func(Page)) {
	n.mu.Lock()
	n.onPage = fn
	pending := n.pending
	n.pending = nil
	n.mu.Unlock()
	if pending != nil {
		fn(*pending)
	}
}

func (n *Navigator) detach() {
	n.mu.Lock()
	n.onPage = nil
	n.mu.Unlock()
}

// FileDialogService abstracts native file open/save dialogs so dictionary
// import/export can be tested headlessly without OS panels.
type FileDialogService interface {
	OpenFile(title string, filters []mygo.FileFilter) (string, error)
	SaveFile(title, defaultName string, filters []mygo.FileFilter) (string, error)
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte) error
}

type nativeFileDialogs struct{}

func (nativeFileDialogs) OpenFile(title string, filters []mygo.FileFilter) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func (nativeFileDialogs) SaveFile(title, defaultName string, filters []mygo.FileFilter) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:       title,
		DefaultPath: defaultName,
		Filters:     filters,
	})
}

func (nativeFileDialogs) ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func (nativeFileDialogs) WriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}

// MainViewOptions configures optional dependencies and hooks for NewMainView
// and MainWindowOptions.
type MainViewOptions struct {
	InitialPage       Page
	Navigator         *Navigator
	OnOpenAsk         func()
	PermissionService PermissionService
	FileDialogs       FileDialogService
	ClipboardWriter   func(string)
	Now               func() time.Time
}

type appState struct {
	ctrl   domain.Controller
	tr     *i18n.Translator
	opts   MainViewOptions
	perms  PermissionService
	files  FileDialogService
	uiCtx  *mygoui.Context
	ctx    context.Context
	cancel context.CancelFunc

	snap           *mygoui.Signal[domain.AppSnapshot]
	page           *mygoui.Signal[Page]
	lang           *mygoui.Memo[domain.Language]
	theme          *mygoui.Memo[domain.Theme]
	onboarding     *mygoui.Memo[bool]
	onboardingStep *mygoui.Signal[int]

	permStatus    *mygoui.Signal[domain.PermissionStatus]
	stats         *mygoui.Signal[domain.HistoryStats]
	recentHistory *mygoui.Signal[[]domain.HistoryEntry]
	historyList   *mygoui.Signal[[]domain.HistoryEntry]
	historyTotal  *mygoui.Signal[int]
	historyQuery  *mygoui.Signal[string]

	dictEntries *mygoui.Signal[[]domain.DictionaryEntry]
	corrections *mygoui.Signal[[]domain.CorrectionRule]
	scenes      *mygoui.Signal[[]domain.Scene]
	appStyles   *mygoui.Signal[[]domain.AppStyleRule]
	audioDevs   *mygoui.Signal[[]domain.AudioDevice]

	settingsDraft *mygoui.Signal[domain.Settings]
	settingsDirty *mygoui.Signal[bool]

	lastLibRev uint64
	hasLibRev  bool
}

func newAppState(ctrl domain.Controller, tr *i18n.Translator, opts MainViewOptions, uiCtx *mygoui.Context) *appState {
	initial := domain.AppSnapshot{Settings: domain.DefaultSettings()}
	if ctrl != nil {
		initial = ctrl.Snapshot()
	}
	if initial.Settings.Language == "" {
		initial.Settings.Language = domain.LanguageEnglish
	}
	if initial.Settings.Theme == "" {
		initial.Settings.Theme = domain.ThemeSystem
	}

	startPage := opts.InitialPage
	if startPage == "" {
		startPage = PageHome
	}

	perms := opts.PermissionService
	if perms == nil {
		perms = NewPermissionFlowService(ctrl)
	}
	files := opts.FileDialogs
	if files == nil {
		files = nativeFileDialogs{}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())

	s := &appState{
		ctrl:           ctrl,
		tr:             tr,
		opts:           opts,
		perms:          perms,
		files:          files,
		uiCtx:          uiCtx,
		ctx:            ctx,
		cancel:         cancel,
		snap:           mygoui.NewSignalFunc(initial, func(a, b domain.AppSnapshot) bool { return false }),
		page:           mygoui.NewSignal(startPage),
		onboardingStep: mygoui.NewSignal(0),
		permStatus:     mygoui.NewSignal(initial.Permissions),
		stats:          mygoui.NewSignal(domain.HistoryStats{}),
		recentHistory:  mygoui.NewSignalFunc([]domain.HistoryEntry(nil), nil),
		historyList:    mygoui.NewSignalFunc([]domain.HistoryEntry(nil), nil),
		historyTotal:   mygoui.NewSignal(0),
		historyQuery:   mygoui.NewSignal(""),
		dictEntries:    mygoui.NewSignalFunc([]domain.DictionaryEntry(nil), nil),
		corrections:    mygoui.NewSignalFunc([]domain.CorrectionRule(nil), nil),
		scenes:         mygoui.NewSignalFunc([]domain.Scene(nil), nil),
		appStyles:      mygoui.NewSignalFunc([]domain.AppStyleRule(nil), nil),
		audioDevs:      mygoui.NewSignalFunc([]domain.AudioDevice(nil), nil),
		settingsDraft:  mygoui.NewSignalFunc(initial.Settings, func(a, b domain.Settings) bool { return false }),
		settingsDirty:  mygoui.NewSignal(false),
		lastLibRev:     initial.LibraryRevision,
		hasLibRev:      true,
	}

	s.lang = mygoui.NewMemo(func() domain.Language {
		l := s.snap.Get().Settings.Language
		if l == "" {
			return domain.LanguageEnglish
		}
		return l
	})
	s.theme = mygoui.NewMemo(func() domain.Theme {
		th := s.snap.Get().Settings.Theme
		if th == "" {
			return domain.ThemeSystem
		}
		return th
	})
	s.onboarding = mygoui.NewMemo(func() bool {
		return !s.snap.Get().Settings.OnboardingComplete
	})

	return s
}

func (s *appState) mount() {
	applyWindowTheme(s.uiCtx, s.snap.Peek().Settings.Theme)

	mygoui.Watch(s.theme.Get, func(th, prev domain.Theme) {
		applyWindowTheme(s.uiCtx, th)
	})

	if s.opts.Navigator != nil {
		s.opts.Navigator.attach(func(p Page) {
			s.post(func() {
				s.page.Set(p)
			})
		})
	}

	mygoui.OnCleanup(func() {
		if s.opts.Navigator != nil {
			s.opts.Navigator.detach()
		}
		s.cancel()
	})

	if s.ctrl != nil {
		ch := s.ctrl.Subscribe(s.ctx)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case snap, ok := <-ch:
					if !ok {
						return
					}
					s.post(func() {
						s.applySnapshot(snap)
					})
				}
			}
		}()
	}

	s.refreshLibrary()
	s.refreshPermissions()
	s.refreshAudioDevices()
}

func (s *appState) post(fn func()) {
	if s.ctx.Err() != nil || s.uiCtx == nil {
		return
	}
	s.uiCtx.Post(fn)
}

func (s *appState) applySnapshot(snap domain.AppSnapshot) {
	if snap.Settings.Language == "" {
		snap.Settings.Language = domain.LanguageEnglish
	}
	if snap.Settings.Theme == "" {
		snap.Settings.Theme = domain.ThemeSystem
	}
	s.snap.Set(snap)
	if snap.Permissions != (domain.PermissionStatus{}) {
		s.permStatus.Set(snap.Permissions)
	}
	if !s.settingsDirty.Peek() {
		s.settingsDraft.Set(snap.Settings)
	}
	if !s.hasLibRev || snap.LibraryRevision != s.lastLibRev {
		s.lastLibRev = snap.LibraryRevision
		s.hasLibRev = true
		s.refreshLibrary()
	}
}

func (s *appState) T(key string, args ...any) string {
	return t(s.tr, s.lang.Get(), key, args...)
}

func (s *appState) TPeek(key string, args ...any) string {
	return t(s.tr, s.lang.Peek(), key, args...)
}

func (s *appState) copyText(text string) {
	if text == "" {
		return
	}
	if s.opts.ClipboardWriter != nil {
		s.opts.ClipboardWriter(text)
	} else if s.uiCtx != nil {
		s.uiCtx.WriteClipboard(text)
	}
	if s.uiCtx != nil {
		s.uiCtx.Toast(s.TPeek("history.copied"))
	}
}

func (s *appState) toast(msg string) {
	if s.uiCtx != nil && msg != "" {
		s.uiCtx.Toast(msg)
	}
}

func (s *appState) toastError(msg string) {
	if s.uiCtx != nil && msg != "" {
		s.uiCtx.AddToast(mygoui.Toast{
			Title: msg,
			Type:  "error",
		})
	}
}

func (s *appState) runAsync(fn func()) {
	go fn()
}

func (s *appState) refreshLibrary() {
	if s.ctrl == nil {
		return
	}
	query := s.historyQuery.Peek()
	s.runAsync(func() {
		stats, statsErr := s.ctrl.HistoryStats(s.ctx, domain.HistoryQuery{})
		recent, recentErr := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Limit: 5})
		hist, histErr := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Search: query, Limit: 200})
		dict, dictErr := s.ctrl.ListDictionary(s.ctx)
		corr, corrErr := s.ctrl.ListCorrections(s.ctx)
		scenes, scenesErr := s.ctrl.ListScenes(s.ctx)
		styles, stylesErr := s.ctrl.ListAppStyleRules(s.ctx)

		s.post(func() {
			if statsErr == nil {
				s.stats.Set(stats)
			}
			if recentErr == nil {
				s.recentHistory.Set(recent.Entries)
			}
			if histErr == nil {
				s.historyList.Set(hist.Entries)
				s.historyTotal.Set(hist.Total)
			}
			if dictErr == nil {
				s.dictEntries.Set(dict)
			}
			if corrErr == nil {
				s.corrections.Set(corr)
			}
			if scenesErr == nil {
				s.scenes.Set(scenes)
			}
			if stylesErr == nil {
				s.appStyles.Set(styles)
			}
		})
	})
}

func (s *appState) refreshHistorySearch(query string) {
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		page, err := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Search: query, Limit: 200})
		if err != nil {
			return
		}
		s.post(func() {
			if s.historyQuery.Peek() == query {
				s.historyList.Set(page.Entries)
				s.historyTotal.Set(page.Total)
			}
		})
	})
}

func (s *appState) refreshPermissions() {
	if s.perms == nil {
		return
	}
	s.runAsync(func() {
		st, err := s.perms.CheckAll(s.ctx)
		if err != nil {
			return
		}
		s.post(func() {
			s.permStatus.Set(st)
		})
	})
}

func (s *appState) requestPermission(p domain.Permission) {
	if s.perms == nil {
		return
	}
	s.runAsync(func() {
		_, _ = s.perms.Request(s.ctx, p)
		st, err := s.perms.CheckAll(s.ctx)
		s.post(func() {
			if err == nil {
				s.permStatus.Set(st)
			}
		})
	})
}

func (s *appState) openPermissionSettings(p domain.Permission) {
	if s.perms == nil {
		return
	}
	s.runAsync(func() {
		_ = s.perms.OpenSettings(s.ctx, p)
	})
}

func (s *appState) refreshAudioDevices() {
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		devs, err := s.ctrl.ListAudioDevices(s.ctx)
		if err != nil {
			return
		}
		s.post(func() {
			s.audioDevs.Set(devs)
		})
	})
}

func (s *appState) setLanguage(lang domain.Language) {
	s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
		cfg.Language = lang
		return cfg
	})
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.Language = lang
			return sn
		})
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.SetLanguage(s.ctx, lang); err != nil {
			log.Printf("set language: %v", err)
			s.post(func() { s.toastError(s.saveFailedMessage(err)) })
		}
	})
}

func (s *appState) setTheme(th domain.Theme) {
	s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
		cfg.Theme = th
		return cfg
	})
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.Theme = th
			return sn
		})
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.SetTheme(s.ctx, th); err != nil {
			log.Printf("set theme: %v", err)
			s.post(func() { s.toastError(s.saveFailedMessage(err)) })
		}
	})
}

func (s *appState) saveFailedMessage(err error) string {
	base := s.TPeek("common.saveFailed")
	if err == nil {
		return base
	}
	detail := strings.TrimSpace(err.Error())
	if detail == "" {
		return base
	}
	if len(detail) > 140 {
		detail = detail[:140] + "…"
	}
	return fmt.Sprintf("%s (%s)", base, detail)
}

func (s *appState) updateSettings(next domain.Settings, onSuccess func()) {
	if next.STT.Provider == "" || next.STT.Provider == domain.STTAppleSpeech {
		if strings.TrimSpace(next.STT.Language) == "" {
			lang := next.Language
			if lang == "" {
				lang = s.lang.Peek()
			}
			next.STT.Language = defaultAppleSpeechLanguage(lang)
		}
	}
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings = next
			return sn
		})
		s.settingsDraft.Set(next)
		s.settingsDirty.Set(false)
		if onSuccess != nil {
			onSuccess()
		}
		return
	}
	s.runAsync(func() {
		err := s.ctrl.UpdateSettings(s.ctx, next)
		if err != nil {
			log.Printf("update settings: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				return
			}
			s.settingsDraft.Set(next)
			s.settingsDirty.Set(false)
			if onSuccess != nil {
				onSuccess()
			}
		})
	})
}

func (s *appState) toggleRecording() {
	if s.ctrl == nil {
		return
	}
	phase := s.snap.Peek().Capsule.Phase
	s.runAsync(func() {
		var err error
		if phase == domain.CapsuleListening {
			err = s.ctrl.StopRecording(s.ctx)
		} else {
			err = s.ctrl.StartRecording(s.ctx, domain.HotkeyPTT)
		}
		if err != nil {
			s.post(func() { s.toastError(err.Error()) })
		}
	})
}

func (s *appState) cancelRecording() {
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		_ = s.ctrl.CancelRecording(s.ctx)
	})
}

// watchChange subscribes to compute and runs fn only on subsequent changes,
// ignoring Watch's initial mount invocation where prev is the zero value.
func watchChange[T comparable](compute func() T, fn func(v T)) {
	first := true
	mygoui.Watch(compute, func(v, _ T) {
		if first {
			first = false
			return
		}
		fn(v)
	})
}

func (s *appState) openAsk() {
	if s.opts.OnOpenAsk != nil {
		s.opts.OnOpenAsk()
		return
	}
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.OpenAsk(s.ctx); err != nil {
			s.post(func() { s.toastError(err.Error()) })
		}
	})
}
