package phonemic

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

func WithControlHandoverDelay(delay time.Duration) Option {
	return func(service *Service) { service.controlHandoverDelay = delay }
}

type controlRequest struct {
	requester *peer
	deadline  time.Time
	timer     *time.Timer
}

type controlDevice struct {
	DeviceID     string `json:"deviceId"`
	DeviceName   string `json:"deviceName"`
	IsController bool   `json:"isController"`
}

type pendingRequest struct {
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	RemainingMs int64  `json:"remainingMs"`
	TotalMs     int64  `json:"totalMs"`
}

type controlState struct {
	Type               string          `json:"type"`
	IsController       bool            `json:"isController"`
	IsRequester        bool            `json:"isRequester"`
	ControllerDeviceID string          `json:"controllerDeviceId"`
	ControllerName     string          `json:"controllerName"`
	ConnectedCount     int             `json:"connectedCount"`
	Devices            []controlDevice `json:"devices"`
	PendingRequest     *pendingRequest `json:"pendingRequest,omitempty"`
}

func channelOpen(channel *webrtc.DataChannel) bool {
	return channel != nil && channel.ReadyState() == webrtc.DataChannelStateOpen
}

func (room *pairing) cancelRequest() {
	if request := room.pendingControl; request != nil {
		request.timer.Stop()
		room.pendingControl = nil
		room.controlDirty = true
	}
}

func (s *Service) successorLocked(room *pairing) *peer {
	if request := room.pendingControl; request != nil && s.healthyPeerLocked(room, request.requester) {
		return request.requester
	}
	var next *peer
	for _, candidate := range room.peers {
		if candidate != room.controller && s.healthyPeerLocked(room, candidate) && (next == nil || candidate.deviceID < next.deviceID) {
			next = candidate
		}
	}
	return next
}

func (s *Service) setControllerLocked(room *pairing, next *peer) {
	old := room.controller
	if old == next {
		return
	}
	epoch := s.remote.controlEpoch.Add(1)
	if old != nil {
		s.remote.appSwitch.cancelForPeer(old, "control_changed", true)
		old.ime.clear()
		// A replacement WebRTC connection for the same device keeps its track.
		if s.recording != nil && (next == nil || old.deviceID == "" || old.deviceID != next.deviceID) {
			s.recording.disconnect()
		}
		if rx := old.fileRx; rx != nil {
			rx.abortFile()
			// Share injection rechecks ownership under s.mu. Release the old
			// focus outside this lock, without affecting a later control grant.
			go rx.share.releaseEpoch(old.controlEpoch)
		}
		s.computeProxy.cancelForPeer(old)
		s.silenceLocked()
	}
	if next == nil || old == nil || old.deviceID != next.deviceID {
		room.cancelRequest()
	}
	if next != nil {
		next.controlEpoch = epoch
	}
	room.controller = next
	room.replayOnGrant = next != nil
	room.controlDirty = true
	s.state.Packets, s.publishedPackets = 0, 0
	s.lastPCM = time.Time{}
}

func (s *Service) reconcileLocked(room *pairing) {
	if request := room.pendingControl; request != nil && !s.healthyPeerLocked(room, request.requester) {
		room.cancelRequest()
	}
	if !s.healthyPeerLocked(room, room.controller) {
		next := s.successorLocked(room)
		if next == nil && room.controller != nil && room.controller.connected && room.peers[room.controller.clientID] == room.controller {
			next = room.controller
		}
		s.setControllerLocked(room, next)
	}
	count := 0
	for _, current := range room.peers {
		if current.connected {
			count++
		}
	}
	state := &s.state
	before := *state
	s.setConnectedLocked(count > 0)
	state.ConnectedCount, state.Waiting = count, count == 0
	state.Control, state.InputChannel, state.Muted = false, false, false
	state.ControllerDeviceID, state.ControllerName, state.Route, state.PeerIP = "", "", "", ""
	if current := room.controller; current != nil {
		state.Control, state.InputChannel, state.Muted = current.controlOpen, channelOpen(current.input), current.muted
		state.ControllerDeviceID, state.ControllerName = current.deviceID, current.deviceName
		state.Route, state.PeerIP = "lan", current.peerIP
	}
	if room.controlDirty || before.InputChannel != state.InputChannel || before.PeerIP != state.PeerIP || before.Control != state.Control {
		s.notifyLocked()
	}
}

func (s *Service) negotiateControlLocked(room *pairing, sender *peer, action string) {
	switch action {
	case "request-control":
		if sender == room.controller || !s.healthyPeerLocked(room, sender) {
			return
		}
		room.cancelRequest()
		if !s.healthyPeerLocked(room, room.controller) || s.controlHandoverDelay <= 0 {
			s.setControllerLocked(room, sender)
		} else {
			request := &controlRequest{requester: sender, deadline: time.Now().Add(s.controlHandoverDelay)}
			room.pendingControl = request
			room.controlDirty = true
			request.timer = time.AfterFunc(min(time.Second, s.controlHandoverDelay), func() { s.tickControl(room, request) })
		}
	case "cancel-control-request":
		if room.pendingControl != nil && room.pendingControl.requester == sender {
			room.cancelRequest()
		}
	case "yield-control":
		if sender == room.controller {
			if next := s.successorLocked(room); next != nil {
				s.setControllerLocked(room, next)
			}
		}
	}
	s.reconcileLocked(room)
}

func (s *Service) tickControl(room *pairing, request *controlRequest) {
	s.mu.Lock()
	if s.room != room || room.pendingControl != request {
		s.mu.Unlock()
		return
	}
	if remaining := time.Until(request.deadline); remaining > 0 {
		request.timer.Reset(min(time.Second, remaining))
		room.controlDirty = true
	} else {
		room.cancelRequest()
		if s.healthyPeerLocked(room, request.requester) {
			s.setControllerLocked(room, request.requester)
		}
	}
	s.reconcileLocked(room)
	s.mu.Unlock()
	s.syncRemote()
}

func (s *Service) broadcastControlState() {
	s.mu.Lock()
	room := s.room
	if room == nil || !room.controlDirty {
		s.mu.Unlock()
		return
	}
	room.controlDirty = false
	state := controlState{Type: "control-state", ControllerDeviceID: s.state.ControllerDeviceID, ControllerName: s.state.ControllerName, ConnectedCount: s.state.ConnectedCount}
	var requester *peer
	if request := room.pendingControl; request != nil {
		requester = request.requester
		remaining := max(0, time.Until(request.deadline))
		state.PendingRequest = &pendingRequest{requester.deviceID, requester.deviceName, (remaining + time.Millisecond - 1).Milliseconds(), s.controlHandoverDelay.Milliseconds()}
	}
	channels := make(map[*peer]*webrtc.DataChannel)
	controller := room.controller
	replay := room.replayOnGrant
	room.replayOnGrant = false
	for _, current := range room.peers {
		if !current.connected {
			continue
		}
		state.Devices = append(state.Devices, controlDevice{current.deviceID, current.deviceName, current == controller})
		if current.controlOpen {
			channels[current] = current.control
		}
	}
	s.mu.Unlock()
	slices.SortFunc(state.Devices, func(left, right controlDevice) int { return strings.Compare(left.DeviceID, right.DeviceID) })
	for current, channel := range channels {
		state.IsController, state.IsRequester = current == controller, current == requester
		data, _ := json.Marshal(state)
		_ = channel.SendText(string(data))
		// A controller becomes connected only once PCM is open. Replay after
		// the grant so clients that ignored earlier captions can catch up.
		if replay && state.IsController {
			s.replayCaption(channel, "")
		}
	}
}
