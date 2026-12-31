package ui

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeUserDictManager struct {
	mu          sync.Mutex
	dicts       []domain.UserDictionaryInfo
	importCalls []string
	deleteCalls []string
	importFn    func(path string) (domain.UserDictionaryInfo, error)
}

func (m *fakeUserDictManager) ListUserDictionaries() []domain.UserDictionaryInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.dicts)
}

func (m *fakeUserDictManager) ImportUserDictionary(path string) (domain.UserDictionaryInfo, error) {
	m.mu.Lock()
	m.importCalls = append(m.importCalls, path)
	fn := m.importFn
	if len(m.dicts) >= domain.MaxUserDictionaries {
		m.mu.Unlock()
		return domain.UserDictionaryInfo{}, domain.ErrUserDictionaryLimitReached
	}
	m.mu.Unlock()

	if fn != nil {
		info, err := fn(path)
		if err != nil {
			return domain.UserDictionaryInfo{}, err
		}
		m.mu.Lock()
		m.dicts = append(m.dicts, info)
		m.mu.Unlock()
		return info, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := domain.UserDictionaryInfo{
		ID:           fmt.Sprintf("user-dict-%d", len(m.dicts)+1),
		Name:         "医学词库",
		SourceFormat: "scel",
		Words:        18420,
		Bytes:        1420384,
	}
	m.dicts = append(m.dicts, info)
	return info, nil
}

func (m *fakeUserDictManager) DeleteUserDictionary(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteCalls = append(m.deleteCalls, id)
	for i, d := range m.dicts {
		if d.ID == id {
			m.dicts = append(m.dicts[:i], m.dicts[i+1:]...)
			return nil
		}
	}
	return errors.New("not found")
}

type vocabWithUserDictsController struct {
	*vocabController
	dicts domain.UserDictionaryManager
}

func (c *vocabWithUserDictsController) UserDictionaries() domain.UserDictionaryManager {
	return c.dicts
}

func stubUserDictDialog(t *testing.T, fn func(title string) ([]string, error)) {
	t.Helper()
	prev := openUserDictDialog
	openUserDictDialog = fn
	t.Cleanup(func() { openUserDictDialog = prev })
}

func TestVocabularyPanelExternalDictionariesImportAndDelete(t *testing.T) {
	lang := domain.LanguageEnglish
	base := &vocabController{
		fakeController: newFakeController(true),
		words:          []domain.VocabularyWord{{Text: "Mypeless", Pinned: true}},
	}
	base.snap.Settings.Language = lang

	mgr := &fakeUserDictManager{}
	ctrl := &vocabWithUserDictsController{vocabController: base, dicts: mgr}

	var dialogCalled int
	var dialogMu sync.Mutex
	stubUserDictDialog(t, func(title string) ([]string, error) {
		dialogMu.Lock()
		dialogCalled++
		dialogMu.Unlock()
		return []string{"/fake/path/medical.scel"}, nil
	})

	opts := newTestOptions(base.fakeController, PageScenes, nil)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1100, 1600)

	titleLabel := i18n.T(lang, "vocab.extDict.title")
	hintLabel := i18n.T(lang, "vocab.extDict.hint")
	emptyLabel := i18n.T(lang, "vocab.extDict.empty")
	importLabel := i18n.T(lang, "vocab.extDict.import")
	deleteLabel := i18n.T(lang, "vocab.extDict.delete")

	waitFor(t, tt, "external dictionaries section rendered empty", func() bool {
		return tt.HasText(titleLabel) && tt.HasText(hintLabel) && tt.HasText(emptyLabel) && tt.HasText("0/4")
	})

	// Click Import -> background picker -> manager imports -> row appears + toast shown.
	syncClick(t, tt, importLabel)
	importedToast := i18n.T(lang, "vocab.extDict.imported", "医学词库", "18,420")
	waitFor(t, tt, "imported dictionary displayed", func() bool {
		return tt.HasText("医学词库") && tt.HasText("SCEL") && tt.HasText("1/4") && tt.HasText(importedToast)
	})
	dialogMu.Lock()
	if dialogCalled != 1 {
		dialogMu.Unlock()
		t.Fatalf("dialogCalled = %d, want 1", dialogCalled)
	}
	dialogMu.Unlock()

	mgr.mu.Lock()
	if len(mgr.importCalls) != 1 || mgr.importCalls[0] != "/fake/path/medical.scel" {
		mgr.mu.Unlock()
		t.Fatalf("unexpected importCalls: %v", mgr.importCalls)
	}
	mgr.mu.Unlock()

	// Click Delete on the imported dictionary -> list returns to empty.
	syncClick(t, tt, fmt.Sprintf("%s %s", deleteLabel, "医学词库"))
	waitFor(t, tt, "dictionary deleted and empty state restored", func() bool {
		return !tt.HasText("医学词库") && tt.HasText(emptyLabel) && tt.HasText("0/4")
	})

	mgr.mu.Lock()
	if len(mgr.deleteCalls) != 1 || mgr.deleteCalls[0] != "user-dict-1" {
		mgr.mu.Unlock()
		t.Fatalf("unexpected deleteCalls: %v", mgr.deleteCalls)
	}
	mgr.mu.Unlock()

	assertNoReactiveBugs(t, tt)
}

func TestVocabularyPanelExternalDictionariesLimitAndErrorToast(t *testing.T) {
	lang := domain.LanguageEnglish
	base := &vocabController{
		fakeController: newFakeController(true),
		words:          []domain.VocabularyWord{{Text: "Mypeless", Pinned: true}},
	}
	base.snap.Settings.Language = lang

	// Case 1: Import failure shows vocab.extDict.importFailed toast.
	failMgr := &fakeUserDictManager{
		importFn: func(string) (domain.UserDictionaryInfo, error) {
			return domain.UserDictionaryInfo{}, errors.New("corrupt scel")
		},
	}
	stubUserDictDialog(t, func(string) ([]string, error) {
		return []string{"/fake/bad.scel"}, nil
	})
	ctrlFail := &vocabWithUserDictsController{vocabController: base, dicts: failMgr}
	ttFail := mygoui.NewTester(NewMainView(ctrlFail, &i18n.Translator{}, newTestOptions(base.fakeController, PageScenes, nil)), 1100, 1600)

	importLabel := i18n.T(lang, "vocab.extDict.import")
	failedToast := i18n.T(lang, "vocab.extDict.importFailed")
	waitFor(t, ttFail, "import button ready", func() bool {
		_, ok := ttFail.Find(importLabel)
		return ok
	})
	syncClick(t, ttFail, importLabel)
	waitFor(t, ttFail, "import failed toast shown", func() bool {
		return ttFail.HasText(failedToast)
	})
	assertNoReactiveBugs(t, ttFail)

	// Case 2: At 4/4 limit, clicking Import shows vocab.extDict.limit without opening dialog.
	fullMgr := &fakeUserDictManager{
		dicts: []domain.UserDictionaryInfo{
			{ID: "user-1", Name: "Dict One", SourceFormat: "scel", Words: 100, Bytes: 4096},
			{ID: "user-2", Name: "Dict Two", SourceFormat: "rime", Words: 200, Bytes: 8192},
			{ID: "user-3", Name: "Dict Three", SourceFormat: "txt", Words: 300, Bytes: 12288},
			{ID: "user-4", Name: "Dict Four", SourceFormat: "txt", Words: 400, Bytes: 16384},
		},
	}
	var pickerOpened int
	stubUserDictDialog(t, func(string) ([]string, error) {
		pickerOpened++
		return []string{"/fake/fifth.txt"}, nil
	})
	ctrlFull := &vocabWithUserDictsController{vocabController: base, dicts: fullMgr}
	ttFull := mygoui.NewTester(NewMainView(ctrlFull, &i18n.Translator{}, newTestOptions(base.fakeController, PageScenes, nil)), 1100, 1600)

	limitToast := i18n.T(lang, "vocab.extDict.limit")
	waitFor(t, ttFull, "4/4 dictionaries rendered", func() bool {
		return ttFull.HasText("4/4") && ttFull.HasText("Dict Four") && ttFull.HasText("RIME")
	})
	syncClick(t, ttFull, importLabel)
	waitFor(t, ttFull, "limit toast shown", func() bool {
		return ttFull.HasText(limitToast)
	})
	if pickerOpened != 0 {
		t.Fatalf("pickerOpened = %d, want 0 when at 4/4 limit", pickerOpened)
	}
	assertNoReactiveBugs(t, ttFull)
}
