package ui

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

const (
	// PairNotificationPrefix prefixes macOS notification identifiers for LAN phone pairing requests.
	PairNotificationPrefix = "pair-req:"
	// PairNotificationGroup groups pairing request notifications in Notification Center.
	PairNotificationGroup = "pair-request"
	// PairExpireCooldown prevents reconnect notification storms after a request expires naturally.
	PairExpireCooldown = 60 * time.Second
)

// PairNotificationID returns the stable notification identifier for deviceID.
func PairNotificationID(deviceID string) string {
	return PairNotificationPrefix + strings.TrimSpace(deviceID)
}

// ParsePairNotificationID extracts the deviceID from a pairing notification ID.
func ParsePairNotificationID(id string) (string, bool) {
	devID, ok := strings.CutPrefix(id, PairNotificationPrefix)
	devID = strings.TrimSpace(devID)
	if !ok || devID == "" {
		return "", false
	}
	return devID, true
}

// HandlePairNotificationClick routes a clicked notification to the phone pairing card
// and brings the main window to the front. It returns false for unrelated notification IDs.
func HandlePairNotificationClick(id string, nav *Navigator, showMain func()) bool {
	if _, ok := ParsePairNotificationID(id); !ok {
		return false
	}
	if nav != nil {
		nav.Navigate(PagePhonePairing)
	}
	if showMain != nil {
		showMain()
	}
	return true
}

// PendingPairItem unifies pending entries from PendingPairRequests and PhoneDevices.
type PendingPairItem struct {
	DeviceID   string
	DeviceName string
	Platform   string
	IP         string
	RequestID  string
	FromDevice bool
}

// DisplayName returns a human-friendly label for the requesting device.
func (p PendingPairItem) DisplayName() string {
	if name := strings.TrimSpace(p.DeviceName); name != "" {
		return name
	}
	return strings.TrimSpace(p.DeviceID)
}

func pendingPairItemsEqual(a, b []PendingPairItem) bool {
	return slices.Equal(a, b)
}

// CollectPendingPairItems returns the deduplicated union of PendingPairRequests and
// PhoneDevices with Status == Pending, keyed by DeviceID.
// When a device appears in both sources, the active PendingPairRequest entry wins
// so approval and rejection complete in one step.
func CollectPendingPairItems(svc PhoneMicService) []PendingPairItem {
	if svc == nil {
		return nil
	}
	var out []PendingPairItem
	indexByID := make(map[string]int)

	if approver, ok := svc.(phonePairApprover); ok {
		for _, req := range approver.PendingPairRequests() {
			devID := strings.TrimSpace(req.DeviceID)
			if devID == "" {
				continue
			}
			item := PendingPairItem{
				DeviceID:   devID,
				DeviceName: strings.TrimSpace(req.DeviceName),
				Platform:   strings.TrimSpace(req.Platform),
				IP:         strings.TrimSpace(req.IP),
				RequestID:  req.RequestID,
			}
			if idx, exists := indexByID[devID]; exists {
				out[idx] = item
				continue
			}
			indexByID[devID] = len(out)
			out = append(out, item)
		}
	}

	if access, ok := svc.(phoneAccess); ok {
		for _, dev := range access.PhoneDevices() {
			if dev.Status != phonemic.Pending {
				continue
			}
			devID := strings.TrimSpace(dev.DeviceID)
			if devID == "" {
				continue
			}
			if idx, exists := indexByID[devID]; exists {
				out[idx].FromDevice = true
				if out[idx].DeviceName == "" {
					out[idx].DeviceName = strings.TrimSpace(dev.DeviceName)
				}
				if out[idx].IP == "" {
					out[idx].IP = strings.TrimSpace(dev.IP)
				}
				continue
			}
			indexByID[devID] = len(out)
			out = append(out, PendingPairItem{
				DeviceID:   devID,
				DeviceName: strings.TrimSpace(dev.DeviceName),
				IP:         strings.TrimSpace(dev.IP),
				FromDevice: true,
			})
		}
	}

	return out
}

// PairNotification describes a desktop notification emitted for a pairing request.
type PairNotification struct {
	ID    string
	Title string
	Body  string
	Group string
}

// PairNotificationSink abstracts desktop notification delivery for testing.
type PairNotificationSink interface {
	Supported() bool
	Show(PairNotification) error
	Close(id string)
}

type noopPairNotificationSink struct{}

func (noopPairNotificationSink) Supported() bool             { return false }
func (noopPairNotificationSink) Show(PairNotification) error { return nil }
func (noopPairNotificationSink) Close(string)                {}

// MyGoPairNotificationSink delivers notifications via MyGo's native notification API.
type MyGoPairNotificationSink struct {
	mu    sync.Mutex
	shown map[string]*mygo.Notification
}

// Supported reports whether desktop notifications are supported in this environment.
func (s *MyGoPairNotificationSink) Supported() bool {
	return mygo.NotificationsSupported()
}

// Show displays or replaces the notification identified by n.ID.
func (s *MyGoPairNotificationSink) Show(n PairNotification) error {
	note := mygo.NewNotification(mygo.NotificationOptions{
		ID:    n.ID,
		Title: n.Title,
		Body:  n.Body,
		Group: n.Group,
	})
	s.mu.Lock()
	if s.shown == nil {
		s.shown = make(map[string]*mygo.Notification)
	}
	s.shown[n.ID] = note
	s.mu.Unlock()
	err := note.Show()
	if err != nil {
		s.mu.Lock()
		if s.shown[n.ID] == note {
			delete(s.shown, n.ID)
		}
		s.mu.Unlock()
	}
	return err
}

// Close removes the notification identified by id from Notification Center.
func (s *MyGoPairNotificationSink) Close(id string) {
	if id == "" || !mygo.NotificationsSupported() {
		return
	}
	s.mu.Lock()
	note := s.shown[id]
	delete(s.shown, id)
	s.mu.Unlock()
	if note == nil {
		note = mygo.NewNotification(mygo.NotificationOptions{ID: id})
	}
	note.Close()
}

type pairNotifyRecord struct {
	requestID  string
	notifiedAt time.Time
}

type pairNotifyListener struct {
	onPending   func([]PendingPairItem)
	onFirstSeen func(PendingPairItem)
}

// PairNotifierOptions configures a PairNotifier coordinator.
type PairNotifierOptions struct {
	PhoneMic    PhoneMicService
	Translator  *i18n.Translator
	Language    func() domain.Language
	Sink        PairNotificationSink
	Now         func() time.Time
	Cooldown    time.Duration
	AsyncShow   bool
	OnPending   func([]PendingPairItem)
	OnFirstSeen func(PendingPairItem)
}

// PairNotifier coordinates desktop and in-app notifications for pending LAN
// pairing requests, strictly deduplicating by deviceID so retries with a new
// requestID or unrelated Watch events never alert more than once per cycle.
type PairNotifier struct {
	opts     PairNotifierOptions
	tr       *i18n.Translator
	sink     PairNotificationSink
	now      func() time.Time
	cooldown time.Duration

	mu        sync.Mutex
	active    map[string]*pairNotifyRecord
	cooldowns map[string]time.Time
	lastItems []PendingPairItem
	hasSynced bool
	nextSubID int
	subs      map[int]pairNotifyListener
}

// NewPairNotifier creates a PairNotifier coordinator.
func NewPairNotifier(opts PairNotifierOptions) *PairNotifier {
	tr := opts.Translator
	if tr == nil {
		tr = &i18n.Translator{}
	}
	sink := opts.Sink
	if sink == nil {
		sink = &MyGoPairNotificationSink{}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	cooldown := opts.Cooldown
	if cooldown <= 0 {
		cooldown = PairExpireCooldown
	}
	return &PairNotifier{
		opts:      opts,
		tr:        tr,
		sink:      sink,
		now:       now,
		cooldown:  cooldown,
		active:    make(map[string]*pairNotifyRecord),
		cooldowns: make(map[string]time.Time),
		subs:      make(map[int]pairNotifyListener),
	}
}

// Subscribe registers reactive callbacks for pending list updates and first-seen
// pairing notifications, returning an unsubscribe function.
func (n *PairNotifier) Subscribe(onPending func([]PendingPairItem), onFirstSeen func(PendingPairItem)) func() {
	if n == nil {
		return func() {}
	}
	n.mu.Lock()
	id := n.nextSubID
	n.nextSubID++
	n.subs[id] = pairNotifyListener{onPending: onPending, onFirstSeen: onFirstSeen}
	current := slices.Clone(n.lastItems)
	synced := n.hasSynced
	n.mu.Unlock()
	if synced && onPending != nil {
		onPending(current)
	}
	return func() {
		n.mu.Lock()
		delete(n.subs, id)
		n.mu.Unlock()
	}
}

// Pending returns the latest snapshot of pending pairing items.
func (n *PairNotifier) Pending() []PendingPairItem {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.hasSynced {
		return CollectPendingPairItems(n.opts.PhoneMic)
	}
	return slices.Clone(n.lastItems)
}

// Start subscribes to PhoneMic.Watch(ctx) and runs Sync until ctx is canceled.
// It performs an initial Sync immediately so pending requests are delivered even
// when the main window starts hidden.
func (n *PairNotifier) Start(ctx context.Context) {
	if n == nil || n.opts.PhoneMic == nil {
		return
	}
	events := n.opts.PhoneMic.Watch(ctx)
	n.Sync()
	if events == nil {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				n.Sync()
			}
		}
	}()
}

// MarkResolved records an explicit user action (approve, reject, or remove) on
// deviceID. It immediately clears the desktop notification and skips the expiry
// cooldown so a future pairing cycle for the same device notifies again.
func (n *PairNotifier) MarkResolved(deviceID string) {
	if n == nil {
		return
	}
	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		return
	}
	n.mu.Lock()
	delete(n.active, devID)
	delete(n.cooldowns, devID)
	n.mu.Unlock()
	if n.sink != nil {
		n.sink.Close(PairNotificationID(devID))
	}
}

// Sync reconciles current pending requests against deduplication state, closing
// stale notifications and emitting at most one alert per deviceID per pending cycle.
func (n *PairNotifier) Sync() {
	if n == nil || n.opts.PhoneMic == nil {
		return
	}
	items := CollectPendingPairItems(n.opts.PhoneMic)
	now := n.now()

	var (
		toClose     []string
		toNotify    []PendingPairItem
		listChanged bool
		listeners   []pairNotifyListener
	)

	n.mu.Lock()
	present := make(map[string]PendingPairItem, len(items))
	for _, item := range items {
		present[item.DeviceID] = item
	}

	// Prune expired cooldowns.
	for devID, until := range n.cooldowns {
		if !now.Before(until) {
			delete(n.cooldowns, devID)
		}
	}

	// Devices that left pending without MarkResolved expired naturally -> close + cooldown.
	for devID := range n.active {
		if _, stillPending := present[devID]; !stillPending {
			delete(n.active, devID)
			n.cooldowns[devID] = now.Add(n.cooldown)
			toClose = append(toClose, PairNotificationID(devID))
		}
	}

	// Alert only on first entry into pending (and outside expiration cooldown).
	for _, item := range items {
		if rec, exists := n.active[item.DeviceID]; exists {
			// Same device retrying with a new requestID stays silently deduplicated.
			rec.requestID = item.RequestID
			continue
		}
		if until, cooling := n.cooldowns[item.DeviceID]; cooling && now.Before(until) {
			continue
		}
		n.active[item.DeviceID] = &pairNotifyRecord{
			requestID:  item.RequestID,
			notifiedAt: now,
		}
		toNotify = append(toNotify, item)
	}

	if !n.hasSynced || !pendingPairItemsEqual(n.lastItems, items) {
		n.lastItems = slices.Clone(items)
		n.hasSynced = true
		listChanged = true
	}

	if listChanged || len(toNotify) > 0 {
		listeners = make([]pairNotifyListener, 0, len(n.subs))
		for _, sub := range n.subs {
			listeners = append(listeners, sub)
		}
	}
	n.mu.Unlock()

	for _, id := range toClose {
		if n.sink != nil {
			n.sink.Close(id)
		}
	}

	if listChanged {
		if n.opts.OnPending != nil {
			n.opts.OnPending(slices.Clone(items))
		}
		for _, sub := range listeners {
			if sub.onPending != nil {
				sub.onPending(slices.Clone(items))
			}
		}
	}

	if len(toNotify) == 0 {
		return
	}

	for _, item := range toNotify {
		if n.opts.OnFirstSeen != nil {
			n.opts.OnFirstSeen(item)
		}
		for _, sub := range listeners {
			if sub.onFirstSeen != nil {
				sub.onFirstSeen(item)
			}
		}
	}

	lang := n.language()
	for _, item := range toNotify {
		note := n.buildNotification(lang, item)
		if n.opts.AsyncShow {
			devID := item.DeviceID
			go n.deliverNotification(devID, note)
		} else {
			n.deliverNotification(item.DeviceID, note)
		}
	}
}

func (n *PairNotifier) language() domain.Language {
	if n.opts.Language != nil {
		if lang := n.opts.Language(); lang != "" {
			return lang
		}
	}
	return i18n.DetectUILanguage()
}

func (n *PairNotifier) buildNotification(lang domain.Language, item PendingPairItem) PairNotification {
	title := t(n.tr, lang, "pair.notify.title")
	name := item.DisplayName()
	source := strings.TrimSpace(item.IP)
	if source == "" && item.Platform != "" {
		source = strings.TrimSpace(item.Platform)
	}
	body := t(n.tr, lang, "pair.notify.bodyNoSource", name)
	if source != "" {
		body = t(n.tr, lang, "pair.notify.body", name, source)
	}
	return PairNotification{
		ID:    PairNotificationID(item.DeviceID),
		Title: title,
		Body:  body,
		Group: PairNotificationGroup,
	}
}

func (n *PairNotifier) deliverNotification(devID string, note PairNotification) {
	if n.sink == nil || !n.sink.Supported() {
		return
	}
	n.mu.Lock()
	_, active := n.active[devID]
	n.mu.Unlock()
	if !active {
		return
	}
	if err := n.sink.Show(note); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
		log.Printf("show pairing notification for %s: %v", devID, err)
	}
}
