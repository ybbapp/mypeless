package ui

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

type fakeMobileDeploy struct {
	mobiledeploy.Service
	mu     sync.Mutex
	state  mobiledeploy.Snapshot
	events chan struct{}
	runs   [][]string
}

func (f *fakeMobileDeploy) Watch(context.Context) <-chan struct{} { return f.events }
func (f *fakeMobileDeploy) Snapshot() mobiledeploy.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := f.state
	snap.Devices = slices.Clone(snap.Devices)
	return snap
}
func (f *fakeMobileDeploy) SetManaged(platform, id string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.state.Devices {
		if d.Platform == platform && d.ID == id {
			f.state.Devices[i].Managed = on
			return nil
		}
	}
	return mobiledeploy.ErrDenied
}
func (f *fakeMobileDeploy) SetSchedule(cfg mobiledeploy.ScheduleConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.Schedule = cfg
	return nil
}
func (f *fakeMobileDeploy) RunNow(_ context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, ids)
	f.state.Busy = true
	return nil
}
func TestMobileDeployPanel(t *testing.T) {
	view := func(svc mobiledeploy.Service) *mygoui.Tester {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		var copied []string
		opts := newTestOptions(ctrl, PagePhonePairing, &copied)
		opts.PhoneMic = nil
		opts.MobileDeploy = svc
		return mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 920, 1450)
	}
	empty := view(nil)
	empty.Frame()
	if empty.HasText("手机自动更新") {
		t.Fatal("panel without service")
	}
	f := &fakeMobileDeploy{events: make(chan struct{}, 1), state: mobiledeploy.Snapshot{
		Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
		Devices:  []mobiledeploy.Device{{Platform: mobiledeploy.Android, Name: "Pixel", ID: "serial1234", Online: true}, {Platform: mobiledeploy.IOS, Name: "iPhone", ID: "phone5678", Online: true}},
	}}
	tt := view(f)
	waitFor(t, tt, "collapsed panel", func() bool { return tt.HasText("手机自动更新") && !tt.HasText("Pixel") })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("展开更新")
	waitFor(t, tt, "devices", func() bool { return tt.HasText("Pixel") && tt.HasText("iPhone") })
	click("托管 1234")
	waitFor(t, tt, "managed", func() bool { return f.Snapshot().Devices[0].Managed && !tt.HasText("处理中…") })
	click("自动定时更新")
	waitFor(t, tt, "schedule", func() bool { return f.Snapshot().Schedule.Enabled && tt.HasText("保存时间") })
	click("立即检查并安装/续签")
	waitFor(t, tt, "run", func() bool { return f.Snapshot().Busy && tt.HasText("处理中…") })
	_ = tt.Click("立即检查并安装/续签")
	f.mu.Lock()
	f.state.Devices[0].Status = "verified"
	f.state.Busy = false
	f.mu.Unlock()
	f.events <- struct{}{}
	waitFor(t, tt, "watch", func() bool { return tt.HasText("已安装") && !tt.HasText("处理中…") })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) != 1 || !slices.Equal(f.runs[0], []string{"android:serial1234"}) {
		t.Fatalf("runs: %v", f.runs)
	}
}
func TestMobileDeployLocales(t *testing.T) {
	keys := func(lang string) map[string]bool {
		data, err := os.ReadFile("../i18n/locales/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatal(err)
		}
		result := map[string]bool{}
		for k, v := range catalog {
			if strings.HasPrefix(k, "mobileDeploy.") {
				if v == "" {
					t.Fatal(k)
				}
				result[k] = true
			}
		}
		return result
	}
	zh, en := keys("zh"), keys("en")
	if len(zh) == 0 || !maps.Equal(zh, en) {
		t.Fatalf("mobile deploy keys differ: %v / %v", zh, en)
	}
}
