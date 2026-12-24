package native

import "testing"

func TestParseBrowserURLHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://GitHub.com/org/repo?tab=1#top", "github.com"},
		{"http://docs.feishu.cn:8080/wiki/abc", "docs.feishu.cn"},
		{"https://example.com./path", "example.com"},
		{"http://localhost:3000/test", "localhost"},
		{"chrome://settings/privacy", ""},
		{"about:blank", ""},
		{"file:///Users/me/index.html", ""},
		{"ftp://example.com/file", ""},
		{"javascript:alert(1)", ""},
		{"github.com/org/repo", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseBrowserURLHost(tc.in); got != tc.want {
			t.Errorf("parseBrowserURLHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseAddressBarHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://github.com/org/repo", "github.com"},
		{"github.com/org/repo", "github.com"},
		{"Docs.Feishu.CN.", "docs.feishu.cn"},
		{"localhost:8080/api", "localhost"},
		{"chrome://extensions", ""},
		{"about:blank", ""},
		{"Search or enter website name", ""},
		{"newtab", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseAddressBarHost(tc.in); got != tc.want {
			t.Errorf("parseAddressBarHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsBrowserBundle(t *testing.T) {
	for _, id := range []string{"com.apple.Safari", "com.google.Chrome", "company.thebrowser.Browser", "org.mozilla.firefox"} {
		if !isBrowserBundle(id) {
			t.Errorf("expected %q to be recognized as browser", id)
		}
	}
	for _, id := range []string{"com.apple.Notes", "com.electron.lark", "dev.herdr.app", ""} {
		if isBrowserBundle(id) {
			t.Errorf("expected %q not to be recognized as browser", id)
		}
	}
}
