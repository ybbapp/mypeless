// Package screenudp implements the opt-in raw-UDP screen transport experiment.
//
// Packetize emits MTU-bounded datagrams with systematic Reed-Solomon parity. A
// receiver can deliver a frame as soon as any DataShards arrive. Config.Key
// enables per-packet AES-GCM authentication and encryption. The package has no
// network socket or WebRTC dependency so callers can keep signaling and the
// default WebRTC path unchanged.
package screenudp
