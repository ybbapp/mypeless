package profile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

// SceneRuleSummary describes a parsed ~/.mypeless/scenes/*.md rule file for UI display.
type SceneRuleSummary struct {
	File          string
	Path          string
	Scene         string
	Apps          []string
	Titles        []string
	Priority      int
	InheritGlobal bool
	Enabled       bool
	Prompt        string
}

type Summary struct {
	Dir                                                      string
	PolishActive                                             bool
	PolishRuleLines                                          int
	GlobalPrompt                                             string
	PinnedCount, CorrectionCount, BlockedCount, LearnedCount int
	PendingYellowCount, RedCardCount                         int
	SceneFiles                                               []string
	SceneRules                                               []SceneRuleSummary
	LoadedAt                                                 time.Time
}

func cloneSummary(src Summary) Summary {
	dst := src
	dst.SceneFiles = slices.Clone(src.SceneFiles)
	if len(src.SceneRules) > 0 {
		dst.SceneRules = make([]SceneRuleSummary, len(src.SceneRules))
		for i, r := range src.SceneRules {
			r.Apps = slices.Clone(r.Apps)
			r.Titles = slices.Clone(r.Titles)
			dst.SceneRules[i] = r
		}
	} else {
		dst.SceneRules = nil
	}
	return dst
}

func sceneRuleTier(r SceneRuleSummary) int {
	if len(r.Apps) > 0 {
		return 3
	}
	if len(r.Titles) > 0 {
		return 2
	}
	return 1
}

type Store struct {
	dir     string
	mu      sync.Mutex
	vocab   *stt.Vocabulary
	files   map[string]os.FileInfo
	summary Summary
	global  string
	rules   []rule
}

func NewStore(dir string) *Store {
	if dir == "" {
		dir = buildinfo.DefaultProfileDir()
	}
	return &Store{dir: dir, summary: Summary{Dir: dir}}
}

func (store *Store) Dir() string    { return store.dir }
func (store *Store) OpenDir() error { return exec.Command("open", store.dir).Run() }

func (store *Store) EnsureInitialized(polish string, vocab *stt.Vocabulary, rules []domain.AppStyleRule) error {
	if store.dir == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Join(store.dir, "scenes"), 0700); err != nil {
		return err
	}
	if strings.TrimSpace(polish) == "" {
		polish = "保留原意和语气，修正口误与标点，不添加新信息。"
	}
	var snapshot stt.VocabularySnapshot
	if vocab != nil {
		snapshot = vocab.ExportSnapshot()
	}
	files := map[string]string{"AGENTS.md": maintenanceGuide(), "polish.md": polish, "vocabulary.md": snapshot.Markdown("")}
	for kind, body := range map[string]string{"code_comment": "保留代码标识符和路径。", "email": "段落清楚，礼貌简洁。", "social_reply": "先保证通顺清晰、简洁好读，再贴合日常聊天的自然口吻；口述有明确分点时可适度分段或编号。", "meeting_notes": "分点整理决定与待办。"} {
		files["scenes/"+kind+".md"] = "---\nscene: " + kind + "\n---\n" + body + "\n"
	}
	for _, legacy := range rules {
		app := strings.TrimSpace(legacy.BundleID)
		if app == "" {
			app = strings.TrimSpace(legacy.AppName)
		}
		if app == "" {
			continue
		}
		slug := strings.Map(func(char rune) rune {
			if unicode.IsLetter(char) || unicode.IsDigit(char) {
				return unicode.ToLower(char)
			}
			return '-'
		}, app)
		name := fmt.Sprintf("scenes/%.40s-%d.md", slug, legacy.ID)
		apps := fmt.Sprintf("  - %q", app)
		if label := strings.TrimSpace(legacy.AppName); label != "" && label != app {
			apps += fmt.Sprintf("\n  - %q", label)
		}
		files[name] = fmt.Sprintf("---\nscene: %q\napps:\n%s\nenabled: %t\n---\n%s\n", legacy.SceneID, apps, legacy.Enabled, legacy.Instructions)
	}
	for name, text := range files {
		file, err := os.OpenFile(filepath.Join(store.dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = file.WriteString(text)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if vocab != nil {
		if err := vocab.BindProfile(filepath.Join(store.dir, "vocabulary.md"), store); err != nil {
			return err
		}
	}
	store.mu.Lock()
	store.vocab = vocab
	store.mu.Unlock()
	_, err := store.Reload()
	return err
}

func (store *Store) Summary() Summary {
	summary, _ := store.Reload()
	return summary
}

func (store *Store) Reload() (Summary, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	err := store.reload()
	return cloneSummary(store.summary), err
}

func (store *Store) reload() error {
	if store.dir == "" {
		return os.ErrInvalid
	}
	if store.vocab != nil {
		if err := store.vocab.SyncFromMarkdown(); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(filepath.Join(store.dir, "scenes"))
	if err != nil {
		return err
	}
	names := []string{"polish.md", "vocabulary.md"}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, "scenes/"+entry.Name())
		}
	}
	files := make(map[string]os.FileInfo, len(names))
	changed := store.files == nil
	for _, name := range names {
		info, err := os.Stat(filepath.Join(store.dir, name))
		if os.IsNotExist(err) && (name == "polish.md" || name == "vocabulary.md") {
			continue
		}
		if err != nil {
			return err
		}
		old := store.files[name]
		if old == nil || !os.SameFile(old, info) || !old.ModTime().Equal(info.ModTime()) || old.Size() != info.Size() {
			changed = true
		}
		files[name] = info
	}
	if !changed && len(files) == len(store.files) {
		return nil
	}
	summary := Summary{Dir: store.dir, LoadedAt: time.Now()}
	var global string
	var rules []rule
	for _, name := range names {
		if files[name] == nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(store.dir, name))
		if err != nil {
			return err
		}
		switch name {
		case "polish.md":
			global = strings.TrimSpace(string(data))
			summary.GlobalPrompt = global
			summary.PolishActive = global != ""
			for line := range strings.SplitSeq(global, "\n") {
				if strings.TrimSpace(line) != "" {
					summary.PolishRuleLines++
				}
			}
		case "vocabulary.md":
			words := stt.ParseVocabularyMarkdown(string(data))
			summary.PinnedCount, summary.CorrectionCount = len(words.Pinned), len(words.Corrections)
			summary.PendingYellowCount, summary.RedCardCount = len(words.Flagged), len(words.Blocked)
			summary.BlockedCount, summary.LearnedCount = len(words.Blocked), len(words.Learned)
		default:
			base := filepath.Base(name)
			summary.SceneFiles = append(summary.SceneFiles, base)
			parsed, err := parseRule(base, string(data))
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			summary.SceneRules = append(summary.SceneRules, SceneRuleSummary{
				File:          base,
				Path:          "scenes/" + base,
				Scene:         parsed.scene,
				Apps:          slices.Clone(parsed.apps),
				Titles:        slices.Clone(parsed.titles),
				Priority:      parsed.priority,
				InheritGlobal: parsed.inherit,
				Enabled:       parsed.enabled,
				Prompt:        strings.TrimSpace(parsed.body),
			})
			if parsed.enabled {
				rules = append(rules, parsed)
			}
		}
	}
	slices.SortFunc(summary.SceneRules, func(a, b SceneRuleSummary) int {
		if a.Enabled != b.Enabled {
			if a.Enabled {
				return -1
			}
			return 1
		}
		if ta, tb := sceneRuleTier(a), sceneRuleTier(b); ta != tb {
			return tb - ta
		}
		if a.Priority != b.Priority {
			return b.Priority - a.Priority
		}
		return strings.Compare(a.File, b.File)
	})
	store.summary, store.files, store.global, store.rules = summary, files, global, rules
	return nil
}
