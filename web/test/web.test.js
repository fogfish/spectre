import test from 'node:test'
import assert from 'node:assert/strict'
import { bandLayout, design, isFull, passRanges, subtract, union } from '../static/filter.js'
import { enclose, polygon, spans } from '../static/lasso.js'
import { color, fmtHz, fmtTime, freqScale, freqTicks, linearTicks, lut, note, peakBias, raster, timeTicks, toDB } from '../static/scale.js'

const gain = (h, rate, f) => {
  let re = 0, im = 0
  h.forEach((v, i) => { re += v * Math.cos(2 * Math.PI * f * i / rate); im += v * Math.sin(2 * Math.PI * f * i / rate) })
  return 20 * Math.log10(Math.hypot(re, im) + 1e-12)
}

test('ranges', () => {
  assert.deepEqual(union([[5, 9], [1, 3], [2, 6]]), [[1, 9]])
  assert.deepEqual(subtract([[0, 10]], [[2, 3], [9, 12]]), [[0, 2], [3, 9]])
  assert.deepEqual(passRanges(100, [], []), [[0, 100]])
  assert.deepEqual(passRanges(100, [[20, 30]], [[10, 40]]), [[10, 20], [30, 40]])
  assert.deepEqual(passRanges(100, [[0, 100]], []), [])
  assert.ok(isFull(passRanges(100, [], []), 100))
})

test('full pass is a pure delay', () => {
  const h = design([[0, 24000]], 48000)
  assert.ok(Math.abs(h[4095] - 1) < 1e-6)
  assert.ok(h.every((v, i) => i === 4095 || Math.abs(v) < 1e-6))
})

test('filter rejects muted band', () => {
  const h = design([[0, 250], [2000, 24000]], 48000)
  for (const f of [100, 5000]) assert.ok(Math.abs(gain(h, 48000, f)) < 0.05)
  for (const f of [300, 1000, 1940]) assert.ok(gain(h, 48000, f) < -70)
})

test('band layouts tile the spectrum', () => {
  for (const kind of ['named', 'octave', 'third']) for (const nyq of [4000, 22050, 24000, 96000]) {
    const b = bandLayout(kind, nyq)
    assert.equal(b[0].lo, 0)
    assert.equal(b.at(-1).hi, nyq)
    for (let i = 1; i < b.length; i++) assert.ok(Math.abs(b[i].lo - b[i - 1].hi) < 1e-6 * nyq)
  }
})

test('frequency scales are invertible', () => {
  for (const kind of ['log', 'mel', 'linear']) {
    const s = freqScale(kind, 20, 20000)
    assert.ok(Math.abs(s.pos(20)) < 1e-9 && Math.abs(s.pos(20000) - 1) < 1e-9)
    assert.ok(Math.abs(s.freq(s.pos(440)) - 440) < 1e-6)
  }
})

test('ticks and formats', () => {
  assert.deepEqual(linearTicks(0, 1, 5), [0, 0.2, 0.4, 0.6, 0.8, 1])
  assert.deepEqual(timeTicks(0, 60, 4), [0, 15, 30, 45, 60])
  assert.deepEqual(freqTicks('log', 20, 1000, 5), [20, 50, 100, 200, 500, 1000])
  assert.equal(fmtTime(59.9996, 1), '1:00.000')
  assert.equal(fmtTime(3725, 100), '1:02:05')
  assert.equal(fmtHz(15734), '15.73 kHz')
  assert.equal(note(440), 'A4')
})

test('raster keeps a narrow peak and its place', () => {
  const bins = 1025, m = { data: new Uint8Array(2 * bins), cols: 2, bins, hz: 24000 / 1024 }
  m.data[bins + 512] = 200 // 12 kHz, second column
  const h = 100, out = new Uint32Array(2 * h), table = Uint32Array.from({ length: 256 }, (_, i) => i)
  raster(m, freqScale('linear', 0, 24000), h, table, out)
  const hit = [...out].flatMap((v, i) => (v ? [[i % 2, i >> 1, v]] : []))
  assert.ok(hit.length && hit.every(([x, y, v]) => x === 1 && Math.abs(y - 49.5) <= 1 && v === 200))
})

test('color map', () => {
  assert.deepEqual(color('gray', 0.5), [128, 128, 128])
  const t = lut('gray', -100, 0)
  assert.equal(t[0], 0xff000000)
  assert.equal(t[255], 0xffffffff)
  assert.ok(Math.abs(toDB(238)) < 0.01)
})

test('levels relative to noise', () => {
  assert.ok(Math.abs(peakBias(1)) < 1e-9 && peakBias(100) > 7 && peakBias(100) < 9)
  const bins = 513, m = { data: new Uint8Array(bins).fill(68), cols: 1, bins, hz: 24000 / 512 } // -100 dB
  m.data[256] = 119 // -70 dB at 12 kHz
  const noise = new Array(bins).fill(-100), h = 200, out = new Uint32Array(h)
  raster(m, freqScale('linear', 0, 24000), h, Uint32Array.from({ length: 256 }, (_, i) => i), out, noise, 1)
  const quiet = (out[0] - 100) / 1.7, loud = (Math.max(...out) - 100) / 1.7
  assert.ok(Math.abs(quiet + peakBias(3)) < 1.5, `${quiet}`)
  assert.ok(Math.abs(loud - 30 + peakBias(3)) < 1.5, `${loud}`)
  assert.equal(lut('gray', 0, 40, true)[100], 0xff000000)
  assert.equal(lut('gray', 0, 40, true)[168], 0xffffffff)
})

test('lasso', () => {
  const L = [[1, 500], [3, 500], [3, 3500], [2, 3500], [2, 1500], [1, 1500]]
  assert.deepEqual(spans(L, 1.5), [[500, 1500]])
  assert.deepEqual(spans(L, 2.5), [[500, 3500]])
  assert.deepEqual(spans(L, 4), [])
  assert.deepEqual(spans([[0, 0], [2, 0], [2, 9], [1, 3], [0, 9]], 0.5), [[0, 6]])
  assert.equal(enclose([[1, 1], [1, 5], [1, 9]]), null)
  const p = polygon([{ x: 0, y: 0 }, { x: 800, y: 0 }, { x: 800, y: 600 }], (x, y) => [x, y])
  assert.ok(p.length > 100 && p.length < 700)
  const s = enclose(p)
  assert.deepEqual([s.t0, s.t1, s.f0, s.f1], [0, 800, 0, 600])
  const long = polygon(Array.from({ length: 50000 }, (_, i) => ({ x: 400 + 300 * Math.cos(i), y: 300 * Math.sin(i) })), (x, y) => [x, y])
  assert.ok(long.length < 2000)
})
