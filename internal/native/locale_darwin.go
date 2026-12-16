//go:build darwin

package native

import "github.com/ebitengine/purego/objc"

// PreferredLanguages returns macOS preferred language identifiers, such as
// "zh-Hans-CN", from NSLocale. It does not prompt for permission and does
// not spawn a process. A failure returns nil so the caller can fall back
// to locale environment variables.
func PreferredLanguages() []string {
	if _, err := loadMacAPI(); err != nil {
		return nil
	}
	defer autoreleasePool()()
	list := send[objc.ID](class("NSLocale"), "preferredLanguages")
	if list == 0 {
		return nil
	}
	count := send[int](list, "count")
	if count <= 0 {
		return nil
	}
	if count > 8 {
		count = 8
	}
	out := make([]string, 0, count)
	for i := range count {
		item := send[objc.ID](list, "objectAtIndex:", i)
		if item == 0 {
			continue
		}
		if tag := goString(item); tag != "" {
			out = append(out, tag)
		}
	}
	return out
}
