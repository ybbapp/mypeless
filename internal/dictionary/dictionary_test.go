package dictionary

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestApplyCorrections(t *testing.T) {
	rules := []domain.CorrectionRule{
		{ID: 1, Pattern: "api", Replacement: "API", Enabled: true},
		{ID: 2, Pattern: "open ai", Replacement: "OpenAI", Enabled: true},
		{ID: 3, Pattern: "foo", Replacement: "bar", Enabled: true},
		{ID: 4, Pattern: "bar", Replacement: "baz", Enabled: true},
		{ID: 5, Pattern: "disabled", Replacement: "ENABLED", Enabled: false},
		{ID: 6, Pattern: "人工智能", Replacement: "AI", Enabled: true},
		{ID: 7, Pattern: "MySQL", Replacement: "PostgreSQL", Enabled: true},
		{ID: 8, Pattern: "go", Replacement: "Go", Enabled: true},
		{ID: 9, Pattern: "google", Replacement: "Google", Enabled: true},
	}

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "longest pattern first and non-cascading",
			in:   "foo and bar with open ai",
			want: "bar and baz with OpenAI",
		},
		{
			name: "word boundary prevents partial replacement inside english words",
			in:   "capital api my_api google go",
			want: "capital API my_api Google Go",
		},
		{
			name: "mixed chinese and english boundaries",
			in:   "用api调用人工智能和go语言，在mysql里",
			want: "用API调用AI和Go语言，在PostgreSQL里",
		},
		{
			name: "case insensitive matching",
			in:   "OPEN AI and Api and MYSQL",
			want: "OpenAI and API and PostgreSQL",
		},
		{
			name: "disabled rule ignored",
			in:   "keep disabled intact",
			want: "keep disabled intact",
		},
		{
			name: "empty text",
			in:   "",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyCorrections(tc.in, rules)
			if got != tc.want {
				t.Fatalf("ApplyCorrections(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestApplyCorrectionsLongestSamePrefix(t *testing.T) {
	rules := []domain.CorrectionRule{
		{Pattern: "type", Replacement: "TYPE", Enabled: true},
		{Pattern: "type script", Replacement: "TypeScript", Enabled: true},
	}
	got := ApplyCorrections("I use type script and type checking", rules)
	if got != "I use TypeScript and TYPE checking" {
		t.Fatalf("got %q", got)
	}
}

func TestJSONExportImportAndDeduplication(t *testing.T) {
	in := domain.DictionaryFile{
		Version: 1,
		Words: []domain.DictionaryEntry{
			{ID: 99, Word: "Kubernetes", Category: "tech", Weight: 1.5, Pronunciation: "koo-ber-net-eez", Aliases: []string{"k8s", "kube"}},
		},
		Corrections: []domain.CorrectionRule{
			{ID: 42, Pattern: "k8", Replacement: "Kubernetes", Enabled: true},
		},
	}

	var buf bytes.Buffer
	if err := Export(domain.DictionaryJSON, in, &buf); err != nil {
		t.Fatalf("Export JSON: %v", err)
	}

	var exported domain.DictionaryFile
	if err := json.Unmarshal(buf.Bytes(), &exported); err != nil {
		t.Fatalf("Unmarshal exported JSON: %v", err)
	}
	if exported.Words[0].ID != 0 || exported.Corrections[0].ID != 0 {
		t.Fatalf("expected exported IDs to be omitted, got word=%d corr=%d", exported.Words[0].ID, exported.Corrections[0].ID)
	}

	// Import with duplicates and invalid entries.
	raw := `{
		"version": 1,
		"words": [
			{"id": 7, "word": "Kubernetes", "aliases": ["k8s"]},
			{"word": "  "},
			{"word": "Antigravity", "weight": -1},
			{"word": "MyGo"}
		],
		"corrections": [
			{"pattern": "k8", "replacement": "Kubernetes", "enabled": true},
			{"pattern": "", "replacement": "x", "enabled": true},
			{"pattern": "my go", "replacement": "MyGo", "enabled": true}
		]
	}`

	res, err := ImportAgainst(domain.DictionaryJSON, strings.NewReader(raw), in)
	if err != nil {
		t.Fatalf("ImportAgainst JSON: %v", err)
	}
	if res.Report.Accepted != 2 {
		t.Fatalf("Accepted = %d, want 2", res.Report.Accepted)
	}
	if res.Report.SkippedDuplicates != 2 {
		t.Fatalf("SkippedDuplicates = %d, want 2", res.Report.SkippedDuplicates)
	}
	if res.Report.SkippedInvalid != 3 {
		t.Fatalf("SkippedInvalid = %d, want 3", res.Report.SkippedInvalid)
	}
	if len(res.Report.Errors) != 3 {
		t.Fatalf("len(Errors) = %d, want 3", len(res.Report.Errors))
	}
	if res.Report.Errors[0].Row != 2 || res.Report.Errors[1].Row != 3 || res.Report.Errors[2].Row != 6 {
		t.Fatalf("unexpected 1-based error rows: %+v", res.Report.Errors)
	}
	if len(res.File.Words) != 1 || res.File.Words[0].Word != "MyGo" {
		t.Fatalf("unexpected imported words: %+v", res.File.Words)
	}
	if len(res.File.Corrections) != 1 || res.File.Corrections[0].Pattern != "my go" {
		t.Fatalf("unexpected imported corrections: %+v", res.File.Corrections)
	}
}

func TestCSVExportImportStrictColumnsAndErrors(t *testing.T) {
	file := domain.DictionaryFile{
		Version: 1,
		Words: []domain.DictionaryEntry{
			{Word: "PostgreSQL", Pronunciation: "post-gres", Category: "db", Weight: 2.0, Aliases: []string{"postgres", "pg"}},
		},
		Corrections: []domain.CorrectionRule{
			{Pattern: "post gres", Replacement: "PostgreSQL", Enabled: false},
		},
	}

	var buf bytes.Buffer
	if err := Export(domain.DictionaryCSV, file, &buf); err != nil {
		t.Fatalf("Export CSV: %v", err)
	}

	rows, err := csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("Read CSV: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 CSV rows, got %d", len(rows))
	}
	// Verify column order matches DictionaryCSVRow.
	wantHeader := []string{"type", "word", "pronunciation", "wrong_phrase", "correct_phrase", "enabled", "category", "weight", "aliases"}
	for i, col := range wantHeader {
		if rows[0][i] != col {
			t.Fatalf("header[%d] = %q, want %q", i, rows[0][i], col)
		}
	}
	if rows[1][0] != "dictionary" || rows[1][1] != "PostgreSQL" || rows[1][8] != `["postgres","pg"]` {
		t.Fatalf("unexpected word row: %#v", rows[1])
	}
	if rows[2][0] != "correction" || rows[2][3] != "post gres" || rows[2][4] != "PostgreSQL" || rows[2][5] != "false" {
		t.Fatalf("unexpected correction row: %#v", rows[2])
	}

	// Re-import roundtrip + invalid rows.
	csvInput := strings.Join([]string{
		"type,word,pronunciation,wrong_phrase,correct_phrase,enabled,category,weight,aliases",
		`dictionary,PostgreSQL,post-gres,,,,db,2,"[""postgres"",""pg""]"`,
		`dictionary,SQLite,,,,,db,1.2,"not-json"`,
		`correction,,,teh,the,maybe,,,`,
		`unknown,foo,,,,,,,,`,
		`dictionary,bad-col-count`,
		`correction,,,open ai,OpenAI,true,,,`,
	}, "\n")

	res, err := Import(domain.DictionaryCSV, strings.NewReader(csvInput))
	if err != nil {
		t.Fatalf("Import CSV: %v", err)
	}
	if res.Report.Accepted != 2 {
		t.Fatalf("Accepted = %d, want 2", res.Report.Accepted)
	}
	if res.Report.SkippedInvalid != 4 {
		t.Fatalf("SkippedInvalid = %d, want 4", res.Report.SkippedInvalid)
	}
	wantErrRows := []int{3, 4, 5, 6}
	for i, wantRow := range wantErrRows {
		if res.Report.Errors[i].Row != wantRow {
			t.Fatalf("Errors[%d].Row = %d, want %d", i, res.Report.Errors[i].Row, wantRow)
		}
	}
}

func TestTXTImportAndExportUnsupported(t *testing.T) {
	txt := "\xEF\xBB\xBF# Comment line\n\n// Another comment\nKubernetes\n  kubernetes  \nMySQL\n"
	res, err := Import(domain.DictionaryTXT, strings.NewReader(txt))
	if err != nil {
		t.Fatalf("Import TXT: %v", err)
	}
	if res.Report.Accepted != 2 || res.Report.SkippedDuplicates != 1 {
		t.Fatalf("unexpected TXT report: %+v", res.Report)
	}
	if len(res.File.Words) != 2 || res.File.Words[0].Word != "Kubernetes" || res.File.Words[1].Word != "MySQL" {
		t.Fatalf("unexpected TXT words: %+v", res.File.Words)
	}

	var buf bytes.Buffer
	if err := Export(domain.DictionaryTXT, res.File, &buf); err == nil {
		t.Fatal("expected error exporting TXT")
	}
}
