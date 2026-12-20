package phonemic

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
	"github.com/ybbapp/mypeless/internal/stt"
)

// EnableIME installs a per-connection consent window. Closing it ends sharing.
func (service *Service) EnableIME(dir string, export func() stt.VocabularySnapshot) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	resources := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		resources = filepath.Join(resources, "..", "Resources")
	}
	compiler := &personal.Compiler{Dir: dir, Table: filepath.Join(resources, "ime", "readings.tsv"), Export: export}
	catalog := domainCatalog(filepath.Join(resources, "ime", "domains-manifest.json"))
	compiler.Recommend = func(s stt.VocabularySnapshot) []imepack.Recommendation {
		return recommendedPacks(s, catalog, time.Now())
	}
	service.mu.Lock()
	service.ime = &imeProvider{compiler.Snapshot, confirmIME}
	service.mu.Unlock()
}

func confirmIME(ctx context.Context, code string, report personal.Report, revoke func()) bool {
	lang := i18n.DetectUILanguage()
	tr := func(key string, args ...any) string { return i18n.T(lang, "ime."+key, args...) }
	answer := make(chan bool, 1)
	approved := ui.NewSignal(false)
	var window *mygo.Window
	finish := func() {
		if approved.Get() {
			revoke()
		} else {
			select {
			case answer <- false:
			default:
			}
		}
	}
	window = mygo.NewWindow(mygo.WindowOptions{Title: tr("title"), Width: 440, Height: 320, Hidden: true, Content: ui.View(func() {
		ui.Column().Style(s.Padding(18), s.Gap(12), s.Height(s.Fill)).Children(func() {
			ui.Text(tr("code", code)).Style(s.FontSize(18))
			ui.DynamicOn(approved.Get, func(active bool) {
				if active {
					ui.Button(tr("revoke")).OnClick(func() { window.Close() })
				} else {
					ui.Text(tr("verify"))
					ui.Row().Style(s.Gap(12)).Children(func() {
						ui.Button(tr("deny")).OnClick(func() { window.Close() })
						ui.Button(tr("allow")).OnClick(func() {
							if ctx.Err() == nil && !approved.Get() {
								approved.Set(true)
								select {
								case answer <- true:
								default:
								}
							}
						})
					})
				}
			})
			if report.Truncated > 0 {
				ui.Text(tr("truncated", report.Truncated))
			}
			if len(report.Missing) > 0 {
				ui.ScrollView().Style(s.Grow(1)).Children(func() { ui.Text(tr("missing", strings.Join(report.Missing, "、"))) })
			}
		})
	})})
	window.OnClose(func(*mygo.CloseEvent) { finish() })
	window.Show()
	go func() { <-ctx.Done(); window.Destroy() }()
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(imepack.Idle):
		return false
	}
}
