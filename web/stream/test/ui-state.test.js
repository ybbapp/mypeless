import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import worker from '../worker.js';
import {
  DEFAULT_HOME_TITLE,
  DEFAULT_PAGE_TITLE,
  DEFAULT_THEME,
  FULLSCREEN_TIP_DEFAULT,
  FULLSCREEN_TIP_STANDALONE,
  MAX_SAVED_HOSTS,
  METER_BARS,
  OLED_IDLE_MS,
  OLED_PREF_KEY,
  OLED_SHIFT_COLS,
  OLED_SHIFT_INTERVAL_MS,
  OLED_SHIFT_MAX_X,
  OLED_SHIFT_MAX_Y,
  OLED_SHIFT_ROWS,
  SAVED_HOSTS_KEY,
  THEME_COLOR_BLACKOUT,
  THEME_COLOR_DARK,
  THEME_COLOR_LIGHT,
  THEME_PREF_KEY,
  VOICE_GUIDE_DURATION_MS,
  VOICE_GUIDE_KEY,
  VOICE_GUIDE_NUDGE_DURATION_MS,
  WAKE_DISABLED_NOTICE,
  WAKE_PREF_KEY,
  WAKE_RETRY_DELAYS_MS,
  WAKE_STABLE_HOLD_MS,
  activeBarCount,
  buildSwitchHostMessage,
  canEnterBlackout,
  compareSemver,
  computePixelShift,
  createBlackoutFullscreenController,
  createKeyRepeater,
  createVoiceGuideController,
  createWakeLockController,
  KEY_REPEAT_INITIAL_DELAY_MS,
  KEY_REPEAT_STAGE1_INTERVAL_MS,
  KEY_REPEAT_STAGE2_INTERVAL_MS,
  KEY_REPEAT_STAGE3_INTERVAL_MS,
  keyRepeatIntervalMs,
  decideWakeReleaseRetry,
  deriveBlackoutState,
  deriveHostCompatNotice,
  deriveThemeToggleMeta,
  deriveViewModel,
  deriveWebUpdateBanner,
  exitFullscreenSafe,
  extractDeviceName,
  extractHostScreen,
  extractHostVersionInfo,
  extractSelectedRemoteLanIP,
  formatHomeScreenTitle,
  formatHostInfo,
  formatPageTitle,
  formatWebVersion,
  frameLevel,
  fullscreenTipText,
  getActiveClusterHost,
  getFullscreenElement,
  getVoiceCopy,
  hasWebUpdate,
  isFullscreenActive,
  isFullscreenSupported,
  isMixedContentTarget,
  isNonAutoReconnectPhase,
  isStandaloneDisplayMode,
  normalizeTheme,
  parseClusterStateMessage,
  parseClusterSwitchMessage,
  parseHealthPayload,
  parsePairingInput,
  parseSemver,
  parseWebVersion,
  probeSavedHost,
  probeSavedHosts,
  readAutoBlackoutPref,
  readKeepAwakePref,
  readSavedHosts,
  readThemePref,
  readVoiceGuideState,
  removeSavedHost,
  renderConnectedHost,
  requestFullscreenSafe,
  resolveConnectedHostIP,
  sanitizeLanIP,
  shouldShowClusterBar,
  smoothLevel,
  sortSavedHostsWithProbe,
  themeColorForState,
  toggleTheme,
  upsertSavedHost,
  writeAutoBlackoutPref,
  writeKeepAwakePref,
  writeThemePref,
  writeVoiceGuideState,
} from '../public/ui-state.js';

test('host-info formats the hostname and the first valid LAN IPv4 address', () => {
  assert.equal(formatHostInfo({
    type: 'host-info', hostName: ' 小明的 Mac.local ', localIPs: ['8.8.8.8', '192.168.1.10', '10.1.2.3'],
  }), '已连接电脑：小明的 Mac.local · 192.168.1.10');
  assert.equal(formatHostInfo({ type: 'host-info', hostName: 'elm.local', localIPs: [] }), '已连接电脑：elm.local');
  for (const ip of ['10.1.2.3', '172.16.0.1', '172.31.0.1', '169.254.1.2']) {
    assert.equal(formatHostInfo({ type: 'host-info', hostName: '', localIPs: [ip] }), `已连接电脑：${ip}`);
  }
});

test('host-info ignores invalid strings, markup, non-LAN IPs and unrelated messages', () => {
  const localIPs = [null, 123, '127.0.0.1', '8.8.8.8', '100.64.0.1', '10.0.0.256', '010.0.0.1',
    '10.0.0.1\n', '::1', 'fd00::1', '192.168.1.10<img>'];
  for (const hostName of [null, {}, '<img src=x onerror=alert(1)>', 'elm\u202elocal', 'a'.repeat(254)]) {
    assert.equal(formatHostInfo({ type: 'host-info', hostName, localIPs }), '');
  }
  assert.equal(formatHostInfo({ type: 'host-info', localIPs: '192.168.1.10' }), '');
  assert.equal(formatHostInfo({ type: 'mute', hostName: 'elm.local' }), '');
  assert.equal(formatHostInfo(null), '');
});

test('host-info prioritizes connectedIP over getStats remoteCandidate.address over localIPs[0] and ignores mDNS/non-LAN', () => {
  // 1. Mac-reported connectedIP wins over both Web getStats remoteIP and localIPs[0].
  assert.equal(
    formatHostInfo(
      {
        type: 'host-info',
        hostName: 'studio.local',
        localIPs: ['10.99.0.1', '192.168.1.10'],
        connectedIP: '192.168.1.55',
      },
      { remoteIP: '192.168.1.88' },
    ),
    '已连接电脑：studio.local · 192.168.1.55',
  );

  // 2. When connectedIP is absent or invalid, Web getStats remoteCandidate.address wins over localIPs[0].
  assert.equal(
    formatHostInfo(
      {
        type: 'host-info',
        hostName: 'studio.local',
        localIPs: ['10.99.0.1', '192.168.1.10'],
        connectedIP: '8.8.8.8',
      },
      { remoteIP: '192.168.1.88' },
    ),
    '已连接电脑：studio.local · 192.168.1.88',
  );

  // 3. When both connectedIP and remoteIP are missing/invalid (e.g. mDNS), falls back to first valid LAN IP or hostname-only.
  assert.equal(
    formatHostInfo(
      {
        type: 'host-info',
        hostName: 'studio.local',
        localIPs: ['100.64.0.1', '192.168.1.10'],
      },
      { remoteIP: 'abcd-1234.local' },
    ),
    '已连接电脑：studio.local · 192.168.1.10',
  );
  assert.equal(
    formatHostInfo(
      {
        type: 'host-info',
        hostName: 'studio.local',
        localIPs: ['8.8.8.8'],
        connectedIP: '127.0.0.1',
      },
      { remoteIP: 'uuid.local' },
    ),
    '已连接电脑：studio.local',
  );

  // 4. extractSelectedRemoteLanIP reads selectedCandidatePair -> remoteCandidate.address (and legacy .ip), rejecting mDNS/non-LAN.
  const reportByTransport = new Map([
    ['t1', { id: 't1', type: 'transport', selectedCandidatePairId: 'pair-2' }],
    ['pair-1', { id: 'pair-1', type: 'candidate-pair', state: 'succeeded', nominated: true, remoteCandidateId: 'rc-1' }],
    ['pair-2', { id: 'pair-2', type: 'candidate-pair', state: 'succeeded', nominated: true, remoteCandidateId: 'rc-2' }],
    ['rc-1', { id: 'rc-1', type: 'remote-candidate', address: '10.0.0.5' }],
    ['rc-2', { id: 'rc-2', type: 'remote-candidate', address: '192.168.50.12' }],
  ]);
  assert.equal(extractSelectedRemoteLanIP(reportByTransport), '192.168.50.12');

  const reportByNominatedFallback = [
    { id: 'pair-1', type: 'candidate-pair', state: 'succeeded', nominated: true, remoteCandidateId: 'rc-legacy' },
    { id: 'rc-legacy', type: 'remote-candidate', ip: '172.16.8.9' },
  ];
  assert.equal(extractSelectedRemoteLanIP(reportByNominatedFallback), '172.16.8.9');

  const reportMdns = [
    { id: 't1', type: 'transport', selectedCandidatePairId: 'pair-1' },
    { id: 'pair-1', type: 'candidate-pair', state: 'succeeded', remoteCandidateId: 'rc-mdns' },
    { id: 'rc-mdns', type: 'remote-candidate', address: '12345678-abcd.local' },
  ];
  assert.equal(extractSelectedRemoteLanIP(reportMdns), '');

  assert.equal(sanitizeLanIP('192.168.1.20'), '192.168.1.20');
  assert.equal(sanitizeLanIP('127.0.0.1'), '');
  assert.equal(sanitizeLanIP('abc.local'), '');
  assert.equal(
    resolveConnectedHostIP({ type: 'host-info', localIPs: ['10.0.0.1'], connectedIP: '192.168.2.9' }),
    '192.168.2.9',
  );
  assert.equal(
    extractDeviceName({ type: 'host-info', hostName: '', localIPs: ['10.0.0.1'], connectedIP: '192.168.2.9' }),
    '192.168.2.9',
  );

  // 5. Live route update refreshes both status card and OLED host text.
  const statusCard = Object.seal({ textContent: '', hidden: true });
  const oledHint = Object.seal({ textContent: '', hidden: true });
  renderConnectedHost(
    'connected',
    formatHostInfo({ type: 'host-info', hostName: 'elm.local', localIPs: ['10.0.0.1'], connectedIP: '192.168.1.40' }),
    statusCard,
    oledHint,
  );
  assert.equal(statusCard.textContent, '已连接电脑：elm.local · 192.168.1.40');
  assert.equal(oledHint.textContent, '已连接电脑：elm.local · 192.168.1.40');
  renderConnectedHost(
    'connected',
    formatHostInfo({ type: 'host-info', hostName: 'elm.local', localIPs: ['10.0.0.1'], connectedIP: '192.168.1.77' }),
    statusCard,
    oledHint,
  );
  assert.equal(statusCard.textContent, '已连接电脑：elm.local · 192.168.1.77');
  assert.equal(oledHint.textContent, '已连接电脑：elm.local · 192.168.1.77');
});

test('deriveViewModel supports access-pending, access-denied, access-kicked, and room-busy terminal phases', () => {
  for (const phase of ['access-pending', 'access-denied', 'access-kicked', 'room-busy']) {
    assert.equal(isNonAutoReconnectPhase(phase), true, `phase=${phase} must stop auto-reconnect`);
    const vm = deriveViewModel({ phase, hasConnectedOnce: true });
    assert.equal(vm.showPrimaryAction, true, `phase=${phase} must allow manual reconnect`);
    assert.equal(vm.primaryDisabled, false);
    assert.equal(vm.primaryLabel, '重新连接');
    assert.equal(vm.showLiveControls, false);
    assert.equal(vm.showBlackoutButton, false);
    assert.equal(canEnterBlackout({ phase }), false, `phase=${phase} must block OLED blackout`);
  }
  assert.equal(isNonAutoReconnectPhase('connected'), false);
  assert.equal(isNonAutoReconnectPhase('waiting'), false);
  assert.equal(isNonAutoReconnectPhase('disconnected'), false);
});

test('status card and OLED show host info as text only while connected', () => {
  const statusCard = Object.seal({ textContent: '', hidden: true });
  const oledHint = Object.seal({ textContent: '', hidden: true });
  const text = formatHostInfo({ type: 'host-info', hostName: 'elm.local', localIPs: ['192.168.1.10'] });
  renderConnectedHost('connected', text, statusCard, oledHint);
  for (const target of [statusCard, oledHint]) {
    assert.deepEqual(target, { textContent: '已连接电脑：elm.local · 192.168.1.10', hidden: false });
  }
  for (const [phase, hostText] of [['waiting', text], ['disconnected', text], ['connected', undefined]]) {
    renderConnectedHost(phase, hostText, statusCard, oledHint);
    for (const target of [statusCard, oledHint]) assert.deepEqual(target, { textContent: '', hidden: true });
  }
});

test('parsePairingInput accepts clean #<hex> fragments, full /m#<hex> URLs, and legacy #id=<hex> bookmarks', () => {
  const code = '0123456789abcdef0123456789abcdef';
  assert.equal(parsePairingInput(`#${code}`), code);
  assert.equal(parsePairingInput(`  #${code.toUpperCase()}  `), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code}`), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code.toUpperCase()}`), code);
  assert.equal(parsePairingInput(`/m#${code}`), code);
  assert.equal(parsePairingInput(`#id=${code}`), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#id=${code.toUpperCase()}`), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#id=${code}&lan=192.168.50.50,192.168.50.81&p=19421`), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code}&lan=192.168.50.50&p=19421`), code);
  assert.equal(parsePairingInput(`#${code.toUpperCase()}&lan=10.0.0.2&p=19421`), code);
  assert.equal(parsePairingInput(`mypeless-remote://pair#id=${code}&lan=192.168.50.50&p=19421`), code);
  assert.equal(parsePairingInput(`mypeless-remote://pair#${code}&lan=192.168.50.50&p=19421`), code);
  assert.equal(parsePairingInput(code), code);
  assert.equal(parsePairingInput(`  ${code.toUpperCase()}  `), code);
  assert.equal(parsePairingInput('not-a-code'), null);
  assert.equal(parsePairingInput('#not-a-code'), null);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code}extra`), null);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code}extra&lan=192.168.50.50&p=19421`), null);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#id=${code}extra&lan=192.168.50.50&p=19421`), null);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#${code.slice(0, 31)}`), null);
  assert.equal(parsePairingInput('#id=invalid'), null);
  assert.equal(parsePairingInput(code.slice(0, 31)), null);
  assert.equal(parsePairingInput(''), null);
  assert.equal(parsePairingInput(null), null);
});

test('frameLevel and meter smoothing map silence, speech, and peaks cleanly', () => {
  const silent = new Int16Array(320);
  assert.equal(frameLevel(silent.buffer), 0);
  assert.equal(activeBarCount(0), 0);

  const speech = new Int16Array(320);
  for (let i = 0; i < speech.length; i++) speech[i] = Math.round(Math.sin(i / 5) * 4000);
  const speechLevel = frameLevel(speech.buffer);
  assert.ok(speechLevel > 0.3 && speechLevel < 0.9, `expected mid speech level, got ${speechLevel}`);
  const bars = activeBarCount(speechLevel, METER_BARS);
  assert.ok(bars >= 6 && bars <= 18, `expected mid bar count, got ${bars}`);

  const peak = new Int16Array(320).fill(32767);
  assert.equal(frameLevel(peak.buffer), 1);
  assert.equal(activeBarCount(1, METER_BARS), METER_BARS);

  const rising = smoothLevel(0, 1);
  const falling = smoothLevel(1, 0);
  assert.ok(rising > 0.5, 'attack should respond quickly');
  assert.ok(falling > 0.5 && falling < 1, 'release should decay smoothly');
  assert.equal(smoothLevel(0.01, 0), 0);
});

test('deriveViewModel enforces clear button labels across every connection state', () => {
  const initial = deriveViewModel({ phase: 'idle', hasConnectedOnce: false });
  assert.equal(initial.primaryLabel, '连接麦克风');
  assert.equal(initial.primaryDisabled, false);
  assert.equal(initial.showLiveControls, false);

  const connecting = deriveViewModel({ phase: 'connecting', hasConnectedOnce: false });
  assert.equal(connecting.primaryLabel, '正在连接…');
  assert.equal(connecting.primaryDisabled, true);
  assert.equal(connecting.showDisconnect, true);

  const waiting = deriveViewModel({ phase: 'waiting', muted: false, hasConnectedOnce: true });
  assert.equal(waiting.statusLabel, '等待电脑开启');
  assert.equal(waiting.showPrimaryAction, false);
  assert.equal(waiting.showLiveControls, true);
  assert.equal(waiting.muteLabel, '暂停静音');

  const live = deriveViewModel({ phase: 'connected', muted: false, hasConnectedOnce: true });
  assert.equal(live.statusLabel, '已连接，正在收音');
  assert.equal(live.tone, 'live');
  assert.equal(live.muteLabel, '暂停静音');
  assert.equal(live.showResumeBanner, false);

  const muted = deriveViewModel({ phase: 'connected', muted: true, hasConnectedOnce: true });
  assert.equal(muted.statusLabel, '已静音');
  assert.equal(muted.tone, 'muted');
  assert.equal(muted.muteLabel, '恢复收音');

  const suspendedAudio = deriveViewModel({ phase: 'connected', needsAudioGesture: true });
  assert.equal(suspendedAudio.showResumeBanner, true);
  assert.equal(suspendedAudio.resumeBannerLabel, '轻点一下，开启麦克风并激活屏幕常亮');

  const gestureOnly = deriveViewModel({ phase: 'gesture', hasConnectedOnce: false });
  assert.equal(gestureOnly.primaryLabel, '轻点一下，开启麦克风并激活屏幕常亮');
  assert.equal(gestureOnly.primaryVariant, 'attention');

  const disconnectedBeforeConnect = deriveViewModel({ phase: 'disconnected', hasConnectedOnce: false });
  assert.equal(disconnectedBeforeConnect.primaryLabel, '连接麦克风');

  const disconnectedAfterConnect = deriveViewModel({ phase: 'disconnected', hasConnectedOnce: true });
  assert.equal(disconnectedAfterConnect.primaryLabel, '重新连接');

  const replaced = deriveViewModel({ phase: 'replaced', hasConnectedOnce: true });
  assert.equal(replaced.statusLabel, '已断开');
  assert.equal(replaced.primaryLabel, '切回本页连接');
  assert.equal(replaced.showLiveControls, false);
  assert.equal(replaced.showBlackoutButton, false);

  assert.equal(live.showBlackoutButton, true);
  assert.equal(muted.showBlackoutButton, true);
  assert.equal(waiting.showBlackoutButton, false);
  assert.equal(suspendedAudio.showBlackoutButton, false);
});

test('OLED blackout eligibility only allows connected/muted foreground states without gesture or error blockers', () => {
  assert.equal(OLED_IDLE_MS, 30_000);
  assert.ok(OLED_SHIFT_INTERVAL_MS >= 45_000 && OLED_SHIFT_INTERVAL_MS <= 60_000);

  const live = deriveBlackoutState({ phase: 'connected', muted: false, hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(live.eligible, true);
  assert.equal(live.shouldAutoArm, true);
  assert.equal(live.showManualButton, true);
  assert.equal(live.shouldExit, false);
  assert.equal(live.tone, 'live');
  assert.equal(live.statusText, '正在收音 · 局域网直连');
  assert.equal(live.wakeHintText, '轻点任意位置唤醒');

  const mutedConnected = deriveBlackoutState({ phase: 'connected', muted: true, hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(mutedConnected.eligible, true);
  assert.equal(mutedConnected.shouldAutoArm, true);
  assert.equal(mutedConnected.tone, 'muted');
  assert.equal(mutedConnected.statusText, '已静音');

  const mutedPhase = deriveBlackoutState({ phase: 'muted', hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(mutedPhase.eligible, true);
  assert.equal(mutedPhase.tone, 'muted');
  assert.equal(mutedPhase.statusText, '已静音');

  const manualOnly = deriveBlackoutState({ phase: 'connected', autoEnabled: false, active: true });
  assert.equal(manualOnly.eligible, true);
  assert.equal(manualOnly.shouldAutoArm, false);
  assert.equal(manualOnly.shouldStayActive, true);
  assert.equal(manualOnly.shouldExit, false);
  assert.equal(manualOnly.showManualButton, true);

  // Active streaming captions pause 30s auto-blackout while lit, but never wake an active OLED blackout.
  const captionLit = deriveBlackoutState({
    phase: 'connected',
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    active: false,
    captionActive: true,
  });
  assert.equal(captionLit.eligible, true);
  assert.equal(captionLit.shouldAutoArm, false);
  assert.equal(captionLit.showManualButton, true);
  assert.equal(captionLit.shouldExit, false);

  const captionWhileBlackout = deriveBlackoutState({
    phase: 'connected',
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    active: true,
    captionActive: true,
  });
  assert.equal(captionWhileBlackout.eligible, true);
  assert.equal(captionWhileBlackout.shouldStayActive, true);
  assert.equal(captionWhileBlackout.shouldExit, false);

  for (const blockedPhase of ['idle', 'connecting', 'waiting', 'gesture', 'disconnected', 'replaced', 'error']) {
    assert.equal(canEnterBlackout({ phase: blockedPhase }), false, `phase=${blockedPhase} should block blackout`);
    const activeState = deriveBlackoutState({ phase: blockedPhase, active: true });
    assert.equal(activeState.eligible, false, `phase=${blockedPhase}`);
    assert.equal(activeState.shouldExit, true, `phase=${blockedPhase} should auto-exit active blackout`);
  }

  for (const blocker of [
    { needsGesture: true },
    { needsAudioGesture: true },
    { needsWakeGesture: true },
    { contextSuspended: true },
    { micEnded: true },
    { hasError: true },
    { hasPairId: false },
    { visible: false },
  ]) {
    const label = JSON.stringify(blocker);
    assert.equal(canEnterBlackout({ phase: 'connected', ...blocker }), false, `${label} should block blackout`);
    const activeState = deriveBlackoutState({ phase: 'connected', active: true, ...blocker });
    assert.equal(activeState.shouldExit, true, `${label} should auto-exit active blackout`);
    assert.equal(activeState.shouldAutoArm, false, `${label} should not arm auto blackout`);
  }
});

test('auto-blackout preference defaults to enabled and survives storage errors safely', () => {
  const store = new Map();
  const fakeStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };
  assert.equal(readAutoBlackoutPref(fakeStorage), true);
  assert.equal(writeAutoBlackoutPref(fakeStorage, false), true);
  assert.equal(store.get(OLED_PREF_KEY), '0');
  assert.equal(readAutoBlackoutPref(fakeStorage), false);
  assert.equal(writeAutoBlackoutPref(fakeStorage, true), true);
  assert.equal(readAutoBlackoutPref(fakeStorage), true);

  const throwingStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.equal(readAutoBlackoutPref(throwingStorage), true);
  assert.equal(readAutoBlackoutPref(null), true);
  assert.equal(writeAutoBlackoutPref(throwingStorage, false), false);
});

test('keep-awake preference defaults to enabled, uses its own key, and survives storage errors safely', () => {
  assert.equal(WAKE_PREF_KEY, 'mypeless.keepAwake');
  assert.notEqual(WAKE_PREF_KEY, OLED_PREF_KEY);

  const store = new Map();
  const fakeStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };
  assert.equal(readKeepAwakePref(fakeStorage), true);
  assert.equal(writeKeepAwakePref(fakeStorage, false), true);
  assert.equal(store.get(WAKE_PREF_KEY), '0');
  assert.equal(readKeepAwakePref(fakeStorage), false);
  // Disabling keep-awake does not touch OLED auto-blackout preference.
  assert.equal(readAutoBlackoutPref(fakeStorage), true);

  assert.equal(writeKeepAwakePref(fakeStorage, true), true);
  assert.equal(store.get(WAKE_PREF_KEY), '1');
  assert.equal(readKeepAwakePref(fakeStorage), true);

  store.set(WAKE_PREF_KEY, 'false');
  assert.equal(readKeepAwakePref(fakeStorage), false);
  store.set(WAKE_PREF_KEY, 'true');
  assert.equal(readKeepAwakePref(fakeStorage), true);
  store.set(WAKE_PREF_KEY, 'unexpected');
  assert.equal(readKeepAwakePref(fakeStorage), true);

  const throwingStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.equal(readKeepAwakePref(throwingStorage), true);
  assert.equal(readKeepAwakePref(null), true);
  assert.equal(writeKeepAwakePref(throwingStorage, false), false);
});

test('deriveViewModel handles keepAwakeEnabled, wakeStatus labels, retry affordance, and decouples from OLED blackout', () => {
  const wakeActive = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: true,
    wakeStatus: 'active',
  });
  assert.equal(wakeActive.wakeStatus, 'active');
  assert.equal(wakeActive.wakeLabel, '屏幕常亮已开启');
  assert.equal(wakeActive.showWakeDisabledNotice, false);
  assert.equal(wakeActive.showWakeRetryButton, false);
  assert.equal(wakeActive.showResumeBanner, false);
  assert.equal(wakeActive.showBlackoutButton, true);

  const wakeGesture = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: true,
    needsWakeGesture: true,
    wakeStatus: 'needs-gesture',
  });
  assert.equal(wakeGesture.wakeStatus, 'needs-gesture');
  assert.equal(wakeGesture.wakeLabel, '需轻点激活');
  assert.equal(wakeGesture.showWakeRetryButton, true);
  assert.equal(wakeGesture.wakeRetryLabel, '轻点激活屏幕常亮');
  assert.equal(wakeGesture.showResumeBanner, true);
  assert.equal(wakeGesture.resumeBannerLabel, '轻点一下，激活屏幕常亮（防锁屏断麦）');

  const wakeUnavailable = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: true,
    needsWakeGesture: false,
    wakeStatus: 'unavailable',
  });
  assert.equal(wakeUnavailable.wakeStatus, 'unavailable');
  assert.equal(wakeUnavailable.wakeLabel, '常亮未生效，可轻点重试');
  assert.equal(wakeUnavailable.showWakeRetryButton, true);
  assert.equal(wakeUnavailable.wakeRetryLabel, '重新尝试开启屏幕常亮');
  assert.equal(wakeUnavailable.showBlackoutButton, true);

  const wakeUnsupported = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: true,
    wakeStatus: 'unsupported',
  });
  assert.equal(wakeUnsupported.wakeLabel, '浏览器不支持常亮');
  assert.equal(wakeUnsupported.showWakeRetryButton, false);

  const wakeDisabled = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: false,
    needsWakeGesture: true,
    wakeStatus: 'active',
  });
  assert.equal(wakeDisabled.wakeStatus, 'disabled');
  assert.equal(wakeDisabled.wakeLabel, '已关闭');
  assert.equal(wakeDisabled.showWakeDisabledNotice, true);
  assert.equal(wakeDisabled.showWakeRetryButton, false);
  assert.equal(wakeDisabled.wakeDisabledNotice, WAKE_DISABLED_NOTICE);
  assert.equal(wakeDisabled.showResumeBanner, false);
  // Disabling keep-awake must not block OLED blackout availability.
  assert.equal(wakeDisabled.showBlackoutButton, true);

  const wakeDisabledAudioGesture = deriveViewModel({
    phase: 'connected',
    keepAwakeEnabled: false,
    needsAudioGesture: true,
    needsWakeGesture: true,
    wakeStatus: 'disabled',
  });
  assert.equal(wakeDisabledAudioGesture.showResumeBanner, true);
  assert.equal(wakeDisabledAudioGesture.resumeBannerLabel, '轻点一下，开启麦克风');

  const wakeDisabledInitialGesture = deriveViewModel({
    phase: 'gesture',
    keepAwakeEnabled: false,
  });
  assert.equal(wakeDisabledInitialGesture.primaryLabel, '轻点一下，开启麦克风');
  assert.equal(wakeDisabledInitialGesture.wakeStatus, 'disabled');
  assert.equal(wakeDisabledInitialGesture.showWakeDisabledNotice, true);

  for (const status of ['idle', 'active', 'disabled', 'paused', 'needs-gesture', 'unsupported', 'unavailable']) {
    const vm = deriveViewModel({ phase: 'connected', keepAwakeEnabled: status !== 'disabled', wakeStatus: status });
    assert.equal(vm.wakeStatus, status);
    assert.ok(vm.wakeLabel.length > 0, `expected non-empty label for wakeStatus=${status}`);
  }

  // OLED blackout state stays completely independent from keep-awake disabled state, and vice versa.
  const blackoutWhileWakeDisabled = deriveBlackoutState({
    phase: 'connected',
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    needsWakeGesture: false,
  });
  assert.equal(blackoutWhileWakeDisabled.eligible, true);
  assert.equal(blackoutWhileWakeDisabled.shouldAutoArm, true);
  assert.equal(blackoutWhileWakeDisabled.showManualButton, true);

  const blackoutDisabled = deriveBlackoutState({
    phase: 'connected',
    hasPairId: true,
    visible: true,
    autoEnabled: false,
  });
  assert.equal(blackoutDisabled.shouldAutoArm, false);
  assert.equal(wakeActive.wakeStatus, 'active');
});

test('createWakeLockController queues gesture retries during wakePending, avoids unavailable lockout, and honors visibility/pref', async () => {
  function makeLock() {
    const listeners = new Map();
    const lock = {
      released: false,
      addEventListener(type, fn) {
        listeners.set(type, fn);
      },
      release() {
        lock.released = true;
        return Promise.resolve();
      },
      triggerRelease() {
        lock.released = true;
        listeners.get('release')?.();
      },
    };
    return lock;
  }

  // 1. Explicit fromGesture:true click arriving while wakePending is NOT swallowed; runs right after pending fails.
  let session = { needsWakeGesture: false };
  let visible = true;
  let callCount = 0;
  let rejectFirst;
  const secondLock = makeLock();
  const ctrl = createWakeLockController({
    enabled: true,
    getSession: () => session,
    isVisible: () => visible,
    hasWakeLockApi: () => true,
    requestWakeLock: () => {
      callCount += 1;
      if (callCount === 1) {
        return new Promise((_resolve, reject) => { rejectFirst = reject; });
      }
      return Promise.resolve(secondLock);
    },
  });

  const firstAttempt = ctrl.request({ fromGesture: false, resetRetries: true });
  assert.equal(ctrl.pending, true);
  // Explicit click arrives while first auto request is still pending.
  await ctrl.request({ fromGesture: true, resetRetries: true });
  assert.equal(callCount, 1, 'must wait for in-flight request instead of racing duplicate calls');

  // First auto request fails with NotAllowedError -> queued gesture retry fires automatically and succeeds!
  rejectFirst(Object.assign(new Error('not allowed'), { name: 'NotAllowedError' }));
  await firstAttempt;
  // Let microtask for queued retry finish.
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(callCount, 2, 'queued fromGesture retry must execute once pending request fails');
  assert.equal(ctrl.status, 'active');
  assert.equal(ctrl.active, true);
  assert.equal(session.needsWakeGesture, false);

  // 2. When pending request succeeds, queued gesture retry is skipped cleanly.
  ctrl.release();
  let resolveSlow;
  let slowCalls = 0;
  const slowLock = makeLock();
  const ctrl2 = createWakeLockController({
    enabled: true,
    getSession: () => session,
    isVisible: () => true,
    hasWakeLockApi: () => true,
    requestWakeLock: () => {
      slowCalls += 1;
      return new Promise(resolve => { resolveSlow = () => resolve(slowLock); });
    },
  });
  const p2 = ctrl2.request({ fromGesture: false });
  await ctrl2.request({ fromGesture: true });
  resolveSlow();
  await p2;
  await Promise.resolve();
  assert.equal(slowCalls, 1, 'should not re-request when in-flight request already acquired lock');
  assert.equal(ctrl2.status, 'active');

  // 3. Gesture failure -> unavailable does NOT lock out subsequent clicks!
  let attempt = 0;
  const recoveredLock = makeLock();
  const ctrl3 = createWakeLockController({
    enabled: true,
    getSession: () => session,
    isVisible: () => visible,
    hasWakeLockApi: () => true,
    requestWakeLock: () => {
      attempt += 1;
      if (attempt === 1) return Promise.reject(Object.assign(new Error('low power'), { name: 'NotAllowedError' }));
      return Promise.resolve(recoveredLock);
    },
  });
  await ctrl3.request({ fromGesture: true, resetRetries: true });
  assert.equal(ctrl3.status, 'unavailable');
  assert.equal(session.needsWakeGesture, false);
  // Subsequent explicit click via handleGesture('click') retries and recovers to active!
  assert.equal(ctrl3.handleGesture('click'), true);
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(attempt, 2);
  assert.equal(ctrl3.status, 'active');
  assert.equal(ctrl3.active, true);

  // 4. Visibility change back to foreground retries automatically when enabled, and stays disabled when pref is off.
  recoveredLock.triggerRelease();
  visible = false;
  ctrl3.handleVisibilityChange(false);
  visible = true;
  ctrl3.handleVisibilityChange(true);
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(attempt, 3);
  assert.equal(ctrl3.status, 'active');

  ctrl3.setEnabled(false);
  assert.equal(ctrl3.status, 'disabled');
  assert.equal(ctrl3.active, false);
  const beforeHidden = attempt;
  ctrl3.handleVisibilityChange(true);
  await Promise.resolve();
  assert.equal(attempt, beforeHidden, 'disabled preference must never auto-retry on visibilitychange');
  assert.equal(ctrl3.handleGesture('click'), false);

  // 5. Unsupported API sets unsupported status and ignores gesture clicks safely.
  const ctrlUnsupported = createWakeLockController({
    enabled: true,
    getSession: () => session,
    isVisible: () => true,
    hasWakeLockApi: () => false,
  });
  await ctrlUnsupported.request({ fromGesture: true });
  assert.equal(ctrlUnsupported.status, 'unsupported');
  assert.equal(ctrlUnsupported.handleGesture('click'), false);
});

test('theme preference defaults to auto, cycles cleanly, persists safely, and keeps OLED blackout pure black', () => {
  assert.equal(THEME_PREF_KEY, 'mypeless.theme');
  assert.equal(DEFAULT_THEME, 'auto');
  assert.equal(THEME_COLOR_BLACKOUT, '#000000');

  assert.equal(normalizeTheme('auto'), 'auto');
  assert.equal(normalizeTheme('light'), 'light');
  assert.equal(normalizeTheme('dark'), 'dark');
  assert.equal(normalizeTheme('system'), 'auto');
  assert.equal(normalizeTheme(null), 'auto');

  // On dark system: auto -> light -> dark -> auto
  assert.equal(toggleTheme('auto', false), 'light');
  assert.equal(toggleTheme('light', false), 'dark');
  assert.equal(toggleTheme('dark', false), 'auto');
  // On light system: auto -> dark -> light -> auto
  assert.equal(toggleTheme('auto', true), 'dark');
  assert.equal(toggleTheme('dark', true), 'light');
  assert.equal(toggleTheme('light', true), 'auto');

  const store = new Map();
  const fakeStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };
  assert.equal(readThemePref(fakeStorage), 'auto');
  assert.equal(writeThemePref(fakeStorage, 'light'), true);
  assert.equal(store.get(THEME_PREF_KEY), 'light');
  assert.equal(readThemePref(fakeStorage), 'light');
  assert.equal(writeThemePref(fakeStorage, 'dark'), true);
  assert.equal(readThemePref(fakeStorage), 'dark');
  assert.equal(writeThemePref(fakeStorage, 'auto'), true);
  assert.equal(readThemePref(fakeStorage), 'auto');

  const broken = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.equal(readThemePref(broken), 'auto');
  assert.equal(readThemePref(null), 'auto');
  assert.equal(writeThemePref(broken, 'light'), false);

  assert.equal(themeColorForState({ theme: 'auto', blackout: false, systemPrefersLight: false }), THEME_COLOR_DARK);
  assert.equal(themeColorForState({ theme: 'auto', blackout: false, systemPrefersLight: true }), THEME_COLOR_LIGHT);
  assert.equal(themeColorForState({ theme: 'dark', blackout: false }), THEME_COLOR_DARK);
  assert.equal(themeColorForState({ theme: 'light', blackout: false }), THEME_COLOR_LIGHT);
  // Critical invariant: OLED blackout ALWAYS uses #000000 in both light and dark themes.
  assert.equal(themeColorForState({ theme: 'light', blackout: true }), '#000000');
  assert.equal(themeColorForState({ theme: 'dark', blackout: true }), '#000000');
  assert.equal(themeColorForState({ theme: 'auto', blackout: true, systemPrefersLight: true }), '#000000');

  const autoDarkMeta = deriveThemeToggleMeta('auto', false);
  assert.equal(autoDarkMeta.mode, 'auto');
  assert.equal(autoDarkMeta.theme, 'dark');
  assert.equal(autoDarkMeta.nextTheme, 'light');
  assert.equal(autoDarkMeta.shortLabel, '自动');

  const lightMeta = deriveThemeToggleMeta('light', false);
  assert.equal(lightMeta.mode, 'light');
  assert.equal(lightMeta.theme, 'light');
  assert.equal(lightMeta.nextTheme, 'dark');
  assert.equal(lightMeta.shortLabel, '浅色');
  assert.match(lightMeta.ariaLabel, /深色/);

  const darkMeta = deriveThemeToggleMeta('dark', false);
  assert.equal(darkMeta.mode, 'dark');
  assert.equal(darkMeta.theme, 'dark');
  assert.equal(darkMeta.nextTheme, 'auto');
  assert.equal(darkMeta.shortLabel, '深色');
  assert.match(darkMeta.ariaLabel, /自动/);
});

test('decideWakeReleaseRetry retries foreground releases with backoff and guards against infinite loops', () => {
  assert.ok(WAKE_RETRY_DELAYS_MS.length >= 1);
  assert.ok(WAKE_STABLE_HOLD_MS > 0);

  // Foreground rapid releases retry with backoff up to WAKE_RETRY_DELAYS_MS.length, then stop.
  let retries = 0;
  for (let i = 0; i < WAKE_RETRY_DELAYS_MS.length; i++) {
    const step = decideWakeReleaseRetry({
      keepAwakeEnabled: true,
      hasSession: true,
      visible: true,
      retryCount: retries,
      heldMs: 200,
    });
    assert.equal(step.shouldRetry, true, `attempt ${i + 1} should retry`);
    assert.equal(step.delayMs, WAKE_RETRY_DELAYS_MS[i]);
    assert.equal(step.nextRetryCount, i + 1);
    assert.equal(step.fallbackStatus, 'paused');
    retries = step.nextRetryCount;
  }

  const exhausted = decideWakeReleaseRetry({
    keepAwakeEnabled: true,
    hasSession: true,
    visible: true,
    retryCount: retries,
    heldMs: 200,
  });
  assert.equal(exhausted.shouldRetry, false);
  assert.equal(exhausted.fallbackStatus, 'paused');

  // After a stable hold, sporadic release resets retry budget and retries again.
  const afterStable = decideWakeReleaseRetry({
    keepAwakeEnabled: true,
    hasSession: true,
    visible: true,
    retryCount: retries,
    heldMs: WAKE_STABLE_HOLD_MS,
  });
  assert.equal(afterStable.shouldRetry, true);
  assert.equal(afterStable.nextRetryCount, 1);
  assert.equal(afterStable.delayMs, WAKE_RETRY_DELAYS_MS[0]);

  // Background, disabled, or ended session never schedules a retry.
  assert.deepEqual(
    decideWakeReleaseRetry({ keepAwakeEnabled: true, hasSession: true, visible: false, retryCount: 0 }),
    { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'paused' },
  );
  assert.deepEqual(
    decideWakeReleaseRetry({ keepAwakeEnabled: false, hasSession: true, visible: true, retryCount: 0 }),
    { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'disabled' },
  );
  assert.deepEqual(
    decideWakeReleaseRetry({ keepAwakeEnabled: true, hasSession: false, visible: true, retryCount: 0 }),
    { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'idle' },
  );
});

test('computePixelShift stays bounded within safe area and shifts position every step', () => {
  const totalCells = OLED_SHIFT_COLS * OLED_SHIFT_ROWS;
  const seen = new Set();
  let previous = null;

  for (let step = 0; step < totalCells; step++) {
    const shift = computePixelShift(step, { seed: 3 });
    assert.ok(shift.x >= -OLED_SHIFT_MAX_X && shift.x <= OLED_SHIFT_MAX_X, `x out of bounds: ${shift.x}`);
    assert.ok(shift.y >= -OLED_SHIFT_MAX_Y && shift.y <= OLED_SHIFT_MAX_Y, `y out of bounds: ${shift.y}`);
    assert.ok(shift.col >= -Math.floor(OLED_SHIFT_COLS / 2) && shift.col <= Math.floor(OLED_SHIFT_COLS / 2));
    assert.ok(shift.row >= -Math.floor(OLED_SHIFT_ROWS / 2) && shift.row <= Math.floor(OLED_SHIFT_ROWS / 2));
    if (previous) {
      assert.notEqual(`${shift.x},${shift.y}`, `${previous.x},${previous.y}`, `step ${step} must move away from previous pixel position`);
      assert.notEqual(shift.x, previous.x, `step ${step} should shift horizontally`);
      assert.notEqual(shift.y, previous.y, `step ${step} should shift vertically`);
    }
    seen.add(`${shift.x},${shift.y}`);
    previous = shift;
  }

  assert.equal(seen.size, totalCells, 'pixel shift should visit every safe-area slot before repeating');
  assert.notDeepEqual(computePixelShift(0, { seed: 0 }), computePixelShift(0, { seed: 11 }));

  const fallback = computePixelShift(Number.NaN, { seed: Number.NaN });
  assert.ok(fallback.x >= -OLED_SHIFT_MAX_X && fallback.x <= OLED_SHIFT_MAX_X);
  assert.ok(fallback.y >= -OLED_SHIFT_MAX_Y && fallback.y <= OLED_SHIFT_MAX_Y);
});

test('public assets stay CSP-safe and preserve LAN-only protocol invariants', () => {
  const html = readFileSync(new URL('../public/mic.html', import.meta.url), 'utf8');
  const css = readFileSync(new URL('../public/style.css', import.meta.url), 'utf8');
  const app = readFileSync(new URL('../public/app.js', import.meta.url), 'utf8');
  const signalingTest = readFileSync(new URL('./signaling.js', import.meta.url), 'utf8');

  assert.doesNotMatch(html, /<style\b/i, 'mic.html must not embed inline <style>');
  assert.doesNotMatch(html, /\sstyle=/i, 'mic.html must not use inline style attributes');
  assert.doesNotMatch(html, /<script(?![^>]*\bsrc=)/i, 'mic.html must not embed inline <script>');
  assert.doesNotMatch(html, /https?:\/\//i, 'mic.html must not load external CDN resources');
  assert.doesNotMatch(css, /https?:\/\//i, 'style.css must not load external fonts or assets');

  assert.match(html, /语音听写 · 触控遥控 · 桌面实时预览 · 同一 Wi-Fi 局域网直连/);
  assert.match(html, /<h1>Mypeless 移动遥控器<\/h1>/);
  assert.match(html, /扫码连接电脑/);
  assert.match(html, /在电脑上打开 Mypeless → 首页 → 手机遥控/);
  assert.match(html, /用手机相机扫码，即可自动连接/);
  assert.match(html, /或者粘贴从电脑复制的连接链接/);
  assert.match(html, /把当前网页加入书签或主屏幕，下次打开就会自动连接，不用再扫码/);
  assert.match(signalingTest, /在电脑上打开 Mypeless/);
  assert.match(html, /id="cardinal-dpad"[^>]*role="switch"/);
  assert.doesNotMatch(html, /id="cardinal-dpad"[^>]*\bchecked\b/, 'cardinal dpad must default to unchecked');
  assert.match(html, /id="topbar-device-btn"[^>]*aria-haspopup="listbox"/);
  assert.match(html, /id="status-pill"[^>]*aria-haspopup="listbox"/);
  assert.match(html, /id="device-switcher"/);
  assert.match(html, /id="device-switcher-list"[^>]*role="listbox"/);
  assert.match(html, /id="pre-device-switcher"/);
  assert.match(html, /id="pre-device-switcher-list"[^>]*role="listbox"/);
  assert.doesNotMatch(html, /id="pre-switch-device"/, 'redundant pre-connect device switch button must be removed');
  assert.doesNotMatch(html, /id="cluster-bar"/, 'redundant cluster-bar must be merged into topbar dropdown');

  assert.doesNotMatch(html, /配对码/, 'mic.html must not mention 配对码');
  assert.doesNotMatch(html, /32\s*位/, 'mic.html must not mention 32 位');
  assert.doesNotMatch(html, /change-pair/, 'mic.html must not contain change-pair');
  assert.doesNotMatch(app, /配对码/, 'app.js must not mention 配对码');
  assert.doesNotMatch(app, /32\s*位/, 'app.js must not mention 32 位');
  assert.doesNotMatch(app, /change-pair/, 'app.js must not reference change-pair');
  assert.doesNotMatch(app, /#id=/, 'app.js must normalize fragments to #<token> instead of #id=');
  assert.match(app, /history\.replaceState\(null,\s*'',\s*`\/m#\$\{/);
  assert.doesNotMatch(app, /history\.replaceState\(null,\s*'',\s*`#\$\{/, 'app.js must use canonical /m#<id> path instead of bare #<id>');
  assert.match(app, /document\.title\s*=\s*formatPageTitle\(/);
  assert.match(app, /meta\[name="apple-mobile-web-app-title"\]/);
  assert.match(app, /formatHomeScreenTitle\(/);

  assert.match(html, /viewport-fit=cover/);
  assert.match(html, /<meta\s+name="theme-color"/);
  assert.match(html, /<link\s+rel="manifest"\s+href="\/manifest\.webmanifest">/);
  assert.match(html, /<meta\s+name="apple-mobile-web-app-capable"\s+content="yes">/);
  assert.match(html, /<meta\s+name="mobile-web-app-capable"\s+content="yes">/);
  assert.match(html, /<meta\s+name="apple-mobile-web-app-title"\s+content="Mypeless">/);
  assert.match(html, /<title>Mypeless · 局域网遥控与手机麦<\/title>/);
  assert.match(html, /id="saved-hosts"/);
  assert.match(html, /id="saved-hosts-list"/);
  assert.match(html, /已连接过的电脑/);
  assert.match(html, /<meta\s+name="apple-mobile-web-app-status-bar-style"\s+content="black-translucent">/);
  assert.match(html, /支持全屏的浏览器进入黑屏会自动全屏；iPhone 建议将本页“添加到主屏幕”，打开即真全屏无地址栏，配合纯黑屏更省电/);
  assert.match(html, /保持屏幕常亮（防锁屏断麦）/);
  assert.match(html, /id="wake-auto"[^>]*type="checkbox"[^>]*role="switch"[^>]*checked/);
  assert.match(html, /id="wake"[^>]*data-wake="idle"/);
  assert.match(html, /id="wake-retry"/);
  assert.match(html, /id="wake-disabled-note"/);
  assert.match(html, /id="header-theme"[^>]*data-theme-toggle/);
  assert.match(html, /id="drawer-theme"[^>]*data-theme-toggle/);
  assert.doesNotMatch(html, /id="topbar-theme"/, 'low-frequency theme toggle must move from topbar into settings drawer');
  assert.match(html, /data-edge-scroll="false"/);
  assert.match(html, /右缘单指滚动/);
  assert.doesNotMatch(html, /data-edge-volume|右缘调音量/);
  assert.doesNotMatch(html, /id="trackpad-sensitivity"/, 'manual trackpad sensitivity slider must be removed');
  assert.match(html, /id="haptics-enabled"[^>]*type="checkbox"[^>]*role="switch"[^>]*checked/);
  assert.match(html, /id="web-update-banner"[^>]*hidden/);
  assert.match(html, /id="web-update-reload"/);
  assert.match(html, /id="web-update-dismiss"/);
  assert.match(html, /id="host-compat-banner"[^>]*hidden/);
  assert.match(html, /id="host-compat-text"/);
  assert.match(html, /data-coasting="false"/);
  assert.match(html, /data-host-enter=""/);
  assert.equal((html.match(/id="wake"/g) ?? []).length, 1, 'wake status badge must appear only once');
  const infoCardMatch = html.match(/<section class="card info-card"[\s\S]*?<\/section>/);
  assert.ok(infoCardMatch, 'info-card section must exist');
  assert.doesNotMatch(infoCardMatch[0], /屏幕常亮/, 'info-card should not duplicate wake-lock section');
  assert.match(html, /闲置自动黑屏省电（OLED 防烧屏）/);
  assert.match(html, /立即黑屏/);
  assert.match(html, /id="oled-overlay"/);
  assert.match(html, /轻点任意位置唤醒/);
  assert.match(css, /html\[data-theme="light"\]/);
  assert.match(css, /html\[data-theme\]\.oled-blackout/);
  assert.match(css, /data-edge-scroll="true"/);
  assert.doesNotMatch(css, /data-edge-volume/);
  assert.match(css, /#000000/);
  assert.doesNotMatch(app, /\.style\./, 'app.js should avoid inline style mutations for strict CSP compatibility');
  assert.doesNotMatch(app, /\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'app.js must never inject HTML strings');
  const uiStateMod = readFileSync(new URL('../public/ui-state.js', import.meta.url), 'utf8');
  assert.doesNotMatch(uiStateMod, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'ui-state.js must stay pure and CSP/XSS-safe');
  const captionMod = readFileSync(new URL('../public/caption.js', import.meta.url), 'utf8');
  assert.doesNotMatch(captionMod, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'caption.js must stay pure and CSP/XSS-safe');
  const hapticsMod = readFileSync(new URL('../public/haptics.js', import.meta.url), 'utf8');
  assert.doesNotMatch(hapticsMod, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'haptics.js must stay pure and CSP/XSS-safe');
  const trackpadMod = readFileSync(new URL('../public/trackpad.js', import.meta.url), 'utf8');
  assert.doesNotMatch(trackpadMod, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'trackpad.js must stay pure and CSP/XSS-safe');
  assert.doesNotMatch(app, /trackpad-sensitivity/, 'app.js must not bind removed manual sensitivity slider');
  assert.match(app, /web-update-banner/);
  assert.match(app, /host-compat-banner/);
  assert.match(app, /populateDeviceSwitcherList/);
  assert.doesNotMatch(app, /cluster-bar|pre-switch-device/);
  assert.match(app, /fullscreenchange/);
  assert.match(app, /webkitfullscreenchange/);
  assert.match(app, /window\.addEventListener\('focus'/);
  assert.match(app, /maybeRetryWakeFromGesture/);

  assert.match(app, /iceServers:\s*\[\]/);
  assert.match(app, /allowCandidate\(/);
  assert.match(app, /lanSDP\(/);
  assert.match(app, /new WebSocket\(url, \[signalProtocol, current\.id\]\)/);
  assert.match(app, /classifySocketClose\(/);
  assert.match(app, /parseAccessMessage\(/);
  assert.match(app, /parseChallengeMessage\(/);
  assert.match(app, /buildOfferMessage\(/);
  assert.match(app, /extractSelectedRemoteLanIP\(/);
  const deviceAuthMod = readFileSync(new URL('../public/device-auth.js', import.meta.url), 'utf8');
  assert.match(deviceAuthMod, /code === 4001/);
  assert.doesNotMatch(deviceAuthMod, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/);
});

test('manifest.webmanifest exists, is valid JSON, and configures standalone pure-black PWA without start_url or hardcoded titles', () => {
  const manifestUrl = new URL('../public/manifest.webmanifest', import.meta.url);
  assert.equal(existsSync(fileURLToPath(manifestUrl)), true, 'manifest.webmanifest must exist');
  const raw = readFileSync(manifestUrl, 'utf8');
  assert.doesNotMatch(raw, /https?:\/\//i, 'manifest.webmanifest must not reference external URLs');
  const manifest = JSON.parse(raw);
  assert.equal('start_url' in manifest, false, 'manifest.webmanifest must omit start_url so Add to Home Screen preserves /m#<id>');
  assert.equal('name' in manifest, false, 'manifest.webmanifest must omit hardcoded name');
  assert.equal('short_name' in manifest, false, 'manifest.webmanifest must omit hardcoded short_name');
  assert.equal(manifest.scope, '/');
  assert.equal(manifest.display, 'standalone');
  assert.equal(manifest.background_color, '#000000');
  assert.equal(manifest.theme_color, '#000000');
});

test('extractDeviceName, formatPageTitle, and formatHomeScreenTitle derive clean device titles and safe fallbacks', () => {
  assert.equal(extractDeviceName({ type: 'host-info', hostName: 'elm.local', localIPs: ['192.168.1.10'] }), 'elm');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: 'MacBook-Pro.local', localIPs: ['10.0.0.2'] }), 'MacBook-Pro');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: ' 小明的 Mac.LOCAL ', localIPs: [] }), '小明的 Mac');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: 'studio-mac', localIPs: [] }), 'studio-mac');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: '', localIPs: ['127.0.0.1', '8.8.8.8', '192.168.1.22'] }), '192.168.1.22');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: '<script>alert(1)</script>', localIPs: ['10.1.2.3'] }), '10.1.2.3');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: 'elm\u202elocal', localIPs: ['8.8.8.8'] }), '');
  assert.equal(extractDeviceName({ type: 'host-info', hostName: '.local', localIPs: [] }), '');
  assert.equal(extractDeviceName({ type: 'other', hostName: 'elm.local' }), '');
  assert.equal(extractDeviceName(null), '');

  assert.equal(formatPageTitle('elm'), 'Mypeless · elm');
  assert.equal(formatPageTitle('MacBook-Pro'), 'Mypeless · MacBook-Pro');
  assert.equal(formatPageTitle('192.168.1.22'), 'Mypeless · 192.168.1.22');
  assert.equal(formatPageTitle(''), DEFAULT_PAGE_TITLE);
  assert.equal(formatPageTitle(null), DEFAULT_PAGE_TITLE);
  assert.equal(formatPageTitle('<img src=x>'), DEFAULT_PAGE_TITLE);
  assert.equal(DEFAULT_PAGE_TITLE, 'Mypeless · 局域网遥控与手机麦');

  assert.equal(formatHomeScreenTitle('elm'), 'Mypeless · elm');
  assert.equal(formatHomeScreenTitle(''), DEFAULT_HOME_TITLE);
  assert.equal(formatHomeScreenTitle(undefined), DEFAULT_HOME_TITLE);
  assert.equal(formatHomeScreenTitle('bad\nname'), DEFAULT_HOME_TITLE);
  assert.equal(DEFAULT_HOME_TITLE, 'Mypeless');
});

test('saved hosts storage helpers validate entries, deduplicate, cap at 8, remove cleanly, and tolerate corruption', () => {
  assert.equal(SAVED_HOSTS_KEY, 'mypeless.savedHosts');
  assert.equal(MAX_SAVED_HOSTS, 8);

  const store = new Map();
  const fakeStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };

  const id1 = '0123456789abcdef0123456789abcdef';
  const id2 = 'fedcba9876543210fedcba9876543210';

  assert.deepEqual(readSavedHosts(fakeStorage), []);
  assert.deepEqual(readSavedHosts(null), []);

  // Rejects invalid ids, uppercase hex ids, and entries without valid hostname or LAN IP.
  assert.deepEqual(upsertSavedHost(fakeStorage, { id: 'short', hostName: 'elm.local', localIPs: ['192.168.1.10'] }), []);
  assert.deepEqual(upsertSavedHost(fakeStorage, { id: id1.toUpperCase(), hostName: 'elm.local', localIPs: ['192.168.1.10'] }), []);
  assert.deepEqual(upsertSavedHost(fakeStorage, { id: id1, hostName: '<script>', ip: '8.8.8.8' }), []);

  // Valid host-info entry is normalized and persisted.
  const afterFirst = upsertSavedHost(fakeStorage, {
    id: id1,
    hostName: 'elm.local',
    localIPs: ['8.8.8.8', '192.168.1.10'],
    updatedAt: 100,
  });
  assert.deepEqual(afterFirst, [{
    id: id1,
    deviceName: 'elm',
    hostName: 'elm.local',
    ip: '192.168.1.10',
    updatedAt: 100,
  }]);

  // Second host moves to front; updating id1 deduplicates and promotes id1 to front.
  upsertSavedHost(fakeStorage, {
    id: id2,
    hostName: 'MacBook-Pro.local',
    localIPs: ['10.0.0.5'],
    updatedAt: 200,
  });
  const afterDedupe = upsertSavedHost(fakeStorage, {
    id: id1,
    hostName: 'elm.local',
    localIPs: ['192.168.1.11'],
    updatedAt: 300,
  });
  assert.equal(afterDedupe.length, 2);
  assert.equal(afterDedupe[0].id, id1);
  assert.equal(afterDedupe[0].ip, '192.168.1.11');
  assert.equal(afterDedupe[1].id, id2);

  // Caps list at MAX_SAVED_HOSTS (8).
  for (let i = 0; i < 10; i++) {
    const hex = i.toString(16).padStart(2, '0').repeat(16);
    upsertSavedHost(fakeStorage, {
      id: hex,
      hostName: `mac-${i}.local`,
      localIPs: [`192.168.1.${20 + i}`],
      updatedAt: 400 + i,
    });
  }
  const capped = readSavedHosts(fakeStorage);
  assert.equal(capped.length, MAX_SAVED_HOSTS);
  assert.equal(capped[0].deviceName, 'mac-9');
  assert.equal(capped[7].deviceName, 'mac-2');

  // Remove entry works and ignores invalid ids.
  assert.equal(removeSavedHost(fakeStorage, 'not-valid').length, MAX_SAVED_HOSTS);
  const afterRemove = removeSavedHost(fakeStorage, capped[0].id);
  assert.equal(afterRemove.length, MAX_SAVED_HOSTS - 1);
  assert.equal(afterRemove.some(item => item.id === capped[0].id), false);

  // Corrupted JSON and partially invalid arrays degrade safely.
  store.set(SAVED_HOSTS_KEY, '{broken json');
  assert.deepEqual(readSavedHosts(fakeStorage), []);
  store.set(SAVED_HOSTS_KEY, JSON.stringify({ not: 'an-array' }));
  assert.deepEqual(readSavedHosts(fakeStorage), []);
  store.set(SAVED_HOSTS_KEY, JSON.stringify([
    null,
    { id: 'bad', deviceName: 'elm' },
    { id: id1, hostName: '<b>bad</b>', ip: '127.0.0.1' },
    { id: id2, hostName: 'MacBook-Pro.local', ip: '192.168.1.9', updatedAt: 500 },
    { id: id2, hostName: 'Duplicate.local', ip: '192.168.1.10', updatedAt: 600 },
  ]));
  assert.deepEqual(readSavedHosts(fakeStorage), [{
    id: id2,
    deviceName: 'MacBook-Pro',
    hostName: 'MacBook-Pro.local',
    ip: '192.168.1.9',
    updatedAt: 500,
  }]);

  // Storage throwing errors degrades safely without throwing.
  const throwingStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.deepEqual(readSavedHosts(throwingStorage), []);
  assert.deepEqual(upsertSavedHost(throwingStorage, { id: id1, hostName: 'elm.local' }), [{
    id: id1,
    deviceName: 'elm',
    hostName: 'elm.local',
    ip: '',
    updatedAt: 0,
  }]);
  assert.deepEqual(removeSavedHost(throwingStorage, id1), []);
});

test('fullscreen helpers support standard and webkit APIs and degrade silently on unsupported or rejected calls', async () => {
  const unsupportedDoc = { documentElement: {} };
  assert.equal(getFullscreenElement(unsupportedDoc), null);
  assert.equal(isFullscreenActive(unsupportedDoc), false);
  assert.equal(isFullscreenSupported(unsupportedDoc), false);
  assert.deepEqual(await requestFullscreenSafe(unsupportedDoc.documentElement, unsupportedDoc), {
    attempted: false,
    entered: false,
    alreadyFullscreen: false,
  });
  assert.equal(await exitFullscreenSafe(unsupportedDoc), false);

  const disabledDoc = {
    fullscreenEnabled: false,
    documentElement: { requestFullscreen: () => Promise.resolve() },
  };
  assert.equal(isFullscreenSupported(disabledDoc), false);

  // Non-gesture rejection (e.g. 30s idle auto-blackout) degrades silently without throwing.
  let rejectedCalls = 0;
  const rejectedDoc = {
    fullscreenEnabled: true,
    fullscreenElement: null,
    documentElement: {
      requestFullscreen() {
        rejectedCalls += 1;
        return Promise.reject(new DOMException('Permissions check failed', 'NotAllowedError'));
      },
    },
    exitFullscreen() {
      throw new Error('should not exit when not fullscreen');
    },
  };
  const rejectedCtrl = createBlackoutFullscreenController({ doc: rejectedDoc });
  const rejectedRes = await rejectedCtrl.requestOnEnter();
  assert.equal(rejectedCalls, 1);
  assert.deepEqual(rejectedRes, { attempted: true, entered: false, alreadyFullscreen: false });
  assert.equal(rejectedCtrl.blackoutEnteredFullscreen, false);
  assert.deepEqual(rejectedCtrl.handleFullscreenChange({ blackoutActive: true }), { shouldExitBlackout: false });
  assert.equal(await rejectedCtrl.releaseOnExit(), false);

  // Synchronous throw degrades silently.
  const throwingDoc = {
    fullscreenEnabled: true,
    fullscreenElement: null,
    documentElement: {
      requestFullscreen() {
        throw new TypeError('User gesture required');
      },
    },
  };
  const throwingCtrl = createBlackoutFullscreenController({ doc: throwingDoc });
  const throwingRes = await throwingCtrl.requestOnEnter();
  assert.deepEqual(throwingRes, { attempted: true, entered: false, alreadyFullscreen: false });
  assert.equal(throwingCtrl.blackoutEnteredFullscreen, false);

  // Safari webkitRequestFullscreen / webkitExitFullscreen (non-Promise legacy path).
  let webkitReq = 0;
  let webkitExit = 0;
  const webkitTarget = {
    webkitRequestFullscreen() {
      webkitReq += 1;
      webkitDoc.webkitFullscreenElement = webkitTarget;
    },
  };
  const webkitDoc = {
    webkitFullscreenEnabled: true,
    webkitFullscreenElement: null,
    documentElement: webkitTarget,
    webkitExitFullscreen() {
      webkitExit += 1;
      webkitDoc.webkitFullscreenElement = null;
    },
  };
  assert.equal(isFullscreenSupported(webkitDoc), true);
  const webkitCtrl = createBlackoutFullscreenController({ doc: webkitDoc });
  const webkitRes = await webkitCtrl.requestOnEnter();
  assert.equal(webkitReq, 1);
  assert.equal(webkitRes.entered, true);
  assert.equal(webkitCtrl.blackoutEnteredFullscreen, true);
  assert.equal(isFullscreenActive(webkitDoc), true);
  assert.equal(await webkitCtrl.releaseOnExit(), true);
  assert.equal(webkitExit, 1);
  assert.equal(webkitCtrl.blackoutEnteredFullscreen, false);
  assert.equal(isFullscreenActive(webkitDoc), false);
});

test('blackout fullscreen controller tracks ownership, preserves pre-existing fullscreen, and exits blackout on fullscreenchange', async () => {
  // 1. Blackout enters fullscreen -> wake exits fullscreen and resets flag.
  let reqCount = 0;
  let exitCount = 0;
  const target = {
    requestFullscreen() {
      reqCount += 1;
      doc.fullscreenElement = target;
      return Promise.resolve();
    },
  };
  const doc = {
    fullscreenEnabled: true,
    fullscreenElement: null,
    documentElement: target,
    exitFullscreen() {
      exitCount += 1;
      doc.fullscreenElement = null;
      return Promise.resolve();
    },
  };
  const ctrl = createBlackoutFullscreenController({ doc });
  const enterRes = await ctrl.requestOnEnter();
  assert.equal(reqCount, 1);
  assert.equal(enterRes.entered, true);
  assert.equal(ctrl.blackoutEnteredFullscreen, true);
  assert.deepEqual(ctrl.handleFullscreenChange({ blackoutActive: true }), { shouldExitBlackout: false });

  assert.equal(await ctrl.releaseOnExit(), true);
  assert.equal(exitCount, 1);
  assert.equal(ctrl.blackoutEnteredFullscreen, false);
  // Repeated exit is a safe no-op.
  assert.equal(await ctrl.releaseOnExit(), false);
  assert.equal(exitCount, 1);

  // 2. User exits fullscreen via Esc / Android Back while in blackout -> triggers blackout exit.
  await ctrl.requestOnEnter();
  assert.equal(ctrl.blackoutEnteredFullscreen, true);
  doc.fullscreenElement = null;
  assert.deepEqual(ctrl.handleFullscreenChange({ blackoutActive: true }), { shouldExitBlackout: true });
  assert.equal(ctrl.blackoutEnteredFullscreen, false);
  // Subsequent releaseOnExit does not call exitFullscreen again.
  assert.equal(await ctrl.releaseOnExit(), false);
  assert.equal(exitCount, 1);

  // 3. Pre-existing fullscreen is NOT exited when blackout wakes, but exiting fullscreen via Esc still exits blackout.
  doc.fullscreenElement = target;
  const preRes = await ctrl.requestOnEnter();
  assert.deepEqual(preRes, { attempted: false, entered: false, alreadyFullscreen: true });
  assert.equal(reqCount, 2, 'should not re-request fullscreen when already fullscreen');
  assert.equal(ctrl.blackoutEnteredFullscreen, false);
  assert.equal(await ctrl.releaseOnExit(), false);
  assert.equal(exitCount, 1, 'must not exit user pre-existing fullscreen on wake');
  assert.equal(doc.fullscreenElement, target);

  // Re-enter blackout while already fullscreen, then user presses Esc.
  await ctrl.requestOnEnter();
  doc.fullscreenElement = null;
  assert.deepEqual(ctrl.handleFullscreenChange({ blackoutActive: true }), { shouldExitBlackout: true });

  // 4. Stale requestFullscreen resolving after blackout already exited cleans up fullscreen.
  let resolveSlow;
  const slowTarget = {
    requestFullscreen() {
      return new Promise(resolve => {
        resolveSlow = () => {
          slowDoc.fullscreenElement = slowTarget;
          resolve();
        };
      });
    },
  };
  let slowExitCount = 0;
  const slowDoc = {
    fullscreenEnabled: true,
    fullscreenElement: null,
    documentElement: slowTarget,
    exitFullscreen() {
      slowExitCount += 1;
      slowDoc.fullscreenElement = null;
      return Promise.resolve();
    },
  };
  const slowCtrl = createBlackoutFullscreenController({ doc: slowDoc });
  const pendingPromise = slowCtrl.requestOnEnter();
  assert.equal(slowCtrl.blackoutEnteredFullscreen, true);
  // User wakes up before requestFullscreen resolves.
  await slowCtrl.releaseOnExit();
  assert.equal(slowCtrl.blackoutEnteredFullscreen, false);
  resolveSlow();
  const staleRes = await pendingPromise;
  assert.equal(staleRes.stale, true);
  assert.equal(slowExitCount, 1);
  assert.equal(slowDoc.fullscreenElement, null);
});

test('standalone display mode detection and fullscreen tip copy adapt for PWA standalone vs browser', () => {
  assert.equal(isStandaloneDisplayMode({}, {}), false);
  assert.equal(isStandaloneDisplayMode({}, { standalone: true }), true);
  assert.equal(
    isStandaloneDisplayMode({ matchMedia: query => ({ matches: query === '(display-mode: standalone)' }) }, {}),
    true,
  );
  assert.equal(
    isStandaloneDisplayMode({ matchMedia: query => ({ matches: query === '(display-mode: fullscreen)' }) }, {}),
    true,
  );
  assert.equal(
    isStandaloneDisplayMode({ matchMedia: () => ({ matches: false }) }, { standalone: false }),
    false,
  );
  assert.equal(fullscreenTipText({ standalone: false }), FULLSCREEN_TIP_DEFAULT);
  assert.equal(fullscreenTipText({ standalone: true }), FULLSCREEN_TIP_STANDALONE);
  assert.equal(FULLSCREEN_TIP_STANDALONE, '当前已处于全屏独立模式');
});

test('worker routes / to index.html, /m and /mic to mic.html, and all referenced public assets exist', async () => {
  const publicDir = new URL('../public/', import.meta.url);
  const env = {
    ASSETS: {
      async fetch(request) {
        const pathname = new URL(request.url).pathname;
        const rel = pathname === '/'
          ? 'index.html'
          : pathname === '/mic'
            ? 'mic.html'
            : pathname.replace(/^\/+/, '');
        const fileUrl = new URL(rel, publicDir);
        if (!existsSync(fileURLToPath(fileUrl))) return new Response('Not found', { status: 404 });
        return new Response(readFileSync(fileUrl, 'utf8'), { status: 200 });
      },
    },
  };

  const mygo = JSON.parse(readFileSync(new URL('../../../mygo.json', import.meta.url), 'utf8'));
  const health = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/health'), env);
  assert.equal(health.status, 200);
  const healthData = await health.json();
  assert.equal(healthData.ok, true);
  assert.equal(healthData.service, 'mypeless-stream');
  const parsedWeb = parseWebVersion(healthData.version);
  assert.ok(parsedWeb, `health version "${healthData.version}" must follow <appVersion>.<YYYYMMDD>`);
  assert.equal(
    parsedWeb.appVersion,
    mygo.version,
    `web main version "${parsedWeb.appVersion}" must match mygo.json version "${mygo.version}"`,
  );
  assert.equal(hasWebUpdate(healthData.version, healthData.version), false);
  assert.equal(hasWebUpdate(`${mygo.version}.20261213`, healthData.version), true);
  assert.equal(hasWebUpdate('0.2.9.20261219', healthData.version), true);
  assert.equal(hasWebUpdate('', healthData.version), false);

  const expectedHeaderLabel = formatWebVersion(healthData.version, { includeDate: false });
  const expectedFooterLabel = `Web ${formatWebVersion(healthData.version, { includeDate: true })}`;
  const escapedVersion = healthData.version.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const escapedHeader = expectedHeaderLabel.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const escapedFooter = expectedFooterLabel.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

  const home = await worker.fetch(new Request('https://mypeless.ybbapp.com/'), env);
  assert.equal(home.status, 200, '/');
  const homeBody = await home.text();
  assert.match(homeBody, /href="\/download"/, 'homepage must link to /download');
  assert.match(homeBody, /href="\/mic"/, 'homepage must link to /mic');
  assert.match(homeBody, /location\.replace\('\/m' \+ location\.hash\)/, 'homepage must redirect legacy pairing hashes to /m');

  for (const path of ['/m', '/mic']) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${path}`), env);
    assert.equal(res.status, 200, path);
    assert.match(res.headers.get('Cache-Control') ?? '', /no-store/, `${path} must return no-store`);
    const body = await res.text();
    assert.match(body, /扫码连接电脑/, path);
    assert.match(body, /在电脑上打开 Mypeless → 首页 → 手机遥控/, path);
    assert.match(body, new RegExp(`meta name="mypeless-web-version" content="${escapedVersion}"`), path);
    assert.match(body, new RegExp(`style\\.css\\?v=${escapedVersion}`), path);
    assert.match(body, new RegExp(`app\\.js\\?v=${escapedVersion}`), path);
    assert.match(body, new RegExp(`id="header-version"[^>]*>${escapedHeader}<`), path);
    assert.doesNotMatch(body, /id="remote-version-footer"/, `${path} must not mount permanent bottom version footer`);
    assert.match(body, new RegExp(`id="drawer-version"[^>]*>${escapedFooter}<`), path);
    assert.match(body, /id="drawer-reload"[^>]*hidden/, `${path} reload button must stay hidden until update detected`);
  }

  for (const asset of [
    '/manifest.webmanifest',
    '/favicon.svg',
    '/apple-touch-icon.png',
    '/icon-192.png',
    '/icon-512.png',
    '/home.css',
    '/home.js',
    '/style.css',
    '/app.js',
    '/device-auth.js',
    '/caption.js',
    '/haptics.js',
    '/trackpad.js',
    '/ui-state.js',
    '/pcm.js',
    '/pcm-worklet.js',
    '/room.js',
    '/lan.js',
  ]) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${asset}`), env);
    assert.equal(res.status, 200, asset);
  }

  const headers = readFileSync(new URL('../public/_headers', import.meta.url), 'utf8');
  assert.match(headers, /Referrer-Policy:\s*no-referrer/);
  assert.match(headers, /Permissions-Policy:.*microphone=\(self\).*screen-wake-lock=\(self\).*fullscreen=\(self\)/);
  assert.match(headers, /\/manifest\.webmanifest\s*\n\s*Content-Type:\s*application\/manifest\+json/i);
});

test('extractHostScreen validates host-info screenWidth and screenHeight', () => {
  assert.deepEqual(
    extractHostScreen({ type: 'host-info', screenWidth: 2560, screenHeight: 1440 }),
    { width: 2560, height: 1440 },
  );
  assert.deepEqual(
    extractHostScreen({ type: 'host-info', screenWidth: 3840.4, screenHeight: 2160.2 }),
    { width: 3840, height: 2160 },
  );
  assert.equal(extractHostScreen({ type: 'host-info', screenWidth: 100, screenHeight: 1080 }), null);
  assert.equal(extractHostScreen({ type: 'host-info', screenWidth: 2560 }), null);
  assert.equal(extractHostScreen({ type: 'other', screenWidth: 2560, screenHeight: 1440 }), null);
});

test('cluster protocol parsers and switch-host builder sanitize payloads and hide bar for single host', () => {
  const single = parseClusterStateMessage({
    type: 'cluster-state',
    enabled: true,
    activeHostId: 'mac-1',
    hosts: [{ id: 'mac-1', name: 'Studio Mac', os: 'darwin', online: true, width: 2560, height: 1440, x: 0, y: 0 }],
  });
  assert.equal(shouldShowClusterBar(single), false, 'single host must keep cluster bar hidden');
  assert.equal(getActiveClusterHost(single).os, 'macos');

  const multi = parseClusterStateMessage({
    type: 'cluster-state',
    enabled: true,
    activeHostId: 'win-2',
    hosts: [
      { id: 'mac-1', name: 'MacBook Pro\u202e', os: 'macOS', online: true, width: 2560, height: 1440, x: 0, y: 0, azimuthDeg: -15.44 },
      { id: 'win-2', name: 'Workstation', os: 'win32', online: true, width: 3840, height: 2160, x: 2560, y: 0, azimuthDeg: 18 },
      { id: 'win-2', name: 'Duplicate', os: 'windows', online: false, width: 1920, height: 1080 },
      { id: 'bad id with space', name: 'Invalid' },
      { id: 'linux-3', name: 'DevBox', os: 'linux', online: false, width: 1920, height: 1080 },
    ],
  });
  assert.equal(shouldShowClusterBar(multi), true);
  assert.equal(multi.hosts.length, 3);
  assert.equal(multi.hosts[0].name, 'MacBook Pro');
  assert.equal(multi.hosts[0].azimuthDeg, -15.4);
  assert.equal(multi.hosts[1].os, 'windows');
  assert.equal(getActiveClusterHost(multi).id, 'win-2');
  assert.equal(getActiveClusterHost(multi).width, 3840);

  // Disabled cluster hides bar even when multiple hosts exist.
  assert.equal(shouldShowClusterBar({ ...multi, enabled: false }), false);

  assert.deepEqual(
    parseClusterSwitchMessage({
      type: 'cluster-switch',
      fromHostId: 'mac-1',
      toHostId: 'win-2',
      edge: 'RIGHT',
      reason: 'edge',
    }),
    {
      type: 'cluster-switch',
      fromHostId: 'mac-1',
      toHostId: 'win-2',
      edge: 'right',
      reason: 'edge',
    },
  );
  assert.deepEqual(
    parseClusterSwitchMessage({
      type: 'cluster-switch',
      fromHostId: 'mac-1',
      toHostId: 'win-2',
      edge: 'diagonal',
      reason: 'unknown',
    }),
    {
      type: 'cluster-switch',
      fromHostId: 'mac-1',
      toHostId: 'win-2',
      edge: '',
      reason: '',
    },
  );
  assert.equal(parseClusterSwitchMessage({ type: 'cluster-switch', fromHostId: 'a', toHostId: '' }), null);

  assert.deepEqual(buildSwitchHostMessage('win-2', 'manual'), {
    type: 'switch-host',
    hostId: 'win-2',
    reason: 'manual',
  });
  assert.equal(buildSwitchHostMessage('bad id'), null);
});

test('parseWebVersion and formatWebVersion handle build-date versions and fallback strings', () => {
  assert.deepEqual(parseWebVersion('0.3.001.20261219'), {
    appVersion: '0.3.001',
    buildDate: '20261219',
  });
  assert.deepEqual(parseWebVersion('v0.3.001 (20261219)'), {
    appVersion: '0.3.001',
    buildDate: '20261219',
  });
  assert.deepEqual(parseWebVersion('0.3.001-beta.1.20261219'), {
    appVersion: '0.3.001-beta.1',
    buildDate: '20261219',
  });
  assert.equal(parseWebVersion('20261216.1'), null);
  assert.equal(parseWebVersion(''), null);

  assert.equal(formatWebVersion('0.3.001.20261219'), 'v0.3.001 (20261219)');
  assert.equal(formatWebVersion('0.3.001.20261219', { includeDate: false }), 'v0.3.001');
  assert.equal(formatWebVersion('20261216.1'), 'v20261216.1');
  assert.equal(formatWebVersion(''), '');
});

test('parseSemver and compareSemver handle versions, v-prefixes, prereleases, and invalid strings', () => {
  assert.equal(parseSemver('v1.2.3').normalized, '1.2.3');
  assert.equal(parseSemver('1.4').normalized, '1.4.0');
  assert.equal(parseSemver('2.0.0-beta.2+sha123').normalized, '2.0.0-beta.2');
  assert.equal(parseSemver('not-a-version'), null);
  assert.equal(parseSemver('<script>'), null);
  assert.equal(parseSemver(''), null);

  assert.equal(compareSemver('1.2.3', 'v1.2.3'), 0);
  assert.equal(compareSemver('1.2.3', '1.2.4'), -1);
  assert.equal(compareSemver('1.10.0', '1.9.9'), 1);
  assert.equal(compareSemver('2.0.0', '1.99.99'), 1);
  assert.equal(compareSemver('1.2.0-beta.1', '1.2.0'), -1);
  assert.equal(compareSemver('1.2.0', '1.2.0-beta.1'), 1);
  assert.equal(compareSemver('1.2.0-beta.2', '1.2.0-beta.10'), -1);
  assert.equal(compareSemver('1.2.0-alpha.1', '1.2.0-beta.1'), -1);
  assert.equal(compareSemver('bad', '1.0.0'), null);
});

test('parseHealthPayload and deriveHostCompatNotice detect outdated desktop app and background update-ready state', () => {
  // Gracefully handles missing optional fields in /api/health.
  assert.deepEqual(parseHealthPayload({ ok: true, version: '20261214.4' }), {
    version: '20261214.4',
    minAppVersion: '',
    minHostProtocol: 0,
  });
  assert.deepEqual(
    parseHealthPayload({ ok: true, version: '20261215.1', minAppVersion: 'v1.4.0', minHostProtocol: 3 }),
    { version: '20261215.1', minAppVersion: '1.4.0', minHostProtocol: 3 },
  );
  assert.deepEqual(
    extractHostVersionInfo({ type: 'host-info', appVersion: 'v1.3.2', protocolVersion: 2, updateReadyVersion: 'v1.5.0' }),
    { appVersion: '1.3.2', protocolVersion: 2, updateReadyVersion: '1.5.0' },
  );

  // Disconnected -> always hidden.
  assert.equal(
    deriveHostCompatNotice({
      connected: false,
      hostInfo: { type: 'host-info', appVersion: '1.0.0', protocolVersion: 1 },
      health: { minAppVersion: '2.0.0', minHostProtocol: 2 },
    }).visible,
    false,
  );

  // Protocol older than minHostProtocol -> warn banner.
  const protoOld = deriveHostCompatNotice({
    connected: true,
    hostInfo: { type: 'host-info', appVersion: '1.5.0', protocolVersion: 1 },
    health: { minHostProtocol: 2 },
  });
  assert.equal(protoOld.visible, true);
  assert.equal(protoOld.kind, 'outdated');
  assert.equal(protoOld.tone, 'warn');
  assert.equal(protoOld.text, '电脑端 Mypeless 版本过旧，部分功能或连接可能不可用，请在电脑端更新 App');

  // App semver older than minAppVersion -> warn banner.
  const appOld = deriveHostCompatNotice({
    connected: true,
    hostInfo: { type: 'host-info', appVersion: '1.3.9', protocolVersion: 2 },
    health: { minAppVersion: '1.4.0', minHostProtocol: 2 },
  });
  assert.equal(appOld.visible, true);
  assert.equal(appOld.kind, 'outdated');
  assert.equal(appOld.tone, 'warn');

  // Up-to-date host with updateReadyVersion -> info banner with vX.Y.Z copy.
  const ready = deriveHostCompatNotice({
    connected: true,
    hostInfo: { type: 'host-info', appVersion: '1.4.0', protocolVersion: 2, updateReadyVersion: 'v1.5.2' },
    health: { minAppVersion: '1.4.0', minHostProtocol: 2 },
  });
  assert.equal(ready.visible, true);
  assert.equal(ready.kind, 'update-ready');
  assert.equal(ready.tone, 'info');
  assert.equal(ready.text, '电脑端新版本 v1.5.2 已后台下载完成，请在电脑上重启更新');

  // Up-to-date host without pending update -> hidden.
  const ok = deriveHostCompatNotice({
    connected: true,
    hostInfo: { type: 'host-info', appVersion: '1.4.0', protocolVersion: 2 },
    health: { minAppVersion: '1.4.0', minHostProtocol: 2 },
  });
  assert.equal(ok.visible, false);
});

test('deriveWebUpdateBanner controls main-page banner visibility, dismissal, and drawer fallback', () => {
  const same = deriveWebUpdateBanner({ currentVersion: '20261214.4', remoteVersion: '20261214.4' });
  assert.equal(same.available, false);
  assert.equal(same.showBanner, false);
  assert.equal(same.showDrawerReload, false);

  const newer = deriveWebUpdateBanner({ currentVersion: '20261214.4', remoteVersion: '20261215.1' });
  assert.equal(newer.available, true);
  assert.equal(newer.showBanner, true);
  assert.equal(newer.showDrawerReload, true);
  assert.equal(newer.label, '发现新版网页 · 点击刷新');

  // Dismissing current remoteVersion hides main banner while keeping drawer fallback visible.
  const dismissed = deriveWebUpdateBanner({
    currentVersion: '20261214.4',
    remoteVersion: '20261215.1',
    dismissedVersion: '20261215.1',
  });
  assert.equal(dismissed.available, true);
  assert.equal(dismissed.showBanner, false);
  assert.equal(dismissed.showDrawerReload, true);

  // Even newer version re-shows main banner.
  const evenNewer = deriveWebUpdateBanner({
    currentVersion: '20261214.4',
    remoteVersion: '20261215.2',
    dismissedVersion: '20261215.1',
  });
  assert.equal(evenNewer.showBanner, true);
});

test('createKeyRepeater fires immediately, accelerates while held, and stops cleanly on release or rejection', () => {
  assert.equal(keyRepeatIntervalMs(0), KEY_REPEAT_STAGE1_INTERVAL_MS);
  assert.equal(keyRepeatIntervalMs(899), KEY_REPEAT_STAGE1_INTERVAL_MS);
  assert.equal(keyRepeatIntervalMs(900), KEY_REPEAT_STAGE2_INTERVAL_MS);
  assert.equal(keyRepeatIntervalMs(1999), KEY_REPEAT_STAGE2_INTERVAL_MS);
  assert.equal(keyRepeatIntervalMs(2000), KEY_REPEAT_STAGE3_INTERVAL_MS);

  let clock = 1000;
  let nextId = 1;
  const timers = new Map();
  const fires = [];
  const states = [];
  let allowFire = true;

  const repeater = createKeyRepeater({
    now: () => clock,
    scheduleTimer(fn, ms) {
      const id = nextId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimer(id) {
      timers.delete(id);
    },
    onFire(_payload, meta) {
      if (!allowFire) return false;
      fires.push(meta);
      return true;
    },
    onStateChange(active) {
      states.push(active);
    },
  });

  // Initial press fires immediately and schedules 380ms initial hold delay.
  assert.equal(repeater.start(), true);
  assert.equal(repeater.isActive(), true);
  assert.deepEqual(fires, [{ initial: true, count: 1 }]);
  assert.deepEqual(states, [true]);
  assert.equal(timers.size, 1);
  const firstEntry = [...timers.entries()][0];
  assert.equal(firstEntry[1].ms, KEY_REPEAT_INITIAL_DELAY_MS);

  // Trigger first repeat after initial delay -> schedules stage 1 (85ms).
  clock += KEY_REPEAT_INITIAL_DELAY_MS;
  timers.delete(firstEntry[0]);
  firstEntry[1].fn();
  assert.deepEqual(fires.at(-1), { initial: false, count: 2 });
  const stage1Entry = [...timers.entries()][0];
  assert.equal(stage1Entry[1].ms, KEY_REPEAT_STAGE1_INTERVAL_MS);

  // Advance past 900ms into stage 2 (50ms).
  clock += 950;
  timers.delete(stage1Entry[0]);
  stage1Entry[1].fn();
  const stage2Entry = [...timers.entries()][0];
  assert.equal(stage2Entry[1].ms, KEY_REPEAT_STAGE2_INTERVAL_MS);

  // Advance past 2000ms into stage 3 (32ms).
  clock += 1100;
  timers.delete(stage2Entry[0]);
  stage2Entry[1].fn();
  const stage3Entry = [...timers.entries()][0];
  assert.equal(stage3Entry[1].ms, KEY_REPEAT_STAGE3_INTERVAL_MS);

  // Release clears pending timer and updates state.
  assert.equal(repeater.stop(), true);
  assert.equal(repeater.isActive(), false);
  assert.equal(timers.size, 0);
  assert.deepEqual(states, [true, false]);

  // Rejected initial fire does not arm repeat timer.
  allowFire = false;
  assert.equal(repeater.start(), false);
  assert.equal(repeater.isActive(), false);
  assert.equal(timers.size, 0);

  // Expanded delete panel wires hold-to-repeat on word/line/forward delete and atomic clear.
  const html = readFileSync(new URL('../public/mic.html', import.meta.url), 'utf8');
  assert.match(html, /id="micro-delete"/);
  assert.match(html, /data-remote-key="backspace" data-remote-mods="opt" data-key-repeat="true"/);
  assert.match(html, /data-remote-key="backspace" data-remote-mods="cmd" data-key-repeat="true"/);
  assert.match(html, /data-remote-key="delete" data-key-repeat="true"/);
  assert.match(html, /data-delete-clear="true"/);

  // Two-level micro-strip invariant: sub-rows render ABOVE #micro-main so primary buttons never jump under the thumb,
  // and #micro-delete has no duplicate plain backspace key.
  const subDeleteIdx = html.indexOf('id="micro-delete"');
  const subSpacesIdx = html.indexOf('id="micro-spaces"');
  const subMediaIdx = html.indexOf('id="micro-media"');
  const mainRowIdx = html.indexOf('id="micro-main"');
  assert.ok(subDeleteIdx > 0 && subSpacesIdx > 0 && subMediaIdx > 0 && mainRowIdx > 0);
  assert.ok(subDeleteIdx < mainRowIdx && subSpacesIdx < mainRowIdx && subMediaIdx < mainRowIdx,
    'all micro sub-rows must sit above #micro-main');
  const deleteRowMarkup = html.slice(subDeleteIdx, mainRowIdx);
  assert.doesNotMatch(deleteRowMarkup, /id="key-delete-char"/, '#micro-delete must not duplicate #key-backspace');

  const appSource = readFileSync(new URL('../public/app.js', import.meta.url), 'utf8');
  assert.match(appSource, /microMainEl\.hidden\s*=\s*false/, '#micro-main must never be hidden when expanding sub-rows');

  // Dynamic expanding right-edge scroll strip CSS invariant.
  const css = readFileSync(new URL('../public/style.css', import.meta.url), 'utf8');
  assert.match(css, /\.trackpad\[data-edge-scroll="true"\]\s+\.trackpad-edge\s*\{[^}]*width:\s*72px/s);
});

test('saved host LAN probing degrades gracefully under HTTPS mixed content and sorts reachable hosts first', async () => {
  const idA = 'a'.repeat(32);
  const idB = 'b'.repeat(32);
  const idC = 'c'.repeat(32);
  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
  };

  const saved = upsertSavedHost(storage, {
    id: idA,
    hostName: 'studio.local',
    ip: '192.168.1.20',
    computePort: 48123,
    updatedAt: 100,
  });
  assert.equal(saved[0].computePort, 48123);

  // HTTPS page probing plain HTTP LAN IP degrades to unverified without invoking fetch (avoids mixed-content errors).
  assert.equal(isMixedContentTarget('https:', '192.168.1.20'), true);
  assert.equal(isMixedContentTarget('http:', '192.168.1.20'), false);
  assert.equal(isMixedContentTarget('https:', '127.0.0.1'), false);

  let fetchCalls = 0;
  const httpsRes = await probeSavedHost(
    { id: idA, ip: '192.168.1.20', computePort: 48123 },
    {
      pageProtocol: 'https:',
      fetchImpl: async () => { fetchCalls += 1; return {}; },
    },
  );
  assert.equal(fetchCalls, 0);
  assert.equal(httpsRes.status, 'unverified');
  assert.equal(httpsRes.reason, 'mixed-content');

  // HTTP page probes LAN endpoints non-blockingly and distinguishes online vs offline.
  let t = 1000;
  const progress = [];
  const results = await probeSavedHosts(
    [
      { id: idA, ip: '192.168.1.20', computePort: 48123 },
      { id: idB, ip: '192.168.1.21', computePort: 48124 },
      { id: idC, ip: '192.168.1.22' },
    ],
    {
      pageProtocol: 'http:',
      now: () => t,
      onProgress: r => progress.push(r),
      fetchImpl: async url => {
        if (url.includes('192.168.1.21')) {
          t += 18;
          return { type: 'opaque' };
        }
        throw new TypeError('Failed to fetch');
      },
    },
  );

  assert.equal(progress.length, 3);
  const byId = new Map(results.map(r => [r.id, r]));
  assert.equal(byId.get(idA).status, 'offline');
  assert.equal(byId.get(idB).status, 'online');
  assert.equal(byId.get(idB).latencyMs, 18);
  assert.equal(byId.get(idC).status, 'unverified');
  assert.equal(byId.get(idC).reason, 'no-port');

  // Sorting places currentId first (when provided), then online -> unverified -> offline.
  const sorted = sortSavedHostsWithProbe(
    [{ id: idA }, { id: idC }, { id: idB }],
    byId,
    idA,
  );
  assert.deepEqual(sorted.map(item => item.id), [idA, idB, idC]);
});

test('voice guide controller shows one-time 3.5s intro, dismisses on touch, persists in localStorage, and nudges tap once', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
  };

  assert.equal(getVoiceCopy('zh-CN').idleTitle, '按住说话');
  assert.equal(getVoiceCopy('zh-CN').idleSub, '轻点持续听写');
  assert.equal(getVoiceCopy('en-US').idleTitle, 'Hold to talk');
  assert.equal(getVoiceCopy('en-US').idleSub, 'Tap for hands-free');

  const guide = createVoiceGuideController({ storage, lang: 'zh-CN' });
  assert.equal(guide.maybeShowIntro({ eligible: true }), true);
  assert.equal(guide.getSnapshot().visible, true);
  assert.equal(guide.getSnapshot().kind, 'intro');
  assert.equal(guide.getSnapshot().text, '按住松手即发 · 轻点持续说话');
  assert.equal(readVoiceGuideState(storage).seen, true);

  context.mock.timers.tick(VOICE_GUIDE_DURATION_MS);
  assert.equal(guide.getSnapshot().visible, false);
  assert.equal(guide.maybeShowIntro({ eligible: true }), false);

  const reloaded = createVoiceGuideController({ storage, lang: 'zh-CN' });
  assert.equal(reloaded.maybeShowIntro({ eligible: true }), false);

  store.clear();
  const guide2 = createVoiceGuideController({ storage, lang: 'zh-CN' });
  assert.equal(guide2.maybeShowIntro({ eligible: true }), true);
  assert.equal(guide2.dismiss(), true);
  assert.equal(guide2.getSnapshot().visible, false);

  guide2.recordUsage('hold');
  guide2.recordUsage('hold');
  assert.equal(guide2.getSnapshot().visible, false);
  guide2.recordUsage('hold');
  assert.equal(guide2.getSnapshot().visible, true);
  assert.equal(guide2.getSnapshot().kind, 'nudge');
  assert.equal(guide2.getSnapshot().text, '轻点一下即可免持持续说话');
  context.mock.timers.tick(VOICE_GUIDE_NUDGE_DURATION_MS);
  assert.equal(guide2.getSnapshot().visible, false);

  guide2.recordUsage('hold');
  assert.equal(guide2.getSnapshot().visible, false);
  guide2.recordUsage('tap');
  assert.equal(guide2.isSettled(), false);
  guide2.recordUsage('tap');
  assert.equal(guide2.isSettled(), true);

  const broken = { getItem() { throw new Error('denied'); }, setItem() { throw new Error('quota'); } };
  assert.equal(readVoiceGuideState(broken).seen, false);
  assert.equal(writeVoiceGuideState(broken, { seen: true }), false);
  assert.equal(VOICE_GUIDE_KEY, 'mypeless.voiceGuide');
});
