import assert from 'node:assert/strict';
import test from 'node:test';
import { FRAME_BYTES, PCMEncoder } from '../public/pcm.js';

for (const rate of [16000, 44100, 48000]) {
  test('resamples ' + rate + ' Hz in irregular chunks to 20 ms mono PCM16LE', () => {
    const frames = [];
    const encoder = new PCMEncoder(rate, frame => frames.push(frame));
    for (let offset = 0; offset < rate; offset += 127) {
      const length = Math.min(127, rate - offset);
      encoder.push([new Float32Array(length).fill(-1), new Float32Array(length)]);
    }
    assert.equal(frames.length, 50);
    for (const frame of frames) {
      assert.equal(frame.byteLength, FRAME_BYTES);
      const view = new DataView(frame);
      for (let i = 0; i < FRAME_BYTES; i += 2) assert.equal(view.getInt16(i, true), -16384);
    }
  });
}

test('reset discards an unfinished frame and clipping preserves Int16 bounds', () => {
  const frames = [];
  const encoder = new PCMEncoder(16000, frame => frames.push(frame));
  encoder.push([new Float32Array(319).fill(1)]);
  encoder.reset();
  encoder.push([new Float32Array(320).fill(2)]);
  assert.equal(frames.length, 1);
  assert.equal(new DataView(frames[0]).getInt16(0, true), 32767);
  encoder.push([new Float32Array(320).fill(-2)]);
  assert.equal(new DataView(frames[1]).getInt16(0, true), -32768);
});

