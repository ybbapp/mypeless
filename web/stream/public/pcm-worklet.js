import { PCMEncoder } from './pcm.js';

class PCMProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.enabled = true;
    this.encoder = new PCMEncoder(sampleRate, frame => this.port.postMessage(frame, [frame]));
    this.port.onmessage = ({ data }) => {
      this.enabled = data.enabled;
      this.encoder.reset();
    };
  }

  process(inputs) {
    if (this.enabled) this.encoder.push(inputs[0]);
    return true;
  }
}

registerProcessor('pcm16', PCMProcessor);
