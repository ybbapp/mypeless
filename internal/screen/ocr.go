package screen

import (
	"strings"
	"unicode/utf8"
)

func CleanOCRText(raw string, maxRunes int) string {
	seen := map[string]bool{}
	out := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	text := strings.Join(out, "\n")
	if maxRunes <= 0 {
		maxRunes = 600
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	return string([]rune(text)[:maxRunes])
}
func IsSecureOCRField(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return strings.Contains(r, "secure") || strings.Contains(r, "password") || strings.Contains(r, "axsecuretextfield")
}
