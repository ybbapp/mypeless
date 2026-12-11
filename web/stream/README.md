# Mypeless phone microphone

Connect the phone and Mac to the same LAN. Scan the QR code in the Mac app, or open `/mic` and enter its fixed pairing code. Tap **重连** (Reconnect) and grant microphone access. Save the paired page to a bookmark or the home screen. The Mac must reuse the same pairing code after restart; if you change the code, remove the old bookmark and pair again.

The HTTPS site serves the phone sender and exchanges signaling messages. Audio goes directly from the phone to the Mac over encrypted WebRTC, with no public STUN server, relay, Opus stream or browser playback. Both devices need internet access to start a session and a working local path for the audio. A signaling outage alone does not stop an active recording. Guest networks with client isolation or blocked multicast can prevent pairing.

The microphone selector lists inputs exposed by the browser. **外接麦原声模式** disables echo cancellation, noise suppression and automatic gain control where supported. The page requests a screen wake lock while active. iOS may still suspend capture when the phone is locked or the page is in the background; returning to the page retries the wake lock and resumes Web Audio. Tap Reconnect if capture stays paused.

## Signaling

The invite is `/m#id=<code>`, where the code is a random 128-bit value represented in 32 lowercase hexadecimal characters. Treat it like a password. The fragment is not sent in page requests or Referer headers. The room is the first 16 bytes of SHA-256 of the **text** of the code, encoded as lowercase hex.

Clients connect to `/api/room/<room>/ws?role=sender|receiver` using WSS and offer `Sec-WebSocket-Protocol: mypeless-lan-v1, <code>`. The Worker validates the header and forwards only the room routing information; it returns the public protocol, not the code. Do not log upgrade headers. Only offer, answer, ICE candidate, reset and keepalive messages are accepted; binary frames are ignored. PCM never enters the Worker.

A new join sends `ready` once both roles are present. If the direct channel stays connected when signaling drops, clients retry with `resume=1` to avoid interrupting media. A fresh counterpart still waiting for a first handshake receives `ready`. A socket with the same role replaces the old one with close code 4001. The `pcm16` data channel sends 20 ms frames of 16 kHz mono PCM16LE; the `control` channel handles mute and mute-state messages.

## Development

Run `npm test` with Node 22 or later. For a full local signaling check, start `npx --yes wrangler dev --local --port 18765`, then run `node test/signaling.js http://127.0.0.1:18765` in a second terminal. Loopback can be used for development; an iPhone needs a trusted HTTPS origin for microphone access. Deploy the matching Worker before using this version with the production domain.
