//go:build darwin

package native

import (
	"strings"
	"testing"
)

func TestPreferredLanguagesDoesNotPrompt(t *testing.T) {
	tags := PreferredLanguages()
	for _, tag := range tags {
		if strings.TrimSpace(tag) == "" || strings.ContainsAny(tag, "\n\r") {
			t.Fatalf("unexpected preferred language tag %q in %q", tag, tags)
		}
	}
}
