package mobiledeploy

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var suffix = map[string]string{"host": "", "keyboard": ".keyboard", "liveactivity": ".liveactivity", "watch": ".watchkitapp", "share": ".share"}

var paths = map[string]string{"host": "", "keyboard": "PlugIns/MypelessKeyboard.appex", "liveactivity": "PlugIns/MypelessLiveActivity.appex", "watch": "Watch/MypelessWatch.app", "share": "PlugIns/MypelessShare.appex"}

func componentsValid(names []string, _ Channel) bool {
	seen := map[string]bool{}
	for _, n := range names {
		if _, ok := paths[n]; !ok || seen[n] {
			return false
		}
		seen[n] = true
	}
	return seen["host"] && seen["keyboard"]
}

func olderVersion(candidate, current string) bool {
	if !versionRE.MatchString(candidate) || !versionRE.MatchString(current) {
		return true
	}
	before := strings.Split(current, ".")
	for i, s := range strings.Split(candidate, ".") {
		a, e := strconv.Atoi(s)
		b, err := strconv.Atoi(before[i])
		if e != nil || err != nil {
			return true
		}
		if a != b {
			return a < b
		}
	}
	return false
}

func supportsLive(osVersion string) bool {
	v := strings.Split(osVersion, ".")
	if len(v) < 2 {
		return false
	}
	major, _ := strconv.Atoi(v[0])
	minor, _ := strconv.Atoi(v[1])
	return major > 16 || major == 16 && minor >= 2
}

func (p plan) entitlements(name string) dict {
	b := p.Binding
	id := b.Prefix + "." + b.BaseBundleID + suffix[name]
	ent := dict{"application-identifier": id, teamKey: b.TeamID, "get-task-allow": true}
	if name == "host" || name == "keyboard" {
		ent[chainKey] = []any{id, b.Prefix + "." + shared(b.BaseBundleID)}
		if p.group != "" {
			ent[groupKey] = []any{p.group}
		}
	} else if chainAllowed(p.parts[name], id) {
		ent[chainKey] = []any{id}
	}
	return ent
}

func (p plan) rewrite(m dict, name string, c Channel, a Artifact) error {
	base := p.Binding.BaseBundleID
	if m["CFBundleIdentifier"] != c.packageID()+suffix[name] || m["CFBundleShortVersionString"] != a.Version || m["CFBundleVersion"] != strconv.Itoa(a.Build) {
		return ErrArtifact
	}
	m["CFBundleIdentifier"] = base + suffix[name]
	delete(m, "IMEAppGroup")
	if p.group != "" && (name == "host" || name == "keyboard") {
		m["IMEAppGroup"] = p.group
	}
	switch name {
	case "host":
		for _, entry := range array(m["CFBundleURLTypes"]) {
			url, _ := entry.(dict)
			if url["CFBundleURLName"] == c.packageID() {
				url["CFBundleURLName"] = base
			}
		}
		if _, ok := p.parts["liveactivity"]; ok {
			m["NSSupportsLiveActivities"] = true
			m["NSSupportsLiveActivitiesFrequentUpdates"] = false
		} else {
			delete(m, "NSSupportsLiveActivities")
			delete(m, "NSSupportsLiveActivitiesFrequentUpdates")
		}
	case "watch":
		m["WKCompanionAppBundleIdentifier"] = base
	}
	return nil
}

func (p plan) prune(root string, names []string) error {
	if !componentsValid(names, Release) {
		return ErrArtifact
	}
	allowed := map[string]bool{}
	for _, name := range names {
		path := filepath.Join(root, paths[name])
		info, e := os.Stat(path)
		if e != nil || !info.IsDir() {
			return ErrArtifact
		}
		if _, keep := p.parts[name]; !keep {
			if name == "host" || name == "keyboard" {
				return ErrIdentity
			}
			if e = os.RemoveAll(path); e != nil {
				return e
			}
		} else {
			allowed[path] = true
		}
	}
	if _, ok := p.parts["watch"]; !ok {
		if e := os.RemoveAll(filepath.Join(root, "Watch")); e != nil {
			return e
		}
	}
	return filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if slices.Contains([]string{".app", ".appex"}, strings.ToLower(filepath.Ext(path))) && !allowed[path] {
			return ErrArtifact
		}
		return nil
	})
}
