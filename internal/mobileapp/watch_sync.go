package mobileapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const watchSyncVersion = 1

type WatchSyncEndpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type WatchSyncDevice struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	OS           string              `json:"os"`
	Channel      string              `json:"channel"`
	Endpoints    []WatchSyncEndpoint `json:"endpoints"`
	ComputeToken string              `json:"computeToken"`
	LastUsedAt   int64               `json:"lastUsedAt"`
}

type WatchSyncPayload struct {
	Version   int               `json:"version"`
	UpdatedAt int64             `json:"updatedAt"`
	Devices   []WatchSyncDevice `json:"devices"`
}

func watchRouteID(token string) string {
	digest := sha256.Sum256([]byte("mypeless-rid-v1:" + token))
	return hex.EncodeToString(digest[:])[:16]
}

func (remote *app) watchSyncPayload() WatchSyncPayload {
	now := time.Now
	if remote.now != nil {
		now = remote.now
	}
	updatedAt := now().Unix()
	devices := make([]WatchSyncDevice, 0, len(remote.recent))
	seen := make(map[string]struct{}, len(remote.recent))
	for _, link := range remote.recent {
		room, err := parsePairing(link)
		if err != nil || room.code == "" {
			continue
		}
		token := computeToken(room.code)
		id := watchRouteID(token)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		meta := remote.hostsMeta[link]
		ips := mergeLocalIPs(meta.ConnectedIP, meta.LocalIPs, nil)
		port := computePort(meta.ComputePort)
		endpoints := make([]WatchSyncEndpoint, 0, len(ips))
		for _, ip := range ips {
			endpoints = append(endpoints, WatchSyncEndpoint{Host: ip, Port: port})
		}
		name := strings.TrimSpace(meta.HostName)
		if name == "" {
			if len(ips) > 0 {
				name = ips[0]
			} else {
				name = "Mac"
			}
		}
		devices = append(devices, WatchSyncDevice{
			ID:           id,
			Name:         name,
			OS:           normalizeHostOS(meta.OS, meta.HostName),
			Channel:      "",
			Endpoints:    endpoints,
			ComputeToken: token,
			LastUsedAt:   updatedAt - int64(len(devices)),
		})
	}
	return WatchSyncPayload{
		Version:   watchSyncVersion,
		UpdatedAt: updatedAt,
		Devices:   devices,
	}
}

var watchSyncQueue struct {
	mu      sync.Mutex
	pending *WatchSyncPayload
	running bool
}

func (remote *app) syncWatch() {
	if remote.window == nil {
		return
	}
	payload := remote.watchSyncPayload()
	watchSyncQueue.mu.Lock()
	watchSyncQueue.pending = &payload
	if watchSyncQueue.running {
		watchSyncQueue.mu.Unlock()
		return
	}
	watchSyncQueue.running = true
	watchSyncQueue.mu.Unlock()
	go func() {
		for {
			watchSyncQueue.mu.Lock()
			next := watchSyncQueue.pending
			watchSyncQueue.pending = nil
			if next == nil {
				watchSyncQueue.running = false
				watchSyncQueue.mu.Unlock()
				return
			}
			watchSyncQueue.mu.Unlock()
			_ = mygo.Native("remoteinput").Call(context.Background(), "syncWatchDevices", *next, nil)
		}
	}()
}
