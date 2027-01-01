// Frequency scales, axis ticks, color maps and formatting.

const SCALES = {
  log: [f => Math.log2(Math.max(f, 10)), x => 2 ** x],
  mel: [f => 2595 * Math.log10(1 + f / 700), x => 700 * (10 ** (x / 2595) - 1)],
  linear: [f => f, x => x],
}

/** Maps frequency to 0 (bottom) .. 1 (top) of the view, and back. */
export function freqScale(kind, f0, f1) {
  const [to, from] = SCALES[kind]
  const a = to(f0), b = to(f1)
  return { pos: f => (to(f) - a) / (b - a), freq: p => from(a + p * (b - a)) }
}

export const minFreq = kind => (kind === 'log' ? 20 : 0)

function step(span, count) {
  const raw = span / count, m = 10 ** Math.floor(Math.log10(raw))
  return m * [1, 2, 5, 10].find(k => k * m >= raw)
}

export function linearTicks(lo, hi, count) {
  const s = step(hi - lo, count), out = []
  for (let i = Math.ceil(lo / s - 1e-9); i * s <= hi + s * 1e-9; i++) out.push(+(i * s).toPrecision(12))
  return out
}

export function timeTicks(lo, hi, count) {
  const raw = (hi - lo) / count
  if (raw <= 1) return linearTicks(lo, hi, count)
  const s = [2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600].find(v => v >= raw) ?? 7200
  const out = []
  for (let t = Math.ceil(lo / s) * s; t <= hi; t += s) out.push(t)
  return out
}

/** Ticks for a frequency axis; crowded labels are dropped by the painter. */
export function freqTicks(kind, lo, hi, count) {
  if (kind === 'linear' || hi / Math.max(lo, 1) < 3) return linearTicks(lo, hi, count)
  const out = []
  for (let d = 10; d <= hi; d *= 10) for (const k of [1, 2, 5]) if (k * d >= lo && k * d <= hi) out.push(k * d)
  return out
}

export function fmtTime(t, span = 1) {
  const digits = span < 0.05 ? 4 : span < 2 ? 3 : span < 20 ? 2 : span < 60 ? 1 : 0
  const u = 10 ** digits
  let v = Math.round(Math.max(0, t) * u) / u
  const h = Math.floor(v / 3600), m = Math.floor(v / 60) % 60
  v = (v % 60).toFixed(digits).padStart(digits ? digits + 3 : 2, '0')
  return h ? `${h}:${String(m).padStart(2, '0')}:${v}` : `${m}:${v}`
}

export function fmtHz(f) {
  if (f >= 1000) return `${+(f / 1000).toPrecision(f >= 10000 ? 4 : 3)} kHz`
  return `${+f.toPrecision(3)} Hz`
}

const NOTES = ['C', 'C♯', 'D', 'D♯', 'E', 'F', 'F♯', 'G', 'G♯', 'A', 'A♯', 'B']
export function note(f) {
  if (f < 16 || f > 13000) return ''
  const m = 69 + 12 * Math.log2(f / 440), n = Math.round(m), c = Math.round((m - n) * 100)
  return `${NOTES[n % 12]}${Math.floor(n / 12) - 1}${c ? (c > 0 ? ` +${c}` : ` −${-c}`) : ''}`
}

const MAPS = {
  magma: ['000004', '180f3d', '440f76', '721f81', '9e2f7f', 'cd4071', 'f1605d', 'fd9668', 'feca8d', 'fcfdbf'],
  viridis: ['440154', '482878', '3e4989', '31688e', '26828e', '1f9e89', '35b779', '6ece58', 'b5de2b', 'fde725'],
  blue: ['0b0b0b', '0e3d7e', '1757ac', '257de0', '519ced', '84b9f3', 'cce3fd', 'ffffff'],
  gray: ['000000', 'ffffff'],
  'gray inverted': ['ffffff', '000000'],
}
export const COLORMAPS = Object.keys(MAPS)

/** Color [r,g,b] at x in 0..1. */
export function color(map, x) {
  const c = MAPS[map], p = Math.min(1, Math.max(0, x)) * (c.length - 1), i = Math.min(c.length - 2, Math.floor(p))
  return [0, 2, 4].map(k => {
    const a = parseInt(c[i].slice(k, k + 2), 16), b = parseInt(c[i + 1].slice(k, k + 2), 16)
    return Math.round(a + (b - a) * (p - i))
  })
}

// Level quantisation used by the server, see internal/analysis/spectrogram.go
const absDB = q => q / 1.7 - 140
export const toDB = absDB

// Levels relative to noise are stored with an offset in the same steps.
const ZERO = 100
const relDB = q => (q - ZERO) / 1.7

/** How far the median peak of n values of noise exceeds their median, dB. */
export const peakBias = n => 10 * Math.log10(-Math.log(1 - 2 ** (-1 / Math.max(n, 1))) / Math.LN2)

/** Lookup table: quantised level -> little endian RGBA pixel. */
export function lut(map, floor, ceil, relative = false) {
  const toDB = relative ? relDB : absDB
  return Uint32Array.from({ length: 256 }, (_, q) => {
    const [r, g, b] = color(map, (toDB(q) - floor) / (ceil - floor))
    return (255 << 24 | b << 16 | g << 8 | r) >>> 0
  })
}

const AROUND = 20 // bins to either side

/**
 * Levels above the median of the neighbouring frequencies at the same moment,
 * quantised as levels relative to noise: wind and steps disappear, narrow lines
 * stay. They are averaged over half columns to either side. Mirrors Lines in
 * internal/analysis/spectrogram.go.
 */
export function lines({ data, cols, bins }, half) {
  const flat = new Int16Array(data.length), out = new Uint8Array(data.length)
  for (let c = 0; c < cols; c++) {
    const at = c * bins, count = new Uint16Array(257)
    let n = 0, mid = 0, below = 0
    const add = (v, d) => { count[v] += d; n += d; if (v < mid) below += d }
    for (let k = 0; k < Math.min(AROUND, bins); k++) add(data[at + k], 1)
    for (let k = 0; k < bins; k++) {
      if (k + AROUND < bins) add(data[at + k + AROUND], 1)
      if (k > AROUND) add(data[at + k - AROUND - 1], -1)
      const r = n >> 1
      while (below > r) below -= count[--mid]
      while (below + count[mid] <= r) below += count[mid++]
      flat[at + k] = data[at + k] - mid
    }
  }
  const sum = new Int32Array(bins)
  let n = 0
  const move = (c, d) => { n += d; for (let k = 0, at = c * bins; k < bins; k++, at++) sum[k] += d * flat[at] }
  for (let c = 0; c < Math.min(half, cols); c++) move(c, 1)
  for (let c = 0; c < cols; c++) {
    if (c + half < cols) move(c + half, 1)
    if (c > half) move(c - half - 1, -1)
    for (let k = 0, at = c * bins; k < bins; k++, at++) out[at] = Math.min(255, Math.max(0, Math.round(sum[k] / n) + ZERO))
  }
  return out
}

/** Level per bin to give raster with the result of lines. */
export const linesBase = (bins, frames) => new Float32Array(bins).fill(ZERO / 1.7 - 140 - peakBias(frames))

/**
 * Rasterises a column-major matrix into pixels of width m.cols and height h.
 * Several bins in one pixel yield their peak; a bin wider than a pixel is
 * interpolated. With noise, the median level per bin in dB, levels relative to
 * it are drawn; frames is the number of spectra behind each column.
 */
export function raster(m, scale, h, table, out, noise = null, frames = 1) {
  if (noise) return rasterRelative(m, scale, h, table, out, noise, frames)
  const { data, cols, bins, hz } = m
  const last = bins - 1
  for (let y = 0; y < h; y++) {
    const hi = scale.freq(1 - y / h) / hz, lo = scale.freq(1 - (y + 1) / h) / hz
    let p = y * cols
    if (hi - lo <= 1.5) {
      const c = Math.min(last, Math.max(0, (hi + lo) / 2)), i = Math.min(last - 1, Math.floor(c)), k = c - i
      for (let x = 0, at = i; x < cols; x++, at += bins) out[p++] = table[data[at] + (data[at + 1] - data[at]) * k + 0.5 | 0]
    } else {
      const a = Math.min(last, Math.max(0, Math.ceil(lo))), b = Math.min(last, Math.max(a, Math.floor(hi)))
      for (let x = 0, at = 0; x < cols; x++, at += bins) {
        let v = 0
        for (let i = at + a; i <= at + b; i++) if (data[i] > v) v = data[i]
        out[p++] = table[v]
      }
    }
  }
}

function rasterRelative(m, scale, h, table, out, noise, frames) {
  const { data, cols, bins, hz } = m, last = bins - 1
  const base = Float32Array.from(noise, v => Math.max(0, (v + 140) * 1.7))
  for (let y = 0; y < h; y++) {
    const hi = scale.freq(1 - y / h) / hz, lo = scale.freq(1 - (y + 1) / h) / hz
    const wide = hi - lo > 1.5
    const c = Math.min(last, Math.max(0, (hi + lo) / 2)), i = Math.min(last - 1, Math.floor(c)), k = c - i
    const a = Math.min(last, Math.max(0, Math.ceil(lo))), b = Math.min(last, Math.max(a, Math.floor(hi)))
    const shift = ZERO + 0.5 - 1.7 * peakBias(frames * (wide ? b - a + 1 : 1))
    for (let x = 0, at = 0, p = y * cols; x < cols; x++, at += bins) {
      let v = -999
      if (wide) for (let j = a; j <= b; j++) v = Math.max(v, data[at + j] - base[j])
      else v = (data[at + i] - base[i]) * (1 - k) + (data[at + i + 1] - base[i + 1]) * k
      out[p++] = table[Math.min(255, Math.max(0, v + shift | 0))]
    }
  }
}
