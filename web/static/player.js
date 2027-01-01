import { design, taps } from './filter.js'

const SWAP = 0.03 // crossfade, seconds

/**
 * Streams audio through an FIR filter. Two convolvers take turns: the idle one
 * receives the new filter, is given time to fill its history, then fades in.
 */
export class Player {
  constructor() {
    this.audio = new Audio()
    this.audio.preload = 'auto'
    this.pass = null // null: everything is audible
    this.volume = 1
    this.busy = false
    this.dirty = false
    this.offset = 0 // position in the recording where the file begins
  }

  load(url, offset = 0) {
    this.audio.pause()
    this.audio.src = url
    this.offset = offset
  }

  #start() {
    if (this.ctx) return
    const ctx = this.ctx = new AudioContext({ latencyHint: 'interactive' })
    const src = ctx.createMediaElementSource(this.audio)
    this.out = ctx.createGain()
    this.out.gain.value = this.volume
    this.out.connect(ctx.destination)
    this.units = [0, 1].map(i => {
      const conv = new ConvolverNode(ctx, { disableNormalization: true })
      const gain = new GainNode(ctx, { gain: i ? 0 : 1 })
      src.connect(conv).connect(gain).connect(this.out)
      return { conv, gain }
    })
    this.active = 0
    this.units[0].conv.buffer = this.#filter()
    this.dirty = false
  }

  #filter() {
    const rate = this.ctx.sampleRate
    const h = design(this.pass ?? [[0, rate / 2]], rate)
    const buf = new AudioBuffer({ length: h.length, sampleRate: rate, numberOfChannels: 1 })
    buf.copyToChannel(h, 0)
    return buf
  }

  setPass(pass) {
    this.pass = pass
    this.dirty = true
    this.#swap()
  }

  #swap() {
    if (!this.ctx || this.busy || !this.dirty) return
    this.dirty = false
    this.busy = true
    const from = this.units[this.active], to = this.units[1 - this.active]
    to.conv.buffer = this.#filter()
    const at = this.ctx.currentTime + taps(this.ctx.sampleRate) / this.ctx.sampleRate + 0.02
    for (const [u, a, b] of [[from, 1, 0], [to, 0, 1]]) {
      u.gain.gain.cancelScheduledValues(0)
      u.gain.gain.setValueAtTime(a, at)
      u.gain.gain.linearRampToValueAtTime(b, at + SWAP)
    }
    this.active = 1 - this.active
    setTimeout(() => { this.busy = false; this.#swap() }, (at + SWAP - this.ctx.currentTime) * 1000 + 20)
  }

  setVolume(v) {
    this.volume = v
    if (this.out) this.out.gain.setTargetAtTime(v, this.ctx.currentTime, 0.01)
  }

  get playing() { return !this.audio.paused && !this.audio.ended }

  async play() {
    this.#start()
    await this.ctx.resume()
    await this.audio.play()
  }

  pause() { this.audio.pause() }

  seek(t) { this.audio.currentTime = Math.max(0, t - this.offset) }

  /** Position of the source, without delays. */
  get time() { return this.audio.currentTime + this.offset }

  /** Position heard now: the source is ahead by the filter and output delay. */
  get position() {
    const t = this.time
    if (!this.playing || !this.ctx) return t
    const delay = (taps(this.ctx.sampleRate) - 1) / 2 / this.ctx.sampleRate + (this.ctx.outputLatency || 0)
    return Math.max(this.offset, t - delay * this.audio.playbackRate)
  }
}
