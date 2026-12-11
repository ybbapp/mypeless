export const PCM_RATE = 16000;
export const FRAME_SAMPLES = 320;
export const FRAME_BYTES = FRAME_SAMPLES * 2;

export class PCMEncoder {
  constructor(inputRate, emit) {
    this.ratio = inputRate / PCM_RATE;
    this.remaining = this.ratio;
    this.emit = emit;
    this.reset();
  }

  reset() {
    this.remaining = this.ratio;
    this.sum = 0;
    this.offset = 0;
    this.frame = new DataView(new ArrayBuffer(FRAME_BYTES));
  }

  push(channels) {
    const count = channels.length;
    if (!count) return;
    for (let i = 0; i < channels[0].length; i++) {
      let sample = 0;
      for (const channel of channels) sample += channel[i];
      sample /= count;
      let width = 1;
      // Integrate each input sample across output boundaries, preserving phase across callbacks.
      while (width >= this.remaining - 1e-10) {
        this.sum += sample * this.remaining;
        width = Math.max(0, width - this.remaining);
        const value = Math.max(-1, Math.min(1, this.sum / this.ratio));
        this.frame.setInt16(this.offset, Math.round(value * (value < 0 ? 32768 : 32767)), true);
        this.offset += 2;
        if (this.offset === FRAME_BYTES) {
          this.emit(this.frame.buffer);
          this.offset = 0;
          this.frame = new DataView(new ArrayBuffer(FRAME_BYTES));
        }
        this.sum = 0;
        this.remaining = this.ratio;
      }
      this.sum += sample * width;
      this.remaining -= width;
    }
  }
}

