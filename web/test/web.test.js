import test from 'node:test'
import assert from 'node:assert/strict'
import { bandLayout, design, isFull, passRanges, subtract, union } from '../static/filter.js'
import { color, fmtHz, fmtTime, freqScale, freqTicks, linearTicks, lut, note, raster, timeTicks, toDB } from '../static/scale.js'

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
