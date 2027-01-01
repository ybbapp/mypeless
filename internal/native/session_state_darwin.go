//go:build darwin && !ios

package native

import (
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/ebitengine/purego/objc"
)

// SessionState requires explicit unlock evidence and a matching foreground console.
func SessionState() (locked, known bool) {
	api, e := loadMacAPI()
	if e != nil {
		return false, false
	}
	s, e := loadSessionAPI()
	if e != nil || api == nil || s == nil || s.copyCurrentDictionary == nil || api.release == nil {
		return false, false
	}
	locked, known, ok := cgLocked(api, s)
	if !ok {
		return false, false
	}
	if locked {
		return true, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, e := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-n", "Root", "-d1", "-a").Output()
	if e != nil {
		return false, false
	}
	return consoleState(data, os.Getuid(), known)
}

type consoleNode struct {
	XMLName  xml.Name
	Value    string        `xml:",chardata"`
	Children []consoleNode `xml:",any"`
}

func (n consoleNode) fields() map[string]consoleNode {
	if n.XMLName.Local != "dict" || len(n.Children)%2 != 0 {
		return nil
	}
	m := map[string]consoleNode{}
	for i := 0; i < len(n.Children); i += 2 {
		k := n.Children[i]
		if k.XMLName.Local != "key" || m[k.Value].XMLName.Local != "" {
			return nil
		}
		m[k.Value] = n.Children[i+1]
	}
	return m
}

func consoleState(data []byte, uid int, cgKnown bool) (bool, bool) {
	var root consoleNode
	if xml.Unmarshal(data, &root) != nil {
		return false, false
	}
	if root.XMLName.Local == "plist" && len(root.Children) == 1 {
		root = root.Children[0]
	}
	if root.XMLName.Local == "array" && len(root.Children) == 1 {
		root = root.Children[0]
	}
	fields := root.fields()
	lock := fields["IOConsoleLocked"].XMLName.Local
	if lock == "true" {
		return true, true
	}
	if lock != "" && lock != "false" {
		return false, false
	}
	users := fields["IOConsoleUsers"]
	if users.XMLName.Local != "array" {
		return false, false
	}
	count := 0
	for _, node := range users.Children {
		u := node.fields()
		if u == nil {
			return false, false
		}
		active := u["kCGSSessionOnConsoleKey"].XMLName.Local == "true"
		for _, key := range []string{"CGSSessionScreenIsLocked", "IOConsoleLocked"} {
			switch u[key].XMLName.Local {
			case "true":
				return true, true
			case "false":
				cgKnown = cgKnown || active
			case "":
			default:
				return false, false
			}
		}
		if active {
			if uid <= 0 || u["kCGSSessionUserIDKey"].Value != strconv.Itoa(uid) {
				return false, false
			}
			count++
		}
	}
	return false, count == 1 && (cgKnown || lock == "false")
}

// WatchSessionInterrupt cancels an active refresh on screen lock, user switch or sleep.
// The caller must still probe before launch and poll for missed notifications.
func WatchSessionInterrupt(cancel func()) func() {
	defer autoreleasePool()()
	distributed := send[objc.ID](class("NSDistributedNotificationCenter"), "defaultCenter")
	workspace := send[objc.ID](class("NSWorkspace"), "sharedWorkspace")
	local := send[objc.ID](workspace, "notificationCenter")
	block := objc.NewBlock(func(_ objc.Block, _ objc.ID) { cancel() })
	type observation struct{ center, token objc.ID }
	var observers []observation
	for name, center := range map[string]objc.ID{"com.apple.screenIsLocked": distributed, "NSWorkspaceWillSleepNotification": local, "NSWorkspaceSessionDidResignActiveNotification": local} {
		token := send[objc.ID](center, "addObserverForName:object:queue:usingBlock:", nsString(name), objc.ID(0), objc.ID(0), block)
		if token == 0 {
			cancel()
			break
		}
		observers = append(observers, observation{center, token})
	}
	return func() {
		defer autoreleasePool()()
		for _, o := range observers {
			send[objc.ID](o.center, "removeObserver:", o.token)
		}
		block.Release()
	}
}
