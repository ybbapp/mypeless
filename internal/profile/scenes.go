package profile

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

type rule struct {
	name, scene, body string
	apps, titles      []string
	priority          int
	inherit, enabled  bool
}

func scalar(value string) string {
	value = strings.TrimSpace(value)
	if decoded, err := strconv.Unquote(value); err == nil {
		return decoded
	}
	return strings.Trim(value, "'")
}

func parseRule(name, text string) (rule, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	result := rule{name: name, body: text, priority: 10, inherit: true, enabled: true}
	header, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return result, nil
	}
	var list *[]string
	for {
		line, rest, more := strings.Cut(header, "\n")
		header = rest
		line = strings.TrimSpace(line)
		if line == "---" {
			result.body = strings.TrimSpace(rest)
			return result, nil
		}
		if !more {
			return result, errors.New("unterminated frontmatter")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if item, ok := strings.CutPrefix(line, "- "); ok && list != nil {
			if value := scalar(item); value != "" {
				*list = append(*list, value)
			}
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		list = nil
		var err error
		switch strings.TrimSpace(key) {
		case "scene":
			result.scene = scalar(value)
		case "priority":
			result.priority, err = strconv.Atoi(scalar(value))
		case "inherit_global":
			result.inherit, err = strconv.ParseBool(scalar(value))
		case "enabled":
			result.enabled, err = strconv.ParseBool(scalar(value))
		case "apps":
			list = &result.apps
		case "titles":
			list = &result.titles
		}
		if err != nil {
			return result, err
		}
		if list != nil && value != "" {
			for item := range strings.SplitSeq(strings.Trim(value, "[]"), ",") {
				if value := scalar(item); value != "" {
					*list = append(*list, value)
				}
			}
		}
	}
}

func (entry rule) match(app domain.ActiveAppContext, scene domain.Scene) int {
	for _, target := range entry.apps {
		if strings.EqualFold(target, app.BundleID) {
			return 4
		}
	}
	for _, target := range entry.apps {
		if strings.EqualFold(target, app.AppName) {
			return 3
		}
	}
	for _, title := range entry.titles {
		if strings.Contains(strings.ToLower(app.WindowTitle), strings.ToLower(title)) {
			return 2
		}
	}
	if len(entry.apps)+len(entry.titles) == 0 && (entry.name == string(scene.Kind)+".md" || entry.scene != "" && entry.scene == string(scene.Kind)) {
		return 1
	}
	return 0
}

// PolishResolution separates cache-stable Tier 1 rules from per-request active
// selection while retaining the legacy combined Instructions string.
type PolishResolution struct {
	Scene          domain.Scene
	Global         string
	StaticRules    []domain.PolishSceneRule
	ActiveRuleID   string
	ActiveRuleBody string
	Extra          string
	IgnoreGlobal   bool
	Source         string
	Instructions   string
}

func (store *Store) ResolvePolishStructured(app domain.ActiveAppContext, defaultSceneID string, builtinScenes []domain.Scene, dbRules []domain.AppStyleRule, contextAdaptation bool) PolishResolution {
	store.mu.Lock()
	defer store.mu.Unlock()
	_ = store.reload()
	scene, extra := scenes.Resolve(app, defaultSceneID, builtinScenes, dbRules, contextAdaptation)
	best := 0
	var chosen rule
	for _, entry := range store.rules {
		rank := entry.match(app, scene)
		if rank > best || rank == best && rank > 0 && entry.priority > chosen.priority {
			best, chosen = rank, entry
		}
	}
	staticRules := make([]domain.PolishSceneRule, 0, len(store.rules))
	for _, entry := range store.rules {
		body := strings.TrimSpace(entry.body)
		if body == "" {
			continue
		}
		staticRules = append(staticRules, domain.PolishSceneRule{
			ID:            "scenes/" + entry.name,
			SceneID:       entry.scene,
			Body:          body,
			InheritGlobal: entry.inherit,
		})
	}
	slices.SortFunc(staticRules, func(left, right domain.PolishSceneRule) int {
		return strings.Compare(left.ID, right.ID)
	})

	res := PolishResolution{
		Scene:       scene,
		Global:      store.global,
		StaticRules: staticRules,
		Extra:       extra,
	}
	global := store.global
	if global != "" {
		res.Source = "polish.md"
	}
	if best > 0 {
		res.Source = "scenes/" + chosen.name
		res.ActiveRuleID = res.Source
		res.ActiveRuleBody = strings.TrimSpace(chosen.body)
		if !chosen.inherit {
			global = ""
			res.IgnoreGlobal = true
		}
		if best > 1 {
			extra = ""
			res.Extra = ""
			if chosen.scene != "" {
				scene, _ = scenes.Resolve(app, chosen.scene, builtinScenes, nil, false)
				res.Scene = scene
			}
		}
		extra = strings.TrimSpace(extra + "\n\n" + chosen.body)
	}
	res.Instructions = strings.TrimSpace(global + "\n\n" + extra)
	return res
}

func (store *Store) ResolvePolish(app domain.ActiveAppContext, defaultSceneID string, builtinScenes []domain.Scene, dbRules []domain.AppStyleRule, contextAdaptation bool) (domain.Scene, string, string) {
	res := store.ResolvePolishStructured(app, defaultSceneID, builtinScenes, dbRules, contextAdaptation)
	return res.Scene, res.Instructions, res.Source
}
