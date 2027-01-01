// Change of speed with preserved pitch (WSOLA): frames of the input overlap at a
// fixed output hop, each shifted a little to continue the waveform before it.

export class Stretch {
  /** Starts at the input frame pos; speed is input time per output time. */
  constructor(rate, speed, pos) {
    this.hop = Math.round(rate * 0.02)
    this.tol = Math.round(rate * 0.01)
    this.step = Math.max(1, Math.round(rate / 12000)) // coarse search grid
    this.speed = speed
    this.pos = pos
    this.k = 0
    this.last = pos - this.hop // start of the previous frame
  }

  // The centre of a frame, not its start, belongs to the nominal position.
  #start(k) { return Math.round(this.pos + (k + 1) * this.hop * this.speed) - this.hop }

  /** Input frames [from, to) needed by the next n hops. */
  range(n) {
    const a = this.#start(this.k), b = this.#start(this.k + n - 1)
    return [Math.min(this.last + this.hop, a - this.tol), Math.max(this.last, b + this.tol) + 2 * this.hop]
  }

  /** Makes n hops of output from channels x, whose first frame is base. */
  process(x, base, n) {
    const { hop } = this, out = x.map(() => new Float32Array(n * hop))
    for (let j = 0; j < n; j++, this.k++) {
      const old = this.last + hop - base // what would follow without a change
      const at = this.#match(x, old, this.#start(this.k) - base)
      x.forEach((c, i) => {
        for (let m = 0; m < hop; m++) {
          const w = Math.sin(Math.PI / 2 * (m + 0.5) / hop) ** 2
          out[i][j * hop + m] = c[old + m] * (1 - w) + c[at + m] * w
        }
      })
      this.last = at + base
    }
    return out
  }

  /** The start near mid whose waveform is the most similar to the one at old. */
  #match(x, old, mid) {
    const { hop, tol, step } = this
    const score = (at, by) => {
      let dot = 0, pow = 1e-9
      for (const c of x) for (let m = 0; m < hop; m += by) { dot += c[old + m] * c[at + m]; pow += c[at + m] ** 2 }
      return dot / Math.sqrt(pow)
    }
    let best = mid, top = score(mid, step)
    const scan = (from, to, by, grid) => {
      for (let at = from; at <= to; at += by) {
        const s = score(at, grid)
        if (s > top) { top = s; best = at }
      }
    }
    scan(mid - tol, mid + tol, step, step)
    if (step > 1) {
      const near = best
      top = score(near, 1)
      scan(Math.max(mid - tol, near - step), Math.min(mid + tol, near + step), 1, 1)
    }
    return best
  }
}
