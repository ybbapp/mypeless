package mobileapp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/plugins/sensors"
	"github.com/egoist/mygo/ui"
)

type app struct {
	window                *mygo.Window
	link, text            *ui.Signal[string]
	revision              *ui.Signal[int]
	pad                   pad
	motion                pointing
	stopSensors           func()
	info, cluster         event
	versions              requirements
	transition            time.Time
	impact                bool
	edge                  string
	status, tools         string
	dark, settings        bool
	connected, connecting bool
	recording, starting   bool
	recent                []string
	scanner               *camera.Camera
	scanPending           bool
	cancel                context.CancelFunc
	peer                  *client
	generation            int
	micLock               sync.Mutex
	micCancel             context.CancelFunc
	paint                 func()
	lastCancel            time.Time
}

func newApp(haptic HapticDriver, send func(command)) *app {
	return &app{link: ui.NewSignal(""), text: ui.NewSignal(""), revision: ui.NewSignal(0), pad: pad{haptic: haptic, send: send, screen: point{1920, 1080}}}
}

func Open() {
	remote := newApp(mygo.Haptics, nil)
	remote.pad.send = func(message command) {
		if remote.peer != nil {
			remote.peer.send(message)
		}
	}
	if data, err := mygo.Secrets.Get("mobile-recent"); err == nil {
		_ = json.Unmarshal(data, &remote.recent)
	}
	remote.window = mygo.NewWindow(mygo.WindowOptions{Title: "Mypeless Remote", Content: ui.View(remote.view)})
	plugin := mygo.Native("remoteinput")
	offAudio := plugin.On("pcm", func(raw []byte) {
		var frame struct{ Data []byte }
		if remote.recording && remote.peer != nil && json.Unmarshal(raw, &frame) == nil {
			remote.peer.pcm(frame.Data)
		}
	})
	offTwo := plugin.On("two", func(raw []byte) {
		var gesture struct {
			DX, DY float64
			Tap    bool
		}
		if remote.connected && !remote.settings && time.Since(remote.lastCancel) < time.Second && json.Unmarshal(raw, &gesture) == nil {
			remote.lastCancel = time.Now()
			remote.pad.twoFingers(point{gesture.DX, gesture.DY}, gesture.Tap)
		}
	})
	remote.window.OnHide(func() { remote.stopVoice("cancel"); remote.lock(); remote.closeCamera(); remote.refresh() })
	mygo.App.OnDidResignActive(func() {
		if remote.recording {
			remote.stopVoice("cancel")
		}
		remote.pad.release(time.Now(), true)
		remote.pad.velocity = point{}
		remote.pad.released = time.Time{}
		remote.lock()
		remote.closeCamera()
		remote.refresh()
	})
	mygo.App.OnQuit(func() { offAudio(); offTwo(); remote.disconnect() })
}

func (remote *app) refresh() { remote.revision.Set(remote.revision.Peek() + 1) }

func (remote *app) remember(link string) {
	remote.recent = slices.DeleteFunc(remote.recent, func(value string) bool { return value == link })
	remote.recent = append([]string{link}, remote.recent[:min(4, len(remote.recent))]...)
	data, _ := json.Marshal(remote.recent)
	go mygo.Secrets.Set("mobile-recent", data)
}

func (remote *app) disconnect() {
	remote.generation++
	remote.pad.release(time.Now(), true)
	remote.pad.velocity = point{}
	remote.pad.released = time.Time{}
	remote.pad.apps = nil
	remote.stopVoice("cancel")
	remote.lock()
	remote.closeCamera()
	if remote.cancel != nil {
		remote.cancel()
		remote.cancel = nil
	}
	remote.connected, remote.connecting, remote.settings = false, false, false
	remote.info, remote.cluster, remote.peer = event{}, event{}, nil
	remote.status, remote.tools = "", ""
	remote.edge = ""
	remote.pad.residual = point{}
	remote.pad.screen = point{1920, 1080}
	remote.text.Set("")
	remote.refresh()
}

func (remote *app) pair() {
	room, err := parsePairing(remote.link.Peek())
	if err != nil {
		remote.status = err.Error()
		remote.refresh()
		return
	}
	remote.disconnect()
	remote.versions = requirements{}
	remote.connecting = true
	remote.refresh()
	ctx, cancel := context.WithCancel(context.Background())
	remote.cancel = cancel
	generation := remote.generation
	post := func(change func()) {
		remote.window.Update(func() {
			if generation == remote.generation {
				change()
				remote.refresh()
			}
		})
	}
	go func() {
		versions := checkVersions(ctx, http.DefaultClient, room.origin)
		post(func() { remote.versions = versions })
	}()
	go func() {
		err := connect(ctx, room, func(message event) {
			switch message.Type {
			case "host-info", "cluster-state", "cluster-switch", "apps", "remote-error":
				post(func() { remote.receive(message) })
			}
		}, func(peer *client) {
			post(func() {
				remote.peer, remote.connected, remote.connecting = peer, true, false
				remote.remember(room.origin + "/m#" + room.code)
				go mygo.Native("remoteinput").Call(ctx, "observe", nil, nil)
			})
		})
		post(func() { remote.disconnect(); remote.status = err.Error() })
	}()
}

func (remote *app) receive(message event) {
	switch message.Type {
	case "host-info":
		remote.info = message
	case "cluster-state":
		arrange(message.Hosts)
		remote.cluster = message
		if !message.Enabled || len(message.Hosts) < 2 {
			remote.lock()
		}
	case "cluster-switch":
		remote.pad.haptic.Light()
		remote.cluster.ActiveHostID = message.ToHostID
		remote.edge = message.Edge
		if remote.edge == "" {
			var from, to float64
			for _, item := range remote.cluster.Hosts {
				if item.ID == message.FromHostID {
					from = item.X
				}
				if item.ID == message.ToHostID {
					to = item.X
				}
			}
			remote.edge = "right"
			if from > to {
				remote.edge = "left"
			}
		}
		remote.transition = time.Time{}
		remote.impact = true
		if remote.paint != nil {
			remote.paint()
		}
	case "apps":
		if !remote.pad.switching {
			remote.pad.apps = message.Items
		}
	case "remote-error":
		remote.status = "电脑端未执行，请检查远控权限"
	}
	size := point{remote.info.ScreenWidth, remote.info.ScreenHeight}
	for _, item := range remote.cluster.Hosts {
		if remote.cluster.Enabled && item.ID == remote.cluster.ActiveHostID && item.Width > 0 && item.Height > 0 {
			size = point{item.Width, item.Height}
		}
	}
	if size.x <= 0 || size.y <= 0 {
		size = point{1920, 1080}
	}
	remote.pad.screen = size
}

func (remote *app) lock() {
	if remote.stopSensors != nil {
		remote.stopSensors()
		remote.stopSensors = nil
	}
	remote.motion = pointing{}
}

func (remote *app) toggleMotion() {
	defer remote.refresh()
	if remote.motion.enabled {
		remote.lock()
		return
	}
	remote.motion.enabled = true
	remote.status = ""
	if remote.window == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	remote.stopSensors = cancel
	go func() {
		var stops []func()
		defer func() {
			for _, stop := range stops {
				stop()
			}
		}()
		for _, kind := range []sensors.Sensor{sensors.Accelerometer, sensors.Gyroscope} {
			stop, err := sensors.Watch(ctx, kind, 20*time.Millisecond, func(reading sensors.Reading) {
				if ctx.Err() != nil {
					return
				}
				if kind == sensors.Accelerometer {
					remote.motion.gravity(reading)
					return
				}
				remote.motion.rotate(reading)
				if id := remote.motion.target(remote.cluster.Hosts, remote.cluster.ActiveHostID, reading.Time); id != "" {
					remote.switchHost(id, "sensor")
				}
				if remote.paint != nil {
					remote.paint()
				}
			})
			if err != nil {
				remote.window.Update(func() {
					if ctx.Err() == nil {
						remote.lock()
						remote.status = "传感器不可用，请手动切换"
						remote.refresh()
					}
				})
				return
			}
			stops = append(stops, stop)
		}
		<-ctx.Done()
	}()
}

func (remote *app) switchHost(id, reason string) {
	if id != "" && id != remote.cluster.ActiveHostID {
		remote.pad.send(command{Type: "switch-host", HostID: id, Reason: reason})
	}
}

func (remote *app) closeCamera() {
	if remote.scanner != nil {
		remote.scanner.Destroy()
		remote.scanner = nil
	}
}

func (remote *app) scan() {
	if remote.scanPending {
		return
	}
	if remote.window == nil {
		remote.showCamera(false)
		return
	}
	remote.scanPending = true
	generation := remote.generation
	go func() {
		status, err := permissionflow.Request(context.Background(), permissionflow.Camera)
		remote.window.Update(func() {
			remote.scanPending = false
			if remote.generation == generation {
				remote.showCamera(err == nil && status == permissionflow.Granted)
			}
		})
	}()
}

func (remote *app) showCamera(authorized bool) {
	if authorized {
		scanner, err := camera.New(remote.window, camera.Options{OnCode: func(code camera.Code) {
			if remote.scanner == nil {
				return
			}
			remote.closeCamera()
			remote.link.Set(code.Text)
			remote.status = "请确认配对地址后连接"
			remote.refresh()
		}})
		if err == nil {
			remote.scanner = scanner
			remote.status = ""
			remote.refresh()
			return
		}
	}
	remote.status = "相机不可用，请粘贴链接或房间码"
	remote.refresh()
}

func (remote *app) startVoice() {
	if remote.starting || remote.recording {
		return
	}
	ready := func() {
		remote.recording = true
		remote.pad.send(command{Type: "dictation", Action: "start"})
		remote.pad.haptic.Light()
		remote.refresh()
	}
	if remote.window == nil {
		ready()
		return
	}
	remote.starting = true
	remote.status = ""
	remote.refresh()
	ctx, cancel := context.WithCancel(context.Background())
	remote.micCancel = cancel
	go func() {
		remote.micLock.Lock()
		defer remote.micLock.Unlock()
		status, err := permissionflow.Request(ctx, permissionflow.Microphone)
		plugin := mygo.Native("remoteinput")
		ok := err == nil && status == permissionflow.Granted && ctx.Err() == nil && plugin.Call(context.Background(), "start", nil, nil) == nil
		remote.window.Update(func() {
			if ctx.Err() != nil {
				return
			}
			remote.starting = false
			if ok {
				ready()
			} else {
				remote.status = "无法录音，请检查麦克风权限"
				remote.refresh()
			}
		})
		if ok {
			<-ctx.Done()
			_ = plugin.Call(context.Background(), "stop", nil, nil)
		}
	}()
}

func (remote *app) stopVoice(action string) {
	if remote.micCancel != nil {
		remote.micCancel()
		remote.micCancel = nil
	}
	remote.starting = false
	if remote.recording {
		remote.pad.send(command{Type: "dictation", Action: action})
		if action != "cancel" {
			remote.pad.haptic.Success()
		}
		remote.recording = false
	}
	remote.refresh()
}
