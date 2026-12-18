# Mypeless web & phone microphone

`https://mypeless.ybbapp.com` serves both the official Mypeless website + macOS download portal and the pure-LAN phone microphone / Mac remote web app:

- `/` — Official Mypeless product homepage & download portal (`public/index.html`). Legacy mobile bookmarks at `/#<token>` or `/#id=<token>` automatically redirect client-side to `/m#<token>`.
- `/download` (aliases `/download/macos`, `/download/latest`) — Edge-cached macOS `.zip` download proxy synced with the latest GitHub Release (`ybbapp/mypeless`, falling back to legacy `.dmg` when no `.zip` is published), with `?direct=1` and automatic `302` fallback to GitHub Releases.
- `/api/release` — Cached JSON metadata for the latest GitHub Release (`tag`, `version`, `platforms`, legacy `dmg` alias, `checksumsUrl`), falling back to built-in metadata if GitHub API is unavailable.
- `/m` & `/mic` — Pure-LAN WebRTC phone microphone, Mac remote, and desktop preview (`public/mic.html`).

Connect the phone and Mac to the same LAN. Open **Mypeless → 首页 → 局域网手机麦** on your Mac and scan the QR code with the phone camera to connect automatically, or open `/mic` and paste the connection link copied from the Mac app. Grant microphone access when prompted, and add the page to a bookmark or the home screen to reconnect directly next time.

The HTTPS site serves the phone sender and exchanges signaling messages. Audio goes directly from the phone to the Mac over encrypted WebRTC, with no public STUN server, relay, Opus stream or browser playback. Both devices need internet access to start a session and a working local path for the audio. A signaling outage alone does not stop an active recording. Guest networks with client isolation or blocked multicast can prevent connection.

The microphone selector lists inputs exposed by the browser. **外接麦原声模式** disables echo cancellation, noise suppression and automatic gain control where supported. **保持屏幕常亮（防锁屏断麦）** is enabled by default while connected (persisted in `localStorage`, can be turned off manually) and is independent from **闲置自动黑屏省电（OLED 防烧屏）**. iOS may still suspend capture when the phone is locked or the page is in the background; returning to the page retries the wake lock and resumes Web Audio. Tap anywhere on the page, the prompt, or the reconnect button if wake lock or capture needs a user gesture.

## Signaling

The invite URL is `/m#<token>` (for example `https://mypeless.ybbapp.com/m#<32-hex>`), where `<token>` is a 128-bit credential derived by the Mac app (HMAC-SHA256 using a Keychain 256-bit key and hardware UUID, encoded as 32 lowercase hexadecimal characters). Treat the link like a password. The URL fragment is not sent in page requests or `Referer` headers. Legacy `#id=<token>` bookmarks remain silently supported and are normalized to `#<token>` in browser history.

The room is the first 16 bytes of SHA-256 of the **text** of `<token>`, encoded as lowercase hex. Clients connect to `/api/room/<room>/ws?role=sender|receiver` using WSS and offer `Sec-WebSocket-Protocol: mypeless-lan-v1, <token>`. The Worker validates the protocol and derived room using constant-time comparison (`crypto.subtle.timingSafeEqual` with a byte-wise XOR fallback) and forwards only the room routing information; it returns the public protocol, not the token. Do not log upgrade headers. Only offer, answer, ICE candidate, reset and keepalive messages are accepted; binary frames are ignored. PCM never enters the Worker.

To harden against credential stuffing and brute-force scanning, the Worker tracks `401`/`403` authentication failures per client IP (`CF-Connecting-IP`, falling back to `unknown`) in a bounded sliding-window map (up to 2048 IP entries). Exceeding 15 auth failures within 60 seconds returns `429 Too Many Requests` with `Retry-After: 60` and `Cache-Control: no-store`. Valid authenticated connections and legitimate `resume=1` reconnects never increment the failure counter.

A new join sends `ready` once both roles are present. If the direct channel stays connected when signaling drops, clients retry with `resume=1` to avoid interrupting media. A fresh counterpart still waiting for a first handshake receives `ready`. A socket with the same role replaces the old one with close code 4001. The `pcm16` data channel sends 20 ms frames of 16 kHz mono PCM16LE; the `control` channel handles mute, mute-state, and host-info messages.

## Development

Run `npm test` with Node 22 or later. For a full local signaling check, start `npx --yes wrangler dev --local --port 18765`, then run `node test/signaling.js http://127.0.0.1:18765` in a second terminal. Loopback can be used for development; an iPhone needs a trusted HTTPS origin for microphone access. Deploy the matching Worker before using this version with the production domain.
