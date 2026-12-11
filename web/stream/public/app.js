import { FRAME_BYTES } from './pcm.js';
import { pairingCode, roomFor, signalProtocol } from './room.js';
import { allowCandidate, lanSDP } from './lan.js';

const el = id => document.getElementById(id);
const media = navigator.mediaDevices;
const status = text => { el('status').textContent = text; };
let id;
let session;
let wakeLock;
let wakePending = false;

function readCode() {
  const value = new URLSearchParams(location.hash.slice(1)).get('id');
  return pairingCode.test(value ?? '') ? value : null;
}

function showPage() {
  id = readCode();
  el('pair').hidden = Boolean(id);
  el('send').hidden = !id;
}

async function keepAwake() {
  const current = session;
  const wake = el('wake');
  if (!current || document.visibilityState !== 'visible') return;
  current.context?.resume().catch(() => {});
  if (wakeLock?.released) wakeLock = null;
  if (wakeLock || wakePending) return;
  if (!navigator.wakeLock) {
    wake.textContent = '防息屏：浏览器不支持，请保持页面在前台';
    return;
  }
  wakePending = true;
  try {
    const lock = await navigator.wakeLock.request('screen');
    if (session !== current || document.visibilityState !== 'visible') {
      await lock.release();
      return;
    }
    wakeLock = lock;
    wake.textContent = '防息屏：已启用';
    lock.addEventListener('release', () => {
      if (wakeLock !== lock) return;
      wakeLock = null;
      wake.textContent = '防息屏：已暂停，回到前台会重试';
    });
  } catch {
    if (session === current) wake.textContent = '防息屏：暂不可用，请保持页面在前台';
  } finally {
    wakePending = false;
    if (session && session !== current) void keepAwake();
  }
}

async function listMics() {
  const select = el('device');
  const previous = select.value;
  const devices = (await media.enumerateDevices()).filter(device => device.kind === 'audioinput' && device.deviceId && device.deviceId !== 'default');
  select.replaceChildren(new Option('系统默认', ''), ...devices.map((device, index) => new Option(device.label || `麦克风 ${index + 1}`, device.deviceId)));
  if (devices.some(device => device.deviceId === previous)) select.value = previous;
}

async function changeMic(current, prepare) {
  const version = ++current.micVersion;
  const device = el('device').value;
  const processed = !el('raw').checked;
  const stream = await media.getUserMedia({ audio: {
    ...(device ? { deviceId: { exact: device } } : {}),
    echoCancellation: processed, noiseSuppression: processed, autoGainControl: processed,
  } });
  try {
    if (session === current && prepare) await prepare();
  } catch (error) {
    stream.getTracks().forEach(track => track.stop());
    throw error;
  }
  if (session !== current || current.micVersion !== version) {
    stream.getTracks().forEach(track => track.stop());
    return;
  }
  const source = current.context.createMediaStreamSource(stream);
  current.source?.disconnect();
  current.stream?.getTracks().forEach(track => track.stop());
  current.source = source;
  current.stream = stream;
  source.connect(current.encoder);
  const [track] = stream.getAudioTracks();
  track.enabled = !current.muted;
  track.onended = () => {
    if (session === current && current.stream === stream) status('麦克风已断开，请更换来源或点「重连」');
  };
  void listMics().catch(() => {});
}

function signal(current, message) {
  if (current.ws?.readyState === WebSocket.OPEN) current.ws.send(JSON.stringify(message));
}

function setMuted(current, muted) {
  current.muted = muted;
  for (const track of current.stream?.getAudioTracks() ?? []) track.enabled = !muted;
  current.encoder.port.postMessage({ enabled: !muted });
  el('mute').textContent = muted ? '取消静音' : '静音';
  if (current.peer?.control.readyState === 'open') current.peer.control.send(JSON.stringify({ type: 'mute-state', muted }));
}

function closePeer(current) {
  const peer = current.peer;
  current.peer = null;
  clearTimeout(peer?.timer);
  peer?.pc.close();
}

function healthy(current) {
  return current.peer?.pcm.readyState === 'open' && current.peer.pc.connectionState === 'connected';
}

function retryPeer(current, peer, delay) {
  clearTimeout(peer.timer);
  peer.timer = setTimeout(() => {
    if (session !== current || current.peer !== peer || healthy(current)) return;
    closePeer(current);
    if (current.ws) current.ws.close();
    status('正在重试局域网连接，请确认两台设备在同一网络');
  }, delay);
}

async function startPeer(current) {
  closePeer(current);
  const pc = new RTCPeerConnection({ iceServers: [] });
  const pcm = pc.createDataChannel('pcm16', { ordered: false, maxRetransmits: 0 });
  const control = pc.createDataChannel('control');
  const peer = current.peer = { pc, pcm, control, pending: [], timer: null };
  status('正在建立局域网直连…');
  retryPeer(current, peer, 12000);
  pc.onicecandidate = ({ candidate }) => {
    if (current.peer === peer && allowCandidate(candidate?.candidate, true)) {
      signal(current, { type: 'candidate', candidate: candidate.toJSON() });
    }
  };
  pc.onconnectionstatechange = () => {
    if (current.peer !== peer) return;
    if (pc.connectionState === 'failed' || pc.connectionState === 'disconnected') {
      status('局域网连接已中断，正在重试…');
      retryPeer(current, peer, 4000);
    }
    if (healthy(current)) status('已连接 · 正在发送手机麦克风');
  };
  pcm.onopen = () => { if (current.peer === peer) status('已连接 · 正在发送手机麦克风'); };
  pcm.onclose = () => { if (current.peer === peer) retryPeer(current, peer, 1000); };
  control.onopen = () => { if (current.peer === peer) setMuted(current, current.muted); };
  control.onmessage = ({ data }) => {
    if (current.peer !== peer) return;
    try {
      const message = JSON.parse(data);
      if (message.type === 'mute' && typeof message.muted === 'boolean') setMuted(current, message.muted);
    } catch { /* Ignore malformed control messages. */ }
  };
  await pc.setLocalDescription(await pc.createOffer());
  if (current.peer === peer) signal(current, { type: 'offer', sdp: lanSDP(pc.localDescription.sdp, true) });
}

async function onSignal(current, message) {
  if (message.type === 'ready') return startPeer(current);
  if (message.type === 'control' && message.action === 'reset' || message.type === 'left' && !healthy(current)) {
    closePeer(current);
    status('等待 Mac 打开手机麦克风…');
    return;
  }
  const peer = current.peer;
  if (!peer) return;
  if (message.type === 'answer' && peer.pc.signalingState === 'have-local-offer') {
    await peer.pc.setRemoteDescription({ type: 'answer', sdp: lanSDP(message.sdp) });
    for (const candidate of peer.pending.splice(0)) await peer.pc.addIceCandidate(candidate).catch(() => {});
  } else if (message.type === 'candidate' && allowCandidate(message.candidate?.candidate)) {
    if (peer.pc.remoteDescription) await peer.pc.addIceCandidate(message.candidate).catch(() => {});
    else if (peer.pending.length < 256) peer.pending.push(message.candidate);
  }
}

function openSocket(current) {
  if (session !== current || current.ws) return;
  const resume = healthy(current);
  if (!resume) closePeer(current);
  const url = new URL(`/api/room/${current.room}/ws?role=sender`, location.href);
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  if (resume) url.searchParams.set('resume', '1');
  const ws = current.ws = new WebSocket(url, [signalProtocol, current.id]);
  const openTimeout = setTimeout(() => ws.close(), 10000);
  let keepalive;
  let lastSignal;
  ws.onopen = () => {
    clearTimeout(openTimeout);
    if (session !== current) { ws.close(); return; }
    current.retry = 1000;
    lastSignal = Date.now();
    keepalive = setInterval(() => {
      if (Date.now() - lastSignal > 45000) ws.close();
      else signal(current, { type: 'keepalive' });
    }, 15000);
    if (!resume) status('等待 Mac 打开手机麦克风…');
  };
  let messages = Promise.resolve();
  ws.onmessage = ({ data }) => {
    lastSignal = Date.now();
    messages = messages.then(() => {
      if (session === current && current.ws === ws) return onSignal(current, JSON.parse(data));
    }).catch(() => {});
  };
  ws.onclose = ({ code }) => {
    clearTimeout(openTimeout);
    clearInterval(keepalive);
    if (session !== current || current.ws !== ws) return;
    current.ws = null;
    if (code === 4001) {
      stop();
      status('另一个页面已连接。点「重连」可切回本页。');
      return;
    }
    if (!healthy(current)) status('信令已断开，正在重连…');
    current.timer = setTimeout(() => openSocket(current), current.retry);
    current.retry = Math.min(2 * current.retry, 10000);
  };
}

function stop(reset = false) {
  const current = session;
  session = null;
  if (current) {
    if (reset) signal(current, { type: 'control', action: 'reset' });
    clearTimeout(current.timer);
    current.ws?.close();
    closePeer(current);
    current.stream?.getTracks().forEach(track => track.stop());
    current.context?.close().catch(() => {});
  }
  const lock = wakeLock;
  wakeLock = null;
  lock?.release().catch(() => {});
  el('wake').textContent = '防息屏：未启用';
  el('mute').hidden = el('disconnect').hidden = true;
}

async function start() {
  if (!id) return;
  stop(true);
  const current = session = { id, micVersion: 0, muted: false, retry: 1000 };
  el('connect').disabled = true;
  el('disconnect').hidden = false;
  status('正在打开麦克风…');
  try {
    const AudioContextClass = window.AudioContext || window.webkitAudioContext;
    current.context = new AudioContextClass();
    void keepAwake();
    await changeMic(current, async () => {
      await current.context.audioWorklet.addModule('/pcm-worklet.js');
      if (session !== current) return;
      current.encoder = new AudioWorkletNode(current.context, 'pcm16');
      current.encoder.port.onmessage = ({ data }) => {
        const pcm = current.peer?.pcm;
        if (session === current && !current.muted && pcm?.readyState === 'open' && pcm.bufferedAmount < FRAME_BYTES * 8) pcm.send(data);
      };
      const silent = current.context.createGain();
      silent.gain.value = 0;
      current.encoder.connect(silent).connect(current.context.destination);
    });
    if (session !== current) return;
    current.room = await roomFor(current.id);
    if (session !== current) return;
    el('mute').hidden = false;
    setMuted(current, false);
    openSocket(current);
  } catch {
    if (session !== current) return;
    stop();
    status('无法打开麦克风，请检查浏览器权限或更换麦克风来源。');
  } finally {
    el('connect').disabled = false;
  }
}

el('pair').addEventListener('submit', event => {
  event.preventDefault();
  const value = el('code').value.trim().toLowerCase();
  if (!pairingCode.test(value)) return;
  history.replaceState(null, '', `#id=${value}`);
  showPage();
});
el('connect').addEventListener('click', start);
el('disconnect').addEventListener('click', () => { stop(true); status('已断开'); });
el('mute').addEventListener('click', () => { if (session) setMuted(session, !session.muted); });
for (const name of ['device', 'raw']) el(name).addEventListener('change', () => {
  const current = session;
  if (current?.encoder && !el('connect').disabled) {
    changeMic(current).catch(() => { if (session === current) status('无法切换麦克风，保留当前来源'); });
  }
});
media?.addEventListener('devicechange', () => listMics().catch(() => {}));
if (media) void listMics().catch(() => {});
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState !== 'visible') return;
  void keepAwake();
  if (session?.room && !session.ws) openSocket(session);
});
window.addEventListener('hashchange', () => { stop(true); showPage(); });
window.addEventListener('pagehide', () => stop(true));
showPage();
