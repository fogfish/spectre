const HEAD = 44 // the server writes canonical headers

/** Random access to a 16 bit WAV behind a URL or in a Blob. */
export class Wav {
  constructor(src) { this.src = src }

  async #bytes(from, to) {
    if (this.src instanceof Blob) return { raw: await this.src.slice(from, to).arrayBuffer(), size: this.src.size }
    const r = await fetch(this.src, { headers: { Range: `bytes=${from}-${to - 1}` }, cache: 'no-store' })
    if (r.status !== 206) throw new Error(`audio: unexpected status ${r.status}`)
    return { raw: await r.arrayBuffer(), size: +r.headers.get('Content-Range').split('/')[1] }
  }

  open() {
    return this.opened ??= this.#bytes(0, HEAD).then(({ raw, size }) => {
      const v = new DataView(raw)
      this.channels = v.getUint16(22, true)
      this.rate = v.getUint32(24, true)
      // Not from the header: its 32 bit size overflows in very long recordings.
      this.frames = Math.floor((size - HEAD) / (2 * this.channels))
    })
  }

  /** Samples of frames [from, to) by channel; silence outside of the recording. */
  async read(from, to) {
    const n = this.channels, out = Array.from({ length: n }, () => new Float32Array(to - from))
    const a = Math.max(0, from), b = Math.min(this.frames, to)
    if (a >= b) return out
    const v = new DataView((await this.#bytes(HEAD + a * 2 * n, HEAD + b * 2 * n)).raw)
    for (let c = 0; c < n; c++) for (let i = a; i < b; i++) out[c][i - from] = v.getInt16(((i - a) * n + c) * 2, true) / 32768
    return out
  }
}

/**
 * Which position of the recording sounds at which time of the audio clock.
 * Each run begins at clock time t and position p, and is valid until end.
 */
export class Timeline {
  runs = []

  add(t, p, speed) { this.runs = [...this.runs.slice(-7), { t, p, speed, end: Infinity }] }

  /** Nothing of the current run sounds after the clock time t. */
  cut(t) {
    const r = this.runs.at(-1)
    if (r) r.end = Math.min(r.end, Math.max(r.t, t))
  }

  clear() { this.runs = [] }

  /** Position at clock time t, or null after the last run. In a gap the next run waits. */
  at(t) {
    const i = this.runs.findLastIndex(r => r.t <= t)
    if (i < 0) return this.runs[0]?.p ?? null
    const r = this.runs[i]
    return t < r.end ? r.p + (t - r.t) * r.speed : this.runs[i + 1]?.p ?? null
  }
}
