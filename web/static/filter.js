// Band selection and the playback filter. Mirrors internal/dsp/fir.go, so that
// an exported file sounds exactly like the playback.

/** Union of ranges, sorted and disjoint. */
export function union(ranges) {
  const out = []
  for (const [lo, hi] of ranges.filter(([a, b]) => b > a).sort((a, b) => a[0] - b[0])) {
    const last = out.at(-1)
    if (last && lo <= last[1]) last[1] = Math.max(last[1], hi)
    else out.push([lo, hi])
  }
  return out
}

/** Ranges of a that are not covered by b. */
export function subtract(a, b) {
  let out = union(a)
  for (const [lo, hi] of union(b)) {
    out = out.flatMap(([x, y]) => [[x, Math.min(y, lo)], [Math.max(x, hi), y]].filter(([p, q]) => q > p))
  }
  return out
}

/** Audible ranges: any solo silences the rest, a mute always wins. */
export function passRanges(nyquist, muted, solo) {
  const base = solo.length ? solo.map(([a, b]) => [Math.max(0, a), Math.min(nyquist, b)]) : [[0, nyquist]]
  return subtract(base, muted)
}

export function isFull(pass, nyquist) {
  return pass.length === 1 && pass[0][0] <= 0 && pass[0][1] >= nyquist
}

/** FIR length: transition width stays near 35 Hz at any rate. */
export function taps(rate) {
  let n = 8192
  for (let r = 50000; r < rate; r *= 2) n *= 2
  return n - 1
}

/** Linear phase Blackman windowed-sinc filter passing the given ranges. */
export function design(pass, rate, n = taps(rate)) {
  const h = new Float32Array(n)
  const mid = (n - 1) / 2
  const nyq = rate / 2
  const edges = pass
    .map(([lo, hi]) => [Math.PI * Math.max(0, lo) / nyq, Math.PI * Math.min(nyq, hi) / nyq])
    .filter(([a, b]) => b > a)
  for (let i = 0; i <= mid; i++) {
    let v = 0
    for (const [a, b] of edges) {
      v += i ? (Math.sin(b * i) - Math.sin(a * i)) / (Math.PI * i) : (b - a) / Math.PI
    }
    const x = 2 * Math.PI * (mid + i + 1) / (n + 1)
    v *= 0.42 - 0.5 * Math.cos(x) + 0.08 * Math.cos(2 * x)
    h[mid + i] = h[mid - i] = v
  }
  return h
}

const NAMED = [['Sub bass', 0, 60], ['Bass', 60, 250], ['Low mid', 250, 500], ['Mid', 500, 2000],
  ['High mid', 2000, 4000], ['Presence', 4000, 6000], ['Brilliance', 6000, 20000], ['Ultrasonic', 20000, Infinity]]

/** Splits 0..nyquist into adjacent bands. */
export function bandLayout(kind, nyquist) {
  let bands = NAMED.map(([name, lo, hi]) => ({ name, lo, hi }))
  if (kind !== 'named') {
    const n = kind === 'octave' ? 1 : 3
    bands = []
    for (let i = -5 * n; ; i++) {
      const f = 1000 * 2 ** (i / n)
      const lo = bands.length ? f * 2 ** (-0.5 / n) : 0
      if (lo >= nyquist) break
      const name = f >= 1000 ? `${+(f / 1000).toPrecision(3)} kHz` : `${+f.toPrecision(3)} Hz`
      bands.push({ name, lo, hi: f * 2 ** (0.5 / n) })
    }
    bands.at(-1).hi = nyquist
  }
  return bands.filter(b => b.lo < nyquist).map(b => ({ ...b, hi: Math.min(b.hi, nyquist) }))
}
