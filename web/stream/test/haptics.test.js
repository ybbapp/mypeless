import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  HAPTICS_PREF_KEY,
  HAPTIC_PATTERNS,
  createHapticsController,
  readHapticsPref,
  writeHapticsPref,
} from '../public/haptics.js';

test('haptics preference defaults to enabled, persists safely, and tolerates storage errors', () => {
  assert.equal(HAPTICS_PREF_KEY, 'mypeless.hapticsEnabled');
  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
  };

  assert.equal(readHapticsPref(storage), true);
  assert.equal(writeHapticsPref(storage, false), true);
  assert.equal(store.get(HAPTICS_PREF_KEY), '0');
  assert.equal(readHapticsPref(storage), false);
  assert.equal(writeHapticsPref(storage, true), true);
  assert.equal(store.get(HAPTICS_PREF_KEY), '1');
  assert.equal(readHapticsPref(storage), true);

  store.set(HAPTICS_PREF_KEY, 'false');
  assert.equal(readHapticsPref(storage), false);
  store.set(HAPTICS_PREF_KEY, 'true');
  assert.equal(readHapticsPref(storage), true);

  const throwingStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.equal(readHapticsPref(throwingStorage), true);
  assert.equal(readHapticsPref(null), true);
  assert.equal(writeHapticsPref(throwingStorage, false), false);
});

test('haptics controller prioritizes native bridge over navigator.vibrate and always emits visual cue', () => {
  const nativeCalls = [];
  const vibrateCalls = [];
  const visualCues = [];
  let t = 1000;

  let bridge = (cue, style) => { nativeCalls.push({ cue, style }); };
  const ctrl = createHapticsController({
    enabled: true,
    getNativeBridge: () => bridge,
    vibrate: pattern => {
      vibrateCalls.push(pattern);
      return true;
    },
    onVisualCue: info => visualCues.push(info),
    now: () => t,
  });

  // 1. Native bridge takes priority over vibrate.
  const r1 = ctrl.hostSwitch();
  assert.equal(r1.fired, true);
  assert.equal(r1.channel, 'native');
  assert.equal(r1.cue, 'host-switch');
  assert.deepEqual(nativeCalls, [{ cue: 'host-switch', style: 'success' }]);
  assert.equal(vibrateCalls.length, 0);
  assert.equal(visualCues.length, 1);
  assert.equal(visualCues[0].cue, 'host-switch');
  assert.equal(visualCues[0].channel, 'native');

  // 2. Object bridge with .trigger() also works.
  nativeCalls.length = 0;
  bridge = { trigger: (cue, style) => nativeCalls.push({ trigger: true, cue, style }) };
  t += 100;
  const r2 = ctrl.dragStart();
  assert.equal(r2.channel, 'native');
  assert.deepEqual(nativeCalls, [{ trigger: true, cue: 'drag-start', style: 'rigid' }]);

  // 3. Without native bridge, falls back to navigator.vibrate waveform.
  bridge = null;
  t += 100;
  const r3 = ctrl.hostSwitch();
  assert.equal(r3.fired, true);
  assert.equal(r3.channel, 'vibrate');
  assert.deepEqual(vibrateCalls, [[10, 24, 14]]);
  assert.equal(visualCues.at(-1).channel, 'vibrate');

  // 4. Without vibrate (e.g. iOS Safari), gracefully falls back to visual-only and still emits onVisualCue.
  const iosVisuals = [];
  const iosCtrl = createHapticsController({
    enabled: true,
    getNativeBridge: () => null,
    vibrate: () => false,
    onVisualCue: info => iosVisuals.push(info),
    now: () => (t += 100),
  });
  const r4 = iosCtrl.tapLight();
  assert.equal(r4.fired, true);
  assert.equal(r4.channel, 'visual-only');
  assert.equal(iosVisuals.length, 1);
  assert.equal(iosVisuals[0].cue, 'tap-light');
});

test('all 10 semantic haptic methods work, honor setEnabled toggle, and throttle rapid identical ticks', () => {
  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
  };
  const vibrated = [];
  const visuals = [];
  let t = 500;

  const ctrl = createHapticsController({
    storage,
    getNativeBridge: () => null,
    vibrate: pattern => {
      vibrated.push(pattern);
      return true;
    },
    onVisualCue: info => visuals.push(info.cue),
    now: () => t,
  });

  const methods = [
    'tapLight',
    'impactMedium',
    'selectionTick',
    'dragStart',
    'appSwitchStart',
    'appSwitchStep',
    'edgeBump',
    'hostSwitch',
    'voiceStart',
    'voiceCommit',
  ];

  for (const name of methods) {
    t += 100;
    const res = ctrl[name]();
    assert.equal(res.fired, true, `${name} should fire`);
    assert.equal(res.cue, HAPTIC_PATTERNS[name].cue);
  }
  assert.equal(vibrated.length, methods.length);
  assert.equal(visuals.length, methods.length);

  // Rapid identical normal tick within minIntervalMs is throttled; high-priority cue bypasses throttle.
  const before = vibrated.length;
  t += 100;
  assert.equal(ctrl.selectionTick().fired, true);
  t += 5;
  assert.equal(ctrl.selectionTick().channel, 'throttled');
  assert.equal(ctrl.hostSwitch().fired, true);
  assert.equal(vibrated.length, before + 2);

  // Turning haptics off persists and suppresses all triggers.
  ctrl.setEnabled(false);
  assert.equal(ctrl.isEnabled(), false);
  assert.equal(readHapticsPref(storage), false);
  const countWhileOff = vibrated.length;
  t += 100;
  assert.equal(ctrl.impactMedium().channel, 'disabled');
  assert.equal(ctrl.voiceStart().channel, 'disabled');
  assert.equal(vibrated.length, countWhileOff);

  // Turning back on restores haptics.
  ctrl.setEnabled(true);
  assert.equal(ctrl.isEnabled(), true);
  assert.equal(readHapticsPref(storage), true);
  t += 100;
  assert.equal(ctrl.voiceCommit().fired, true);
});

test('haptics.js preserves strict CSP safety', () => {
  const src = readFileSync(new URL('../public/haptics.js', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /\.style\./, 'haptics.js must not mutate .style.');
  assert.doesNotMatch(src, /\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'haptics.js must never inject HTML');
});
