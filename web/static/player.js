import { design, taps } from './filter.js'
import { Stretch } from './stretch.js'
import { Timeline, Wav } from './wav.js'

const SWAP = 0.03 // crossfade of filters, seconds
const AHEAD = 3 // seconds scheduled in advance; timers of hidden tabs fire once per second
const LEAD = 0.02 // from a command to its first sample
const FADE = 0.005 // against clicks where the sound is cut

/**
 * Schedules samples on the audio clock, so that the position heard is known
 * exactly, and filters them. Two convolvers take turns: the idle one receives
 * the new filter, is given time to fill its history, then fades in.
 *
 * Events: play, pause, seeked, ended, error.
 */
export class Player extends EventTarget {
  #speed = 1
  #at = 0 // position when nothing is scheduled, seconds from the start of the file
  #run = null // what is being scheduled
  #line = new Timeline()

  constructor() {
    super()
    this.playing = false
    this.pass = null // null: everything is audible
    this.volume = 1
    this.busy = false
    this.dirty = false
    this.offset = 0 // position in the recording where the file begins
  }

  /** Takes a 16 bit WAV, a URL or a Blob, of the given sample rate. */
  load(src, rate = 0, offset = 0) {
    this.#stop()
    this.#line.clear()
    this.playing = false
    this.wav = src ? new Wav(src) : null
    this.rate = rate
    this.offset = offset
    this.#at = 0
  }

  #emit(name) { queueMicrotask(() => this.dispatchEvent(new Event(name))) }

  // The context has the rate of the recording: blocks join without resampling.
  #start() {
    if (this.ctx && this.made === this.rate) return
    this.ctx?.close()
    this.made = this.rate
    const options = { latencyHint: 'interactive' }
    let ctx
    try { ctx = new AudioContext({ ...options, sampleRate: this.rate }) } catch { ctx = new AudioContext(options) }
    this.ctx = ctx
    this.#line.clear()
    this.input = ctx.createGain()
    this.out = ctx.createGain()
    this.out.gain.value = this.volume
    this.out.connect(ctx.destination)
    this.units = [0, 1].map(i => {
      const conv = new ConvolverNode(ctx, { disableNormalization: true })
      const gain = new GainNode(ctx, { gain: i ? 0 : 1 })
      this.input.connect(conv).connect(gain).connect(this.out)
      return { conv, gain }
    })
    this.active = 0
    this.units[0].conv.buffer = this.#filter()
    this.busy = false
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
    const ctx = this.ctx
    setTimeout(() => { if (ctx === this.ctx) { this.busy = false; this.#swap() } }, (at + SWAP - this.ctx.currentTime) * 1000 + 20)
  }

  setVolume(v) {
    this.volume = v
    if (this.out) this.out.gain.setTargetAtTime(v, this.ctx.currentTime, 0.01)
  }

  get speed() { return this.#speed }

  set speed(v) {
    if (v === this.#speed) return
    this.#at = this.time - this.offset
    this.#speed = v
    if (this.playing) this.#begin()
  }

  async play() {
    if (this.playing || !this.wav) return
    const wav = this.wav
    this.playing = true
    this.#emit('play')
    try {
      this.#start()
      await this.ctx.resume()
    } catch (err) {
      if (wav === this.wav) this.pause()
      throw err
    }
    if (this.playing && wav === this.wav && !this.#run) this.#begin()
  }

  pause() {
    if (!this.playing) return
    this.#at = this.time - this.offset
    this.#stop()
    this.playing = false
    this.#emit('pause')
  }

  seek(t) {
    this.#at = Math.max(0, t - this.offset)
    if (this.#run) this.#begin()
    else if (!this.playing) this.#line.clear()
    this.#emit('seeked')
  }

  #stop() {
    const run = this.#run
    if (!run) return
    this.#run = null
    clearTimeout(run.timer)
    const now = this.ctx.currentTime
    this.#line.cut(now)
    run.gain.gain.cancelScheduledValues(now)
    run.gain.gain.setTargetAtTime(0, now, FADE / 4)
    for (const n of run.nodes) n.stop(now + 2 * FADE)
    setTimeout(() => run.gain.disconnect(), 200)
  }

  /** Plays from #at; what was scheduled before is dropped. */
  #begin() {
    this.#stop()
    const gain = new GainNode(this.ctx)
    gain.connect(this.input)
    this.#run = { gain, nodes: new Set(), next: null, pos: null, timer: 0 }
    this.#pump(this.#run)
  }

  async #pump(run) {
    const { ctx, wav } = this
    try {
      await wav.open()
      while (run === this.#run) {
        const rate = wav.rate
        if (run.pos === null) {
          run.pos = Math.min(wav.frames, Math.round(this.#at * rate))
          if (this.#speed !== 1) run.stretch = new Stretch(rate, this.#speed, run.pos)
        }
        if (run.pos >= wav.frames) return this.#finish(run)
        if (run.next !== null && run.next / rate > ctx.currentTime + AHEAD) break
        const from = run.pos, size = run.next === null ? 0.2 : 1 // a short block starts sooner
        let x
        if (run.stretch) {
          const s = run.stretch, left = Math.ceil((wav.frames - from) / (s.hop * s.speed))
          const n = Math.min(left, Math.round(size * rate / s.hop)), [a, b] = s.range(n)
          x = await wav.read(a, b)
          if (run !== this.#run) return
          x = s.process(x, a, n)
          run.pos = s.pos + s.k * s.hop * s.speed
        } else {
          run.pos = Math.min(wav.frames, from + Math.round(size * rate))
          x = await wav.read(from, run.pos)
          if (run !== this.#run) return
        }
        this.#schedule(run, x, from / rate)
      }
      if (run === this.#run) run.timer = setTimeout(() => this.#pump(run), 250)
    } catch {
      if (run !== this.#run) return
      this.pause()
      this.#emit('error')
    }
  }

  /** Appends samples x, which begin at position p of the file. */
  #schedule(run, x, p) {
    const { ctx, wav: { rate } } = this, first = run.next === null
    if (first || run.next / rate < ctx.currentTime) { // the start, or the data came too late
      run.next = Math.ceil((ctx.currentTime + LEAD) * rate)
      this.#line.cut(ctx.currentTime)
      this.#line.add(run.next / rate, p, this.#speed)
    }
    const t = run.next / rate
    if (first && p > 0) {
      run.gain.gain.setValueAtTime(0, t)
      run.gain.gain.linearRampToValueAtTime(1, t + FADE)
    }
    const buffer = new AudioBuffer({ length: x[0].length, numberOfChannels: x.length, sampleRate: rate })
    x.forEach((c, i) => buffer.copyToChannel(c, i))
    const node = new AudioBufferSourceNode(ctx, { buffer })
    node.connect(run.gain)
    node.onended = () => { run.nodes.delete(node); node.disconnect() }
    node.start(t)
    run.nodes.add(node)
    run.next += x[0].length
  }

  /** Everything is scheduled: waits until the end is heard. */
  #finish(run) {
    const end = run.next === null ? 0 : run.next / this.wav.rate + this.#delay
    const left = end - this.ctx.currentTime
    if (left > 0) {
      run.timer = setTimeout(() => { if (run === this.#run) this.#finish(run) }, Math.max(5, left * 1000))
      return
    }
    this.#at = this.wav.frames / this.wav.rate
    this.#stop()
    this.#line.clear()
    this.playing = false
    this.#emit('ended')
  }

  /** From the source to the ear: the filter, then the output device. */
  get #delay() {
    const { sampleRate, outputLatency, baseLatency } = this.ctx
    return (taps(sampleRate) - 1) / 2 / sampleRate + (outputLatency || baseLatency || 0)
  }

  #clamp(p) { return this.offset + Math.min(p, this.wav?.frames ? this.wav.frames / this.wav.rate : Infinity) }

  /** Position of the source, without delays. */
  get time() {
    return this.#clamp((this.#run?.next != null ? this.#line.at(this.ctx.currentTime) : null) ?? this.#at)
  }

  /** Position heard now: the source is ahead by the filter and output delay. */
  get position() {
    if (!this.playing || !this.ctx) return this.time
    return this.#clamp(this.#line.at(this.ctx.currentTime - this.#delay) ?? this.#at)
  }
}
