import { bandLayout, isFull, passRanges, union } from './filter.js'
import * as sc from './scale.js'
import { enclose, polygon, spans } from './lasso.js'
import { Player } from './player.js'

const $ = id => document.getElementById(id)
const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v))
const INK = '#efefef', DIM = '#9c9c9c', GRID = '#383838', SURFACE = '#191919', PAGE = '#0b0b0b', BLUE = '#338ced', MARK = '#4de8ff'
const FONT = '11px system-ui, sans-serif'

/** Creates an element; text is never parsed as HTML. */
function el(tag, props = {}, ...children) {
  const e = document.createElement(tag)
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v)
    else if (k in e && k !== 'ariaPressed') e[k] = v
    else e.setAttribute(k === 'ariaPressed' ? 'aria-pressed' : k, v)
  }
  e.append(...children)
  return e
}

// ---------------------------------------------------------------- state

const player = new Player()
const defaults = { nfft: '2048', window: 'hann', ch: 'mix', scale: 'log', map: 'magma', floor: -100, ceil: -10, layout: 'named', rel: false, relfloor: 0, relceil: 40, lines: false, linesfloor: 0, linesceil: 15 }
let saved = {}
try { saved = JSON.parse(localStorage.getItem('spectre')) ?? {} } catch { /* damaged settings are ignored */ }
const opt = { ...defaults, ...saved }

let track = null // current recording, playable
let report = null
let view = { t0: 0, t1: 1, f0: 20, f1: 20000 }
let history = []
let sel = null // {t0, t1, f0, f1, lasso?}; f0 is null for a time-only selection
let playSel = false // playback is confined to the selection
let clip = null // the sound in the selected area while it is played
let hover = null // {t, f} under the pointer
let current = null // chosen finding
let hidden = new Set() // finding kinds switched off
let bands = []
let muted = new Set(), solo = new Set() // band indices
let cuts = [] // custom ranges {lo, hi, mode: 'mute' | 'solo'}
let full = null, detail = null // data: whole recording and the current view
let signal = '' // '' | 'before' | 'removed', for processed versions
let noise = null // {key, median} level per bin over the whole recording
let average = null // {key, hz, mean, median} of the selection
let recipe = [], sample = null // edits to apply, and the noise sample [t0, t1]
let tune = null // description of the music
let library = []
const views = new Map() // last view per recording

const nyq = () => track.rate / 2
const scale = () => sc.freqScale(opt.scale, view.f0, view.f1)
const span = () => view.t1 - view.t0
// What levels are compared with: nothing, the usual level ('rel') or the neighbouring frequencies ('lines')
const against = () => opt.lines ? 'lines' : opt.rel ? 'rel' : ''
const levels = () => [opt[against() + 'floor'], opt[against() + 'ceil']]
const kindOn = f => !hidden.has(f.kind)

// ---------------------------------------------------------------- server

async function api(method, path, body, signal) {
  const res = await fetch('api/' + path, { method, body, signal })
  if (!res.ok) {
    const msg = await res.json().then(v => v.error, () => res.statusText)
    throw new Error(msg)
  }
  return res
}

let toastTimer
function toast(msg) {
  $('toast').textContent = msg
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { $('toast').hidden = true }, 7000)
}
const guard = f => async (...a) => { try { return await f(...a) } catch (e) { if (e.name !== 'AbortError') toast(e.message) } }

const settingsKey = () => [track.id, opt.nfft, opt.window, opt.ch, signal].join()
const query = (t0, t1) => `t0=${t0}&t1=${t1}&nfft=${opt.nfft}&window=${opt.window}&ch=${opt.ch}&signal=${signal}`

async function fetchData(t0, t1, cols, signal) {
  const key = settingsKey(), nfft = +opt.nfft, hz = track.rate / nfft
  const q = `${query(t0, t1)}&cols=${cols}`
  const [m, w] = await Promise.all([`spectrogram?${q}`, `waveform?${q}`]
    .map(p => api('GET', `tracks/${track.id}/${p}`, undefined, signal).then(r => r.arrayBuffer())))
  return { key, t0, t1, cols, bins: nfft / 2 + 1, hz, data: new Uint8Array(m), wave: new Float32Array(w), image: null }
}

let loader = null, loadTimer = 0
function load(delay = 90) {
  clearTimeout(loadTimer)
  loadTimer = setTimeout(guard(async () => {
    if (!track) return
    loader?.abort()
    const { signal: signal_ } = loader = new AbortController()
    const cols = clamp(Math.round($('spec').clientWidth * Math.min(devicePixelRatio, 2)), 200, 2400)
    if (full?.key !== settingsKey()) {
      const d = await fetchData(0, track.duration, cols, signal_)
      if (signal_.aborted) return
      full = d
      detail = null
      draw()
    }
    if (opt.rel && noise?.key !== settingsKey()) {
      const key = settingsKey()
      const a = await (await api('GET', `tracks/${track.id}/spectrum?${query(0, track.duration)}`, undefined, signal_)).json()
      noise = { key, median: a.median }
      draw()
    }
    if (view.t0 <= 0 && view.t1 >= track.duration) detail = null
    else {
      const d = await fetchData(view.t0, view.t1, cols, signal_)
      if (signal_.aborted) return
      detail = d
    }
    draw()
  }), delay)
}

/** Averages the selection on the server, from samples. */
let averageTimer = 0
const averageKey = () => sel && [settingsKey(), sel.t0, sel.t1].join()
function loadAverage() {
  clearTimeout(averageTimer)
  if (!sel || average?.key === averageKey()) return
  averageTimer = setTimeout(guard(async () => {
    const key = averageKey()
    if (!track || !key) return
    const a = await (await api('GET', `tracks/${track.id}/spectrum?${query(sel.t0, sel.t1)}`)).json()
    if (key !== averageKey()) return
    average = { key, ...a }
    draw()
  }), 200)
}

/** Best data covering time t. */
const source = t => (detail && t >= detail.t0 && t <= detail.t1 ? detail : full)
const column = (d, t) => clamp(Math.floor((t - d.t0) / (d.t1 - d.t0) * d.cols), 0, d.cols - 1)

// ---------------------------------------------------------------- library

let pollTimer = 0
const refresh = guard(async () => {
  clearTimeout(pollTimer)
  const list = library = await (await api('GET', 'tracks')).json()
  const id = location.hash.slice(1)
  const busy = s => !['ready', 'failed'].includes(s)
  $('tracks').replaceChildren(...list.map(t => el('option', {
    value: t.id, selected: t.id === id,
    textContent: t.name + (busy(t.status) ? ` (${t.status})` : t.status === 'failed' ? ' (failed)' : ''),
  })))
  $('tracks').hidden = $('delete').hidden = !list.length
  const t = list.find(v => v.id === id) ?? null
  if (!t && list.length) { location.hash = list[0].id; return }
  await show(t)
  if (list.some(v => busy(v.status))) pollTimer = setTimeout(refresh, 500)
})

let seen = '' // id and state already displayed
async function show(t) {
  $('empty').hidden = !!t
  const playable = t?.frames > 0
  $('busy').hidden = !t || playable
  if (t && !playable) {
    $('busytext').textContent = t.status === 'failed' ? `${t.name}: ${t.error}`
      : `${t.name}: ${t.status}${t.progress ? ` ${Math.round(t.progress * 100)} %` : '…'}`
    $('busybar').hidden = t.status === 'failed'
    if (t.progress) $('busybar').value = t.progress
    else $('busybar').removeAttribute('value')
  }
  if (!playable) {
    if (track) { player.load(''); playLabel() }
    track = report = full = detail = null
    seen = ''
    $('meta').textContent = ''
    enable()
    return
  }
  if (track?.id !== t.id) {
    track = t
    report = current = sel = full = detail = noise = average = sample = tune = null
    signal = ''
    recipe = []
    playSel = false
    history = []
    muted.clear(); solo.clear(); cuts = []
    // A version opens at the place where its original was left.
    view = { ...(views.get(t.id) ?? views.get(t.parent) ?? { t0: 0, t1: t.duration, f0: sc.minFreq(opt.scale), f1: nyq() }) }
    loadAudio()
    $('hear').hidden = !library.some(v => v.id === t.parent)
    $('signal').value = ''
    document.title = `${t.name} – Spectre`
    $('meta').textContent = [`${t.rate / 1000} kHz`, t.channels === 2 ? 'stereo' : 'mono', sc.fmtTime(t.duration, 30), t.source.codec].join(' · ')
    setBands()
    renderMarkers()
    renderFindings()
    renderRecipe()
    renderScore()
    $('notes').hidden = true
    enable()
    load(0)
  }
  const others = library.filter(v => v.id !== t.id && v.status === 'ready')
  if ($('reference').dataset.ids !== others.map(v => v.id).join()) {
    $('reference').dataset.ids = others.map(v => v.id).join()
    $('reference').replaceChildren(...others.map(v => el('option', { value: v.id, textContent: v.name, selected: v.id === t.parent })))
  }
  $('compare').disabled = !others.length
  const state = t.id + t.status
  track.status = t.status
  $('rescan').disabled = t.status !== 'ready' && t.status !== 'failed'
  $('rescan').textContent = t.status === 'analyzing' ? `Scanning ${Math.round(t.progress * 100)} %` : 'Scan again'
  $('birds').disabled = t.status !== 'ready'
  $('birds').textContent = t.status === 'listening' ? `Listening ${Math.round(t.progress * 100)} %` : 'Find birds'
  if (state === seen) return
  const listened = seen === t.id + 'listening'
  seen = state
  if (t.status === 'failed') toast(t.error)
  if (t.status === 'ready') {
    const r = await (await api('GET', `tracks/${t.id}/report`)).json()
    if (track?.id !== t.id) return
    report = r
    current = null
    $('sens').value = report.sensitivity
    if (t.error) toast(t.error)
    else if (listened) {
      const n = new Set(report.findings.filter(f => f.kind === 'bird').map(f => f.title)).size
      hidden.delete('bird')
      toast(n ? `${n} species of birds found` : 'No birds were found at this sensitivity')
    }
  }
  renderFindings()
  renderInfo()
  draw()
}

function enable() {
  for (const e of document.querySelectorAll('#toolbar button, aside .tab button')) e.disabled = !track
  if (!track) for (const id of ['findings', 'bandlist', 'marklist', 'info', 'kinds', 'recipe', 'score']) $(id).replaceChildren()
  updateSelection()
}

const importFiles = guard(async files => {
  for (const f of files) {
    toast(`Reading ${f.name}…`)
    const t = await (await api('POST', 'tracks?name=' + encodeURIComponent(f.name), f)).json()
    $('toast').hidden = true
    location.hash = t.id
  }
  refresh()
})

// ---------------------------------------------------------------- painting

/** Matches the backing store to the element; returns a context in CSS pixels. */
function canvas(id) {
  const c = $(id), r = devicePixelRatio, w = c.clientWidth, h = c.clientHeight
  if (c.width !== Math.round(w * r) || c.height !== Math.round(h * r)) { c.width = Math.round(w * r); c.height = Math.round(h * r) }
  const g = c.getContext('2d')
  g.setTransform(r, 0, 0, r, 0, 0)
  g.clearRect(0, 0, w, h)
  g.font = FONT
  return { g, w, h }
}

const x4 = (t, w) => (t - view.t0) / span() * w

let queued = false
function draw() {
  if (queued) return
  queued = true
  requestAnimationFrame(() => { queued = false; if (track) paint() })
}

function paint() {
  paintSpectrogram()
  paintFreqAxis()
  paintRuler()
  paintOverview()
  paintWave()
  paintLanes()
  paintOverlay()
  paintSpectrum()
}

let table, tableKey
function image(d, h) {
  const lines = opt.lines, rel = !lines && opt.rel && noise?.key === d.key
  const [floor, ceil] = lines || rel ? levels() : [opt.floor, opt.ceil]
  const tk = [opt.map, floor, ceil, rel, lines].join()
  if (tk !== tableKey) { table = sc.lut(opt.map, floor, ceil, rel || lines); tableKey = tk }
  const key = [tk, opt.scale, view.f0, view.f1, h].join()
  if (d.imageKey !== key) {
    d.image ??= document.createElement('canvas')
    if (d.image.width !== d.cols || d.image.height !== h) { d.image.width = d.cols; d.image.height = h }
    const g = d.image.getContext('2d'), px = g.createImageData(d.cols, h)
    const nfft = 2 * (d.bins - 1), perColumn = (d.t1 - d.t0) * track.rate / d.cols, frames = Math.ceil(perColumn / (nfft / 2))
    if (lines) d.lines ??= sc.lines(d, Math.round(2 * nfft / perColumn))
    sc.raster(lines ? { ...d, data: d.lines } : d, scale(), h, table, new Uint32Array(px.data.buffer),
      lines ? sc.linesBase(d.bins, frames) : rel ? noise.median : null, frames)
    g.putImageData(px, 0, 0)
    d.imageKey = key
  }
  return d.image
}

/** Draws the part of d that is inside of the view. */
function blit(g, d, w, h) {
  const a = Math.max(d.t0, view.t0), b = Math.min(d.t1, view.t1)
  if (b <= a) return
  const img = image(d, Math.round(h * devicePixelRatio)), k = d.cols / (d.t1 - d.t0)
  g.imageSmoothingEnabled = (b - a) * k < w * 1.01 ? (b - a) * k > 8 : true
  g.drawImage(img, (a - d.t0) * k, 0, (b - a) * k, img.height, x4(a, w), 0, x4(b, w) - x4(a, w), h)
}

const covers = d => d && d.t0 <= view.t0 + 1e-9 && d.t1 >= view.t1 - 1e-9

function paintSpectrogram() {
  const { g, w, h } = canvas('spec')
  g.fillStyle = PAGE
  g.fillRect(0, 0, w, h)
  if (full && !covers(detail)) blit(g, full, w, h)
  if (detail) blit(g, detail, w, h)
}

function paintFreqAxis() {
  const { g, w, h } = canvas('faxis'), s = scale()
  g.fillStyle = DIM
  g.strokeStyle = GRID
  g.textAlign = 'right'
  g.textBaseline = 'middle'
  let last = Infinity
  for (const f of sc.freqTicks(opt.scale, view.f0, view.f1, h / 45)) {
    const y = h * (1 - s.pos(f))
    g.fillRect(w - 5, Math.round(y), 5, 1)
    if (last - y < 15 || y < 7 || y > h - 7) continue
    g.fillText(sc.fmtHz(f), w - 8, y)
    last = y
  }
}

function paintRuler() {
  const { g, w, h } = canvas('ruler')
  g.fillStyle = SURFACE
  g.fillRect(0, 0, w, h)
  g.fillStyle = DIM
  g.textBaseline = 'top'
  const ticks = sc.timeTicks(view.t0, view.t1, Math.max(2, w / 110)), st = ticks[1] - ticks[0] || span()
  for (const t of ticks) {
    const x = x4(t, w)
    g.fillRect(Math.round(x), h - 6, 1, 6)
    g.fillText(sc.fmtTime(t, st >= 1 ? 60 : st), x + 3, 3)
  }
  if (tune && tune.tempo.beats.length / (tune.t1 - tune.t0) * span() < w / 6) {
    g.fillStyle = MARK
    for (const b of tune.tempo.beats) if (b >= view.t0 && b <= view.t1) g.fillRect(x4(b, w), 0, 1, 4)
  }
  for (const m of track.markers) {
    const x = x4(m.t0, w)
    g.fillStyle = INK
    g.beginPath(); g.moveTo(x - 4, h - 9); g.lineTo(x + 4, h - 9); g.lineTo(x, h); g.fill()
  }
}

function paintWaveData(g, d, a, b, w, h, gain, peakColor, rmsColor) {
  const n = d.cols, k = n / (d.t1 - d.t0), i0 = Math.max(0, Math.floor((a - d.t0) * k)), i1 = Math.min(n, Math.ceil((b - d.t0) * k))
  const cw = w / ((b - a) * k), y = v => h / 2 * (1 - v * gain)
  for (const [lo, hi, color] of [[0, 1, peakColor], [-1, 2, rmsColor]]) {
    if (!color) continue
    g.fillStyle = color
    for (let i = i0; i < i1; i++) {
      const x = ((d.t0 + i / k) - a) / (b - a) * w
      const top = d.wave[3 * i + hi], bot = lo < 0 ? -top : d.wave[3 * i + lo]
      g.fillRect(x, y(top), Math.max(cw, 0.6), Math.max(1, y(bot) - y(top)))
    }
  }
}

function paintWaveLine(g, d, w, h, gain) {
  g.beginPath()
  for (let i = 0; i < d.cols; i++) {
    const v = (d.wave[3 * i] + d.wave[3 * i + 1]) / 2
    g.lineTo(x4(d.t0 + (i + 0.5) / d.cols * (d.t1 - d.t0), w), h / 2 * (1 - v * gain))
  }
  g.strokeStyle = '#6aabf1'
  g.lineWidth = 1.5
  g.stroke()
}

const peak = () => Math.max(1e-4, full?.peak ?? (full ? (full.peak = full.wave.reduce((m, v) => Math.max(m, Math.abs(v)), 0)) : 1))

function paintOverview() {
  const { g, w, h } = canvas('overview')
  if (!full) return
  paintWaveData(g, full, 0, track.duration, w, h, 0.92 / peak(), '#1757ac', null)
  const X = t => t / track.duration * w
  if (report && $('showboxes').checked) {
    g.fillStyle = MARK
    for (const f of report.findings) if (kindOn(f) && f.t1 - f.t0 < 0.9 * track.duration) g.fillRect(X(f.t0), h - 4, Math.max(2, X(f.t1 - f.t0)), 4)
  }
  g.fillStyle = '#000a'
  g.fillRect(0, 0, X(view.t0), h)
  g.fillRect(X(view.t1), 0, w, h)
  g.strokeStyle = INK
  g.strokeRect(X(view.t0) + 0.5, 0.5, Math.max(3, X(span()) - 1), h - 1)
  g.fillStyle = INK
  g.fillRect(X(player.position), 0, 1, h)
}

function paintWave() {
  const { g, w, h } = canvas('wave')
  g.fillStyle = GRID
  g.fillRect(0, h / 2, w, 1)
  if (full) {
    const d = covers(detail) ? detail : full
    // With few samples per column an envelope is meaningless: draw the signal.
    if ((d.t1 - d.t0) * track.rate / d.cols < 4) paintWaveLine(g, d, w, h, 0.92 / peak())
    else paintWaveData(g, d, view.t0, view.t1, w, h, 0.92 / peak(), '#1b64be', '#6aabf1')
  }
  if (sel) {
    g.fillStyle = '#ffffff26'
    g.fillRect(x4(sel.t0, w), 0, x4(sel.t1, w) - x4(sel.t0, w), h)
  }
  const a = canvas('waveaxis')
  a.g.fillStyle = DIM
  a.g.textAlign = 'right'
  a.g.textBaseline = 'middle'
  for (const s of [1, 0, -1]) {
    a.g.fillText(s ? `${(20 * Math.log10(peak())).toFixed(1)} dB` : '−∞ dB', a.w - 8, a.h / 2 * (1 - s * 0.92) + (s > 0 ? 5 : s < 0 ? -5 : 0))
  }
}

/** Energy of a frequency range in one column, dBFS. */
const ENBW = { hann: 1.5, hamming: 1.36, 'blackman-harris': 2, rect: 1 }
const POWER = Float64Array.from({ length: 256 }, (_, q) => (q ? 10 ** (sc.toDB(q) / 10) : 0))
function energy(d, col, lo, hi) {
  let s = 0
  const a = clamp(Math.round(lo / d.hz), 0, d.bins - 1), b = clamp(Math.round(hi / d.hz), a + 1, d.bins)
  for (let i = col * d.bins + a, e = col * d.bins + b; i < e; i++) s += POWER[d.data[i]]
  return 10 * Math.log10(s / ENBW[opt.window] + 1e-14)
}

function laneLevels(d) {
  const key = opt.layout + bands.length
  if (d.lanesKey !== key) {
    d.lanes = bands.map(b => Float32Array.from({ length: d.cols }, (_, c) => energy(d, c, b.lo, b.hi)))
    d.lanesKey = key
  }
  return d.lanes
}

function paintLanes() {
  const { g, w, h } = canvas('lanes'), ax = canvas('laneaxis')
  if (!full) return
  const d = covers(detail) ? detail : full, lanes = laneLevels(d), lh = h / bands.length, k = d.cols / (d.t1 - d.t0)
  const pass = audible(), on = b => pass.some(([lo, hi]) => lo < b.hi - 1e-6 && hi > b.lo + 1e-6)
  ax.g.textAlign = 'right'
  ax.g.textBaseline = 'middle'
  bands.forEach((b, i) => {
    const y = h - (i + 1) * lh, live = on(b)
    g.fillStyle = live ? BLUE : '#4a4a4a'
    const n = Math.ceil(w)
    for (let x = 0; x < n; x++) {
      const v = lanes[i][clamp(Math.floor((view.t0 + (x + 0.5) / w * span() - d.t0) * k), 0, d.cols - 1)]
      const p = clamp((v - opt.floor) / (opt.ceil + 10 - opt.floor), 0, 1)
      if (lh >= 11) g.fillRect(x, y + lh - p * (lh - 2), 1, p * (lh - 2))
      else {
        g.fillStyle = live ? `rgb(${sc.color('blue', p)})` : `rgb(${sc.color('gray', p * 0.4)})`
        g.fillRect(x, y, 1, lh - 0.5)
      }
    }
    if (lh >= 11 || i % 3 === 2) {
      ax.g.fillStyle = live ? INK : DIM
      ax.g.fillText(b.name, ax.w - 6, y + lh / 2)
    }
  })
}

function box(g, r, w, h, s) {
  const x0 = x4(r.t0, w), x1 = x4(r.t1, w)
  const y0 = r.f1 == null ? 0 : h * (1 - clamp(s.pos(Math.max(r.f1, 1e-3)), -1, 2)), y1 = r.f0 == null ? h : h * (1 - clamp(s.pos(Math.max(r.f0, 1e-3)), -1, 2))
  // Marks stay visible, however small they are.
  const pw = Math.max(5 - (x1 - x0), 0) / 2, ph = Math.max(5 - (y1 - y0), 0) / 2
  return { x: x0 - pw, y: y0 - ph, w: x1 - x0 + 2 * pw, h: y1 - y0 + 2 * ph }
}

const visibleFindings = () => (report && $('showboxes').checked ? report.findings.filter(f => kindOn(f) && f.t1 >= view.t0 && f.t0 <= view.t1) : [])

function paintOverlay() {
  const { g, w, h } = canvas('over'), s = scale(), Y = f => h * (1 - s.pos(Math.max(f, 1e-3)))
  // Inaudible frequencies are shaded.
  const pass = audible()
  if (!isFull(pass, nyq())) {
    let from = 0
    g.fillStyle = 'rgba(11,11,11,.72)'
    for (const [lo, hi] of [...pass, [nyq(), nyq()]]) {
      if (lo > from) { const a = clamp(Y(lo), 0, h), b = clamp(Y(from), 0, h); g.fillRect(0, a, w, b - a) }
      from = hi
    }
  }
  for (const f of visibleFindings()) {
    const r = box(g, f, w, h, s), cur = f === current
    g.lineWidth = cur ? 5 : 3
    g.strokeStyle = '#000b'
    g.strokeRect(r.x, r.y, r.w, r.h)
    g.lineWidth = cur ? 2.5 : 1
    g.strokeStyle = MARK
    g.strokeRect(r.x, r.y, r.w, r.h)
    if (cur) { g.fillStyle = '#4de8ff22'; g.fillRect(r.x, r.y, r.w, r.h) }
  }
  g.lineWidth = 1
  for (const m of track.markers) {
    const x = x4(m.t0, w)
    if (x < -200 || x > w) continue
    g.strokeStyle = INK
    g.setLineDash([2, 3])
    if (m.t1 > m.t0) { const r = box(g, { ...m, f0: m.f1 ? m.f0 : null, f1: m.f1 || null }, w, h, s); g.strokeRect(r.x, r.y, r.w, r.h) }
    else { g.beginPath(); g.moveTo(x, 0); g.lineTo(x, h); g.stroke() }
    g.setLineDash([])
    label(g, m.label, x + 4, 4)
  }
  if (sel) {
    const r = box(g, sel, w, h, s), shape = new Path2D()
    if (sel.lasso) {
      for (const [t, f] of sel.lasso) shape.lineTo(x4(t, w), Y(f))
      shape.closePath()
    } else shape.rect(r.x, r.y, r.w, r.h)
    g.fillStyle = '#ffffff1f'
    g.fill(shape, 'evenodd')
    g.strokeStyle = '#000'
    g.stroke(shape)
    g.strokeStyle = '#fff'
    g.setLineDash([5, 3])
    g.stroke(shape)
    g.setLineDash([])
  }
  if (hover) {
    g.fillStyle = '#ffffff70'
    g.fillRect(x4(hover.t, w), 0, 1, h)
    if (hover.f != null) g.fillRect(0, Y(hover.f), w, 1)
  }
  const x = x4(player.position, w)
  g.fillStyle = '#000'
  g.fillRect(x - 1, 0, 3, h)
  g.fillStyle = '#fff'
  g.fillRect(x, 0, 1, h)
}

function label(g, text, x, y) {
  if (!text) return
  g.textBaseline = 'top'
  g.fillStyle = '#191919d0'
  g.fillRect(x - 2, y - 2, g.measureText(text).width + 4, 16)
  g.fillStyle = INK
  g.fillText(text, x, y)
}

let slicePointer = null
function paintSpectrum() {
  const { g, w, h } = canvas('spectrum')
  if (!full) return
  const pad = 30, foot = 18, ph = h - foot, s = scale(), lo = opt.floor, hi = opt.ceil + 5
  const Y = db => ph * (1 - clamp((db - lo) / (hi - lo), 0, 1)), X = f => pad + s.pos(f) * (w - pad - 6)
  const at = hover ? hover.t : player.position
  let d, a, b, title
  const exact = sel && !hover && average?.key === averageKey() ? average : null
  if (sel && !hover) {
    d = covers(detail) || (detail && detail.t0 <= sel.t0 && detail.t1 >= sel.t1) ? detail : full
    a = column(d, sel.t0); b = column(d, sel.t1); title = exact ? 'Average spectrum of the selection (gray: median)' : 'Peaks in the selection, measuring…'
  } else { d = source(at); a = b = column(d, at); title = `Spectrum at ${sc.fmtTime(at, 1)}` }
  // One selection may cover thousands of columns: sample at most 400.
  const stride = Math.max(1, Math.ceil((b - a + 1) / 400)), db = new Float32Array(d.bins)
  let n = 0
  const sum = new Float64Array(d.bins)
  if (exact) { d = { bins: exact.mean.length, hz: exact.hz }; n = 1 } else for (let c = a; c <= b; c += stride, n++) for (let i = 0, p = c * d.bins; i < d.bins; i++) sum[i] += POWER[d.data[p + i]]
  let top = -1
  for (let i = 0; i < d.bins; i++) {
    db[i] = exact ? exact.mean[i] : 10 * Math.log10(sum[i] / n + 1e-14)
    const f = i * d.hz
    if (f >= view.f0 && f <= view.f1 && i && (top < 0 || db[i] > db[top])) top = i
  }
  $('spectitle').textContent = title
  g.textAlign = 'right'
  g.textBaseline = 'middle'
  for (const v of sc.linearTicks(lo, hi, 4)) {
    g.fillStyle = GRID
    g.fillRect(pad, Math.round(Y(v)), w - pad, 1)
    g.fillStyle = DIM
    if (Y(v) > 6) g.fillText(v, pad - 4, Y(v))
  }
  g.textAlign = 'center'
  g.textBaseline = 'bottom'
  let last = -Infinity
  for (const f of sc.freqTicks(opt.scale, view.f0, view.f1, 5)) {
    if (X(f) - last < 44 || X(f) > w - 20) continue
    g.fillText(sc.fmtHz(f), X(f), h - 2)
    last = X(f)
  }
  g.save()
  g.beginPath(); g.rect(pad, 0, w - pad, ph); g.clip()
  g.beginPath()
  if (exact) {
    for (let x = pad; x <= w - 6; x++) {
      const i = clamp(Math.round(s.freq((x - pad) / (w - pad - 6)) / d.hz), 0, d.bins - 1)
      if (x === pad) g.moveTo(x, Y(exact.median[i])); else g.lineTo(x, Y(exact.median[i]))
    }
    g.strokeStyle = DIM
    g.lineWidth = 1
    g.stroke()
    g.beginPath()
  }
  const read = f => { const c = clamp(f / d.hz, 0, d.bins - 1), i = Math.min(d.bins - 2, Math.floor(c)); return db[i] + (db[i + 1] - db[i]) * (c - i) }
  let prev = view.f0 / d.hz
  for (let x = pad; x <= w - 6; x++) {
    const next = s.freq((x + 1 - pad) / (w - pad - 6)) / d.hz
    let v = read(prev * d.hz)
    for (let i = Math.ceil(prev); i <= Math.min(next, d.bins - 1); i++) v = Math.max(v, db[i])
    prev = next
    if (x === pad) g.moveTo(x, Y(v)); else g.lineTo(x, Y(v))
  }
  g.strokeStyle = BLUE
  g.lineWidth = 1.5
  g.stroke()
  g.lineTo(w - 6, ph); g.lineTo(pad, ph)
  g.fillStyle = '#338ced30'
  g.fill()
  g.restore()
  let mark = top, x
  const f = hover?.f ?? (slicePointer != null ? s.freq(clamp((slicePointer - pad) / (w - pad - 6), 0, 1)) : null)
  if (f != null) { g.fillStyle = '#ffffff70'; x = X(f); g.fillRect(x, 0, 1, ph); mark = -1 }
  if (mark > 0 && db[mark] > lo) {
    x = X(mark * d.hz)
    g.fillStyle = INK
    g.beginPath(); g.arc(x, Y(db[mark]), 3, 0, 7); g.fill()
  }
  if (f != null || (mark > 0 && db[mark] > lo)) {
    const text = f != null ? `${sc.fmtHz(f)}  ${read(f).toFixed(0)} dB` : `Peak ${sc.fmtHz(mark * d.hz)}  ${db[mark].toFixed(0)} dB`
    const tw = g.measureText(text).width
    g.textAlign = 'left'
    label(g, text, clamp(x + 6, pad, w - tw - 6), 4)
  }
}

function paintLegend() {
  const g = $('legend').getContext('2d')
  for (let x = 0; x < 90; x++) { g.fillStyle = `rgb(${sc.color(opt.map, x / 89)})`; g.fillRect(x, 0, 1, 10) }
}

// ---------------------------------------------------------------- view

function setView(v, remember = false) {
  if (!track) return
  if (remember) { history.push(view); if (history.length > 50) history.shift() }
  const dur = track.duration, f = sc.minFreq(opt.scale)
  const dt = clamp(v.t1 - v.t0, Math.min(dur, 64 / track.rate), dur), t0 = clamp(v.t0, 0, dur - dt)
  // A frequency window is moved, not squeezed, at the borders.
  const s = sc.freqScale(opt.scale, f, nyq())
  let a = s.pos(Math.max(v.f0, f)), b = s.pos(Math.min(v.f1, nyq()))
  if (b - a < 0.004) { const m = clamp((a + b) / 2, 0.002, 0.998); a = m - 0.002; b = m + 0.002 }
  const next = { t0, t1: t0 + dt, f0: a <= 1e-9 ? f : s.freq(a), f1: b >= 1 - 1e-9 ? nyq() : s.freq(b) }
  const moved = next.t0 !== view.t0 || next.t1 !== view.t1
  view = next
  views.set(track.id, next)
  draw()
  if (moved) load()
}

function zoomTime(k, at = (view.t0 + view.t1) / 2) { setView({ ...view, t0: at - (at - view.t0) * k, t1: at + (view.t1 - at) * k }) }

function moveFreq(k, at, shift = 0) {
  const s = scale(), p = at ?? 0.5, all = sc.freqScale(opt.scale, sc.minFreq(opt.scale), nyq())
  let a = all.pos(Math.max(view.f0, 1e-3)), b = all.pos(view.f1)
  const c = all.pos(Math.max(s.freq(p), 1e-3)), width = Math.min(1, (b - a) * k)
  a = clamp(c - (c - a) * k + shift * (b - a), 0, 1 - width)
  b = a + width
  setView({ ...view, f0: all.freq(a), f1: all.freq(b) })
}

const fit = () => setView({ t0: 0, t1: track.duration, f0: 0, f1: nyq() }, true)
const back = () => { if (history.length) setView(history.pop()) }

function wheel(e, frac, onAxis = false) {
  if (!track) return
  e.preventDefault()
  const unit = e.deltaMode ? 30 : 1, r = e.currentTarget.getBoundingClientRect()
  const dx = e.deltaX * unit, dy = e.deltaY * unit
  if (e.altKey || onAxis) moveFreq(Math.exp(clamp(dy, -200, 200) * 0.003), 1 - (e.clientY - r.top) / r.height)
  else if (e.shiftKey || Math.abs(dx) > Math.abs(dy)) {
    const s = (e.shiftKey && !dx ? dy : dx) / r.width * span()
    setView({ ...view, t0: view.t0 + s, t1: view.t1 + s })
  } else zoomTime(Math.exp(clamp(dy, -200, 200) * (e.ctrlKey ? 0.012 : 0.003)), view.t0 + frac * span())
}

// ---------------------------------------------------------------- selection and pointer

function setSelection(s) {
  if (clip) loadAudio(player.time) // it belongs to the old selection
  sel = s
  if (!s) playSel = false
  updateSelection()
  draw()
}

function updateSelection() {
  $('selection').hidden = !sel || !track
  if (!sel || !track) return
  const f0 = sel.f0 ?? 0, f1 = sel.f1 ?? nyq()
  const parts = [`${sc.fmtTime(sel.t0, 1)} – ${sc.fmtTime(sel.t1, 1)}`, `Δt ${(sel.t1 - sel.t0).toFixed(3)} s`]
  if (sel.f0 != null) parts.push(`${sc.fmtHz(f0)} – ${sc.fmtHz(f1)}`, `Δf ${sc.fmtHz(f1 - f0)}`)
  if (full) {
    const d = detail && detail.t0 <= sel.t0 && detail.t1 >= sel.t1 ? detail : full
    let best = 0, bin = 0
    for (let c = column(d, sel.t0); c <= column(d, sel.t1); c++) {
      const t = clamp(d.t0 + (c + 0.5) / d.cols * (d.t1 - d.t0), sel.t0, sel.t1)
      for (const [lo, hi] of sel.lasso ? spans(sel.lasso, t) : [[f0, f1]]) {
        for (let i = Math.max(1, Math.round(lo / d.hz)); i <= Math.min(d.bins - 1, Math.round(hi / d.hz)); i++) {
          const v = d.data[c * d.bins + i]
          if (v > best) { best = v; bin = i }
        }
      }
    }
    if (bin) parts.push(`peak ${sc.toDB(best).toFixed(0)} dB at ${sc.fmtHz(bin * d.hz)}`)
  }
  $('selinfo').textContent = parts.join('  ·  ')
  $('selmute').disabled = $('selsolo').disabled = sel.f0 == null
  $('selplay').textContent = sel.f0 == null ? 'Play' : 'Play area'
  $('selplay').title = sel.f0 == null ? 'S' : 'Only the selected time and frequencies (S)'
  loadAverage()
}

const local = e => {
  const r = e.currentTarget.getBoundingClientRect()
  return { x: clamp((e.clientX - r.left) / r.width, 0, 1), y: clamp((e.clientY - r.top) / r.height, 0, 1), w: r.width, h: r.height }
}
const timeAt = p => clamp(view.t0 + p.x * span(), 0, track.duration)

function findingAt(p) {
  const s = scale(), hits = visibleFindings().filter(f => {
    const r = box(null, f, p.w, p.h, s), x = p.x * p.w, y = p.y * p.h
    return x >= r.x - 2 && x <= r.x + r.w + 2 && y >= r.y - 2 && y <= r.y + r.h + 2
  })
  // The smallest box wins, so that nested findings stay reachable.
  const area = f => (f.t1 - f.t0) * (f.f1 - f.f0)
  return hits.sort((a, b) => area(a) - area(b))[0]
}

function selectable(id, withFreq) {
  const c = $(id)
  let start = null
  c.addEventListener('wheel', e => wheel(e, local(e).x), { passive: false })
  c.addEventListener('pointerdown', e => {
    if (!track || (e.button !== 0 && e.button !== 1)) return
    c.setPointerCapture(e.pointerId)
    const p = local(e)
    start = { p, pan: e.shiftKey || e.button === 1, view: { ...view }, t: timeAt(p), f: scale().freq(1 - p.y), moved: false }
    if (e.button === 1) e.preventDefault()
  })
  c.addEventListener('pointermove', e => {
    if (!track) return
    const p = local(e)
    if (start) {
      if (!start.moved && Math.hypot((p.x - start.p.x) * p.w, (p.y - start.p.y) * p.h) < 4) return
      start.moved = true
      if (start.pan) {
        const v = start.view, d = (start.p.x - p.x) * (v.t1 - v.t0)
        setView({ ...view, t0: v.t0 + d, t1: v.t1 + d })
      } else if (withFreq && $('lasso').ariaPressed === 'true') {
        const last = start.path?.at(-1), q = { x: p.x * p.w, y: p.y * p.h }
        start.path ??= [{ x: start.p.x * p.w, y: start.p.y * p.h }]
        if (!last || Math.hypot(q.x - last.x, q.y - last.y) >= 3) start.path.push(q)
        const s = scale()
        setSelection(enclose(polygon(start.path, (x, y) => [timeAt({ x: x / p.w }), clamp(s.freq(1 - y / p.h), 0, nyq())])))
      } else {
        const t = timeAt(p), f = scale().freq(1 - p.y)
        setSelection({ t0: Math.min(t, start.t), t1: Math.max(t, start.t),
          f0: withFreq ? Math.max(0, Math.min(f, start.f)) : null, f1: withFreq ? Math.min(nyq(), Math.max(f, start.f)) : null })
      }
    }
    if (withFreq) pointHover(p)
  })
  const end = e => {
    if (start && !start.moved && !start.pan && e.type === 'pointerup') {
      seek(start.t)
      if (withFreq) { const f = findingAt(start.p); if (f) choose(f, false) }
    }
    start = null
  }
  c.addEventListener('pointerup', end)
  c.addEventListener('pointercancel', end)
}

function pointHover(p) {
  hover = { t: timeAt(p), f: scale().freq(1 - p.y) }
  if (full) {
    const d = source(hover.t), i = clamp(Math.round(hover.f / d.hz), 0, d.bins - 1)
    const lv = sc.toDB(d.data[column(d, hover.t) * d.bins + i]), n = sc.note(hover.f)
    $('readout').textContent = [sc.fmtTime(hover.t, Math.min(1, span() / 100)), sc.fmtHz(hover.f), n, `${lv.toFixed(1)} dBFS`].filter(Boolean).join('  ·  ')
  }
  const f = findingAt(p), tip = $('tip')
  tip.hidden = !f
  if (f) {
    tip.replaceChildren(el('strong', { textContent: f.title }), el('br'), f.detail)
    tip.style.left = `${Math.min(p.x * p.w + 14, Math.max(0, p.w - 290))}px`
    tip.style.top = `${p.y * p.h > p.h - 90 ? p.y * p.h - 80 : p.y * p.h + 14}px`
  }
  draw()
}

// ---------------------------------------------------------------- playback

function seek(t) {
  t = clamp(t, 0, track.duration)
  if (sel && (t < sel.t0 || t > sel.t1)) {
    playSel = false
    if (clip) { // back to the entire sound
      const playing = player.playing
      loadAudio(t)
      if (playing) toggle()
      return draw()
    }
  }
  player.seek(t)
  draw()
}

const toggle = guard(async () => {
  if (!track) return
  if (player.playing) return player.pause()
  if (player.time >= track.duration - 0.01 && !clip) player.seek(0)
  await player.play()
  tick()
})

/** The sound of the selected area only, starting at its beginning. */
async function extract(as) {
  const { t0, t1, f0, f1, lasso } = sel
  const kind = as === 'mp3' ? { format: 'mp3' } : { bits: +as }
  const body = JSON.stringify({ ...(lasso ? { lasso } : { t0, t1, f0: f0 ?? 0, f1: f1 ?? nyq() }), signal, ...kind })
  return (await api('POST', `tracks/${track.id}/extract`, body)).blob()
}

const playSelection = guard(async () => {
  if (!sel) return
  if (sel.f0 == null && clip) loadAudio(sel.t0)
  if (sel.f0 != null && !clip) {
    const want = sel, id = track.id, heard = signal
    $('selplay').disabled = true
    let sound
    try { sound = await extract(16) } finally { $('selplay').disabled = false }
    if (sel !== want || track?.id !== id || signal !== heard) return // changed in the meantime
    clip = sound
    player.load(clip, track.rate, sel.t0)
  }
  playSel = true
  player.seek(sel.t0)
  await player.play()
  tick()
})

let ticking = false
function tick() {
  if (ticking) return
  ticking = true
  const step = () => {
    if (!track || !player.playing) { ticking = false; draw(); return }
    const looping = $('loop').ariaPressed === 'true', at = player.time
    if (playSel && sel && !clip && at >= sel.t1) {
      if (looping) player.seek(sel.t0)
      else { player.pause(); player.seek(sel.t0); playSel = false }
    }
    const p = player.position
    if ($('follow').ariaPressed === 'true' && !hoverDrag() && (p > view.t1 || p < view.t0)) {
      const d = span()
      setView({ ...view, t0: p, t1: p + d })
    }
    $('clock').textContent = sc.fmtTime(p, 1)
    paintOverlay()
    paintOverview()
    if (!hover) paintSpectrum()
    meters(p)
    requestAnimationFrame(step)
  }
  requestAnimationFrame(step)
}
const playLabel = () => { $('play').textContent = player.playing ? 'Pause' : 'Play' }
const hoverDrag = () => document.querySelector('canvas:active') !== null

for (const ev of ['play', 'pause', 'ended', 'seeked']) {
  player.addEventListener(ev, () => {
    playLabel()
    if (!track) return
    $('clock').textContent = sc.fmtTime(player.position, 1)
    meters(player.position)
    draw()
    if (ev !== 'ended') return
    const again = $('loop').ariaPressed === 'true'
    if (clip && again) playSelection()
    else if (clip) { playSel = false; loadAudio(sel.t0) }
    else if (again) { player.seek(0); toggle() }
  })
}
player.addEventListener('error', () => { if (track) toast('The browser can not play this recording') })

// ---------------------------------------------------------------- bands

function audible() {
  const pick = (set, mode) => [...[...set].map(i => [bands[i].lo, bands[i].hi]), ...cuts.filter(c => c.mode === mode).map(c => [c.lo, c.hi])]
  return passRanges(nyq(), pick(muted, 'mute'), pick(solo, 'solo'))
}

function setBands() {
  bands = bandLayout(opt.layout, nyq())
  muted.clear()
  solo.clear()
  applyBands()
}

function applyBands() {
  const pass = audible(), full = isFull(pass, nyq())
  player.setPass(full ? null : union(pass))
  renderBands()
  draw()
}

const flip = (set, i) => { if (!set.delete(i)) set.add(i); applyBands() }

function renderBands() {
  const pass = audible(), heard = (lo, hi) => pass.some(([a, b]) => a < hi - 1e-6 && b > lo + 1e-6)
  const btn = (text, label, on, onclick) => el('button', { textContent: text, title: label, 'aria-label': label, ariaPressed: String(on), onclick })
  const focus = document.activeElement?.closest?.('#bandlist') && document.activeElement.getAttribute('aria-label')
  $('bandlist').replaceChildren(
    ...cuts.map(c => el('li', {}, el('span', { className: 'name', textContent: `${c.mode === 'mute' ? 'Muted' : 'Solo'} ${sc.fmtHz(c.lo)} – ${sc.fmtHz(c.hi)}` }),
      el('button', { textContent: 'Remove', onclick: () => { cuts = cuts.filter(v => v !== c); applyBands() } }))),
    ...bands.map((b, i) => el('li', { className: heard(b.lo, b.hi) ? '' : 'off' },
      el('span', { className: 'name', textContent: b.name, title: `${sc.fmtHz(b.lo)} – ${sc.fmtHz(b.hi)}` }),
      el('meter', { min: 0, max: 1, value: 0, 'aria-label': `Level of ${b.name}` }),
      btn('M', `Mute ${b.name}`, muted.has(i), () => flip(muted, i)),
      btn('S', `Solo ${b.name}`, solo.has(i), () => flip(solo, i)))).reverse())
  if (focus) $('bandlist').querySelector(`[aria-label="${CSS.escape(focus)}"]`)?.focus()
  meters(player.position)
}

function meters(t) {
  if (!full || $('tab-bands').hidden) return
  const d = source(t), c = column(d, t), m = $('bandlist').querySelectorAll('meter')
  bands.forEach((b, i) => { const e = m[bands.length - 1 - i]; if (e) e.value = clamp((energy(d, c, b.lo, b.hi) - opt.floor) / (opt.ceil + 10 - opt.floor), 0, 1) })
}

const custom = mode => { cuts.push({ lo: sel.f0, hi: sel.f1, mode }); openTab('bands'); applyBands() }

// ---------------------------------------------------------------- findings, markers, info

const sev = v => (v < 0.4 ? ['low', '○', 'minor'] : v < 0.7 ? ['mid', '◐', 'notable'] : ['high', '●', 'severe'])

function listed() {
  const by = $('sort').value
  return (report?.findings ?? []).filter(kindOn).sort((a, b) => (by === 't0' ? a.t0 - b.t0 : b.severity - a.severity || a.t0 - b.t0))
}

function renderFindings() {
  const count = {}
  for (const f of report?.findings ?? []) count[f.kind] = (count[f.kind] ?? 0) + 1
  $('kinds').replaceChildren(...Object.entries(count).map(([k, n]) => el('button', {
    textContent: `${k} ${n}${report.omitted?.[k] ? ` of ${n + report.omitted[k]}` : ''}`, ariaPressed: String(!hidden.has(k)),
    title: 'Show or hide this kind', onclick: () => { if (!hidden.delete(k)) hidden.add(k); renderFindings(); draw() },
  })))
  const items = listed().map(f => {
    const [cls, icon, word] = sev(f.severity)
    return el('li', {}, el('button', { 'data-id': f.id, 'aria-current': String(f === current), onclick: () => choose(f, true) },
      el('span', { className: `sev ${cls}`, textContent: icon, title: word }), el('span', { textContent: f.title }),
      el('time', { textContent: f.t1 - f.t0 > 0.9 * track.duration ? 'throughout' : sc.fmtTime(f.t0, 10) }), el('small', { textContent: f.detail })))
  })
  if (!items.length) items.push(el('li', { className: 'none', textContent: !report ? 'Scanning the recording…' : report.findings.length ? 'All kinds are hidden.' : 'Nothing unusual was found at this sensitivity.' }))
  $('findings').replaceChildren(...items)
  $('csv').disabled = !report?.findings.length
}

function choose(f, zoom) {
  current = f
  for (const b of $('findings').querySelectorAll('button')) {
    const on = +b.dataset.id === f.id
    b.setAttribute('aria-current', on)
    if (on) b.scrollIntoView({ block: 'nearest' })
  }
  if (zoom) {
    const pad = Math.max((f.t1 - f.t0) * 1.5, 0.15), whole = f.t1 - f.t0 > 0.9 * track.duration
    setView({ ...view, f0: 0, f1: nyq(), t0: whole ? 0 : f.t0 - pad, t1: whole ? track.duration : f.t1 + pad }, true)
    if (!whole) seek(Math.max(0, f.t0 - Math.min(pad, 0.5)))
  }
  draw()
}

function nextFinding(dir) {
  const l = listed()
  if (l.length) choose(l[(l.indexOf(current) + dir + l.length + (current || dir > 0 ? 0 : 1)) % l.length], true)
}

const saveMarkers = guard(() => api('PUT', `tracks/${track.id}/markers`, JSON.stringify(track.markers)))

function addMarker() {
  const t = player.position
  track.markers.push({ t0: sel?.t0 ?? t, t1: sel?.t1 ?? t, f0: sel?.f0 ?? 0, f1: sel?.f1 ?? 0, label: `Marker ${track.markers.length + 1}` })
  track.markers.sort((a, b) => a.t0 - b.t0)
  saveMarkers()
  openTab('markers')
  renderMarkers()
  draw()
}

function renderMarkers() {
  $('marklist').replaceChildren(...track.markers.map(m => el('li', {},
    el('button', { textContent: sc.fmtTime(m.t0, 10), title: 'Go to the marker', onclick: () => {
      if (m.t1 > m.t0) setSelection({ t0: m.t0, t1: m.t1, f0: m.f1 ? m.f0 : null, f1: m.f1 || null })
      if (m.t0 < view.t0 || m.t0 > view.t1) setView({ ...view, t0: m.t0 - span() / 2, t1: m.t0 + span() / 2 })
      seek(m.t0)
    } }),
    el('input', { type: 'text', value: m.label, 'aria-label': 'Marker label', onchange: e => { m.label = e.target.value; saveMarkers(); draw() } }),
    el('button', { textContent: '×', 'aria-label': `Delete ${m.label}`, onclick: () => { track.markers = track.markers.filter(v => v !== m); saveMarkers(); renderMarkers(); draw() } }))))
}

function renderInfo() {
  const s = report?.stats, src = track.source, db = v => `${v.toFixed(1)} dBFS`
  const rows = [['Name', track.name], ['Origin', track.origin], ['Codec', `${src.codec} (${src.container})`],
    ['Bit rate', src.bitRate ? `${Math.round(src.bitRate / 1000)} kbit/s` : 'unknown'],
    ['Sample rate', `${src.rate} Hz${src.rate !== track.rate ? `, analysed at ${track.rate} Hz` : ''}`],
    ['Channels', `${src.channels}${src.channels > 2 ? ', mixed to stereo' : ''}`], ['Duration', sc.fmtTime(track.duration, 1)]]
  if (s) {
    rows.push(['Sample peak', db(s.peak)], ['RMS level', db(s.rms)], ['Crest factor', `${s.crest.toFixed(1)} dB`], ['DC offset', s.dc.map(v => `${(v * 100).toFixed(3)} %`).join(', ')])
    if (track.channels === 2) rows.push(['L−R balance', `${s.balance.toFixed(1)} dB`], ['L/R correlation', s.corr.toFixed(2)])
  }
  if (s?.lufs != null) rows.push(['Loudness', `${s.lufs.toFixed(1)} LUFS`])
  if (track.parent) rows.push(['Made from', library.find(v => v.id === track.parent)?.name ?? 'a deleted recording'])
  for (const [i, e] of (track.history ?? []).entries()) rows.push([`Step ${i + 1}`, `${describeEdit(e)}: ${e.result}`])
  if (track.sha256) rows.push(['Source SHA-256', track.sha256])
  if (track.audioSha256) rows.push(['Samples SHA-256', track.audioSha256])
  $('info').replaceChildren(...rows.flatMap(([k, v]) => [el('dt', { textContent: k }), el('dd', { textContent: v })]))
}

function openTab(name) {
  for (const b of document.querySelectorAll('nav button')) b.setAttribute('aria-selected', b.dataset.tab === name)
  for (const t of document.querySelectorAll('.tab')) t.hidden = t.id !== `tab-${name}`
  if (track) meters(player.position)
}

// ---------------------------------------------------------------- versions and repair

function loadAudio(at = 0) {
  clip = null
  player.load(`api/tracks/${track.id}/audio.wav${signal ? `?signal=${signal}` : ''}`, track.rate)
  if (at) player.seek(at)
  playLabel() // a new source drops the pause event of the old one
}

const setSignal = guard(async v => {
  const at = player.time, playing = player.playing
  signal = v
  playSel = false
  loadAudio(at)
  load(0)
  loadAverage()
  if (playing) { await player.play(); tick() }
})

const OPS = { denoise: 'Reduce noise', gain: 'Change level', heal: 'Heal', dehum: 'Remove hum', declick: 'Repair clicks',
  declip: 'Restore clipping', fill: 'Fill dropouts', dereverb: 'Reduce reverb', level: 'Even out loudness' }

function describeEdit(e) {
  const parts = [e.op === 'gain' && e.outside ? 'Isolate' : OPS[e.op]]
  if (e.op === 'gain') parts.push(`${e.gain > 0 ? '+' : ''}${e.gain} dB${e.outside ? ' elsewhere' : ''}`)
  if (e.op === 'denoise') parts.push(`by ${e.reduction ?? 18} dB`, e.noise ? 'learned' : 'tracked')
  if (e.lasso) parts.push('in a lasso')
  if (['gain', 'heal', 'denoise'].includes(e.op) && e.t1 && (e.t0 > 0 || e.t1 < track.duration || e.f0 > 0 || (e.f1 && e.f1 < nyq()))) {
    parts.push(`${sc.fmtTime(e.t0 ?? 0, 1)} – ${sc.fmtTime(e.t1, 1)}, ${sc.fmtHz(e.f0 ?? 0)} – ${sc.fmtHz(e.f1 || nyq())}`)
  }
  return parts.join(' ')
}

function addEdit(op) {
  const strength = +$('strength').value
  let e = { op, strength }
  if (['gain', 'isolate', 'heal'].includes(op)) {
    if (!sel) return toast('Select an area of the spectrogram first')
    e = { op: op === 'isolate' ? 'gain' : op, t0: sel.t0, t1: sel.t1, f0: sel.f0 ?? 0, f1: sel.f1 ?? nyq() }
    if (sel.lasso) e.lasso = sel.lasso
    if (op === 'gain') e.gain = clamp(+$('gain').value || 0, -120, 60)
    if (op === 'isolate') Object.assign(e, { gain: -60, outside: true })
    if (op === 'gain' && !e.gain) return toast('The gain is zero')
  }
  if (op === 'denoise') {
    e.reduction = clamp(+$('reduction').value || 18, 1, 60)
    if (sample) e.noise = sample
  }
  if (op === 'level') delete e.strength
  recipe.push(e)
  renderRecipe()
}

function renderRecipe() {
  $('noiseinfo').textContent = sample ? `Noise sample: ${sc.fmtTime(sample[0], 1)} – ${sc.fmtTime(sample[1], 1)}` : 'Without a sample the noise is tracked. Long steady notes may suffer.'
  $('recipe').replaceChildren(...recipe.map(e => el('li', {}, describeEdit(e),
    el('button', { textContent: '×', 'aria-label': `Remove ${describeEdit(e)}`, onclick: () => { recipe = recipe.filter(v => v !== e); renderRecipe() } }))))
  $('process').disabled = !track || !recipe.length
}

const process = guard(async () => {
  const t = await (await api('POST', `tracks/${track.id}/process`, JSON.stringify({ edits: recipe }))).json()
  location.hash = t.id
  refresh()
})

/** Replaces findings of the given kinds by new ones, without a new scan. */
function addFindings(kinds, list) {
  report.findings = report.findings.filter(f => !kinds.includes(f.kind))
  const last = Math.max(0, ...report.findings.map(f => f.id))
  report.findings.push(...list.map((f, i) => ({ ...f, id: last + 1 + i })))
  for (const k of kinds) hidden.delete(k)
  openTab('findings')
  renderFindings()
  draw()
}

const checkAuthenticity = guard(async () => {
  if (!report) return toast('Wait until the recording is scanned')
  const id = track.id, b = $('authentic')
  b.disabled = true
  b.textContent = 'Checking…'
  try {
    const r = await (await api('GET', `tracks/${id}/authenticity?signal=${signal}`)).json()
    if (track?.id !== id || !report) return
    addFindings(['codec', 'splice', 'copy', 'background'], r.findings)
    $('notes').replaceChildren(...r.notes.map(v => el('li', { textContent: v })))
    $('notes').hidden = false
  } finally { b.disabled = false; b.textContent = 'Check for edits' }
})

const findSimilar = guard(async () => {
  if (!report) return toast('Wait until the recording is scanned')
  const id = track.id, { t0, t1 } = sel
  const list = await (await api('GET', `tracks/${id}/similar?${query(t0, t1)}&f0=${sel.f0 ?? 0}&f1=${sel.f1 ?? nyq()}`)).json()
  if (track?.id !== id || !report) return
  addFindings(['similar'], list)
  toast(list.length ? `${list.length} similar places found` : 'Nothing similar was found')
})

// ---------------------------------------------------------------- music

const analyseMusic = guard(async () => {
  const id = track.id, r = sel ?? { t0: 0, t1: track.duration }
  $('score').replaceChildren(el('p', { className: 'dim', textContent: 'Listening…' }))
  try {
    const d = await (await api('GET', `tracks/${id}/music?${query(r.t0, r.t1)}`)).json()
    if (track?.id !== id) return
    tune = d
  } finally { renderScore() }
  draw()
})

const compareTracks = guard(async () => {
  const id = track.id, ref = $('reference').selectedOptions[0]
  if (!ref) return
  $('score').replaceChildren(el('p', { className: 'dim', textContent: 'Comparing…' }))
  try {
    const c = await (await api('GET', `tracks/${id}/compare?with=${ref.value}`)).json()
    if (track?.id !== id) return
    $('score').replaceChildren(el('h3', { textContent: `A: ${track.name}` }), el('h3', { textContent: `B: ${ref.textContent}` }),
      el('ul', {}, ...c.summary.map(v => el('li', { textContent: v }))),
      el('p', { className: 'dim', textContent: `Harmony correlation ${c.harmony.toFixed(2)}. Balance at equal loudness, A minus B:` }),
      el('ul', {}, ...c.balance.filter((_, i) => i % 3 === 1).map(b => el('li', {}, el('time', { textContent: sc.fmtHz(b.hz) }), `${b.level > 0 ? '+' : ''}${b.level.toFixed(1)} dB`))))
  } catch (e) { renderScore(); throw e }
})

function renderScore() {
  if (!tune) return $('score').replaceChildren()
  const go = (r, text) => el('li', {}, el('time', { textContent: sc.fmtTime(r.t0, 10) }), el('button', { textContent: text,
    onclick: () => { setSelection({ t0: r.t0, t1: r.t1, f0: null, f1: null }); seek(r.t0) } }))
  const k = tune.key, t = tune.tempo
  $('score').replaceChildren(
    el('p', { textContent: t.bpm ? `${t.bpm} BPM, confidence ${t.confidence}` : 'No steady tempo' }),
    el('p', { textContent: k.name === 'unknown' ? 'No key' : `${k.name}, confidence ${k.confidence}; or ${k.runnerUp}. Tuning ${k.tuning} cents` }),
    ...(tune.keys.length > 1 ? [el('h3', { textContent: 'Keys' }), el('ul', {}, ...tune.keys.map(s => go(s, s.name)))] : []),
    el('p', { textContent: `${tune.lufs} LUFS, range ${tune.lra} LU` }),
    el('h3', { textContent: 'Sections' }), el('ul', {}, ...tune.sections.map(s => go(s, `${s.label}: ${s.lufs} LUFS, ${s.key === 'unknown' ? 'no key' : s.key}${s.bpm ? `, ${s.bpm} BPM` : ''}`))),
    el('h3', { textContent: 'Chords' }), el('ul', {}, ...tune.chords.slice(0, 300).map(c => go(c, c.name))),
    ...(tune.notes?.length ? [el('h3', { textContent: 'Notes of a single voice' }), el('ul', {}, ...tune.notes.slice(0, 300).map(n => go(n, n.name)))] : []),
    el('p', { className: 'dim', textContent: 'Estimates: tempo may be half or double, chords are triads only.' }))
}

// ---------------------------------------------------------------- export

function download(name, href) { el('a', { href, download: name }).click() }
function downloadBlob(name, blob) {
  const u = URL.createObjectURL(blob)
  download(name, u)
  setTimeout(() => URL.revokeObjectURL(u), 10000)
}

function exportAudio() {
  const r = sel ?? { t0: 0, t1: track.duration }, pass = audible()
  const p = isFull(pass, nyq()) ? '' : `&pass=${pass.map(([a, b]) => `${a}-${b}`).join()}`
  const as = $('format').value, mp3 = as === 'mp3'
  if (mp3) toast('Encoding MP3, the download starts when it is ready')
  download('', `api/tracks/${track.id}/export.${mp3 ? 'mp3' : 'wav'}?t0=${r.t0}&t1=${r.t1}&signal=${signal}${mp3 ? '' : `&bits=${as}`}${p}`)
}

function exportCSV() {
  const q = v => `"${String(v).replaceAll('"', '""')}"`
  const rows = listed().map(f => [f.kind, f.title, f.t0.toFixed(4), f.t1.toFixed(4), f.f0.toFixed(1), f.f1.toFixed(1), f.severity, f.detail])
  downloadBlob(`${track.name} findings.csv`, new Blob([[['kind', 'title', 'start_s', 'end_s', 'low_hz', 'high_hz', 'severity', 'detail'], ...rows].map(r => r.map(q).join()).join('\r\n')], { type: 'text/csv' }))
}

function exportPNG() {
  const was = hover
  hover = null
  paint()
  const parts = [['', 'ruler'], ['faxis', 'spec']], r = devicePixelRatio, ax = $('faxis').width, head = Math.round(26 * r)
  const c = el('canvas', { width: ax + $('spec').width, height: head + $('ruler').height + $('spec').height }), g = c.getContext('2d')
  g.fillStyle = SURFACE
  g.fillRect(0, 0, c.width, c.height)
  g.fillStyle = INK
  g.font = `${13 * r}px system-ui, sans-serif`
  g.textBaseline = 'middle'
  g.fillText(`${track.name}  ·  FFT ${opt.nfft} ${opt.window}${signal ? `  ·  ${signal}` : ''}  ·  ${levels().join(' to ')} ${{ rel: 'dB above noise', lines: 'dB above neighbouring frequencies' }[against()] ?? 'dBFS'}`, 8 * r, head / 2)
  let y = head
  for (const [a, b] of parts) { if (a) g.drawImage($(a), 0, y); g.drawImage($(b), ax, y); y += $(b).height }
  g.drawImage($('over'), ax, y - $('over').height)
  c.toBlob(b => downloadBlob(`${track.name} spectrogram.png`, b))
  hover = was
}

// ---------------------------------------------------------------- wiring

const on = (id, ev, f) => $(id).addEventListener(ev, f)
const press = id => { const b = $(id); b.ariaPressed = String(b.ariaPressed !== 'true'); return b.ariaPressed === 'true' }

$('map').replaceChildren(...sc.COLORMAPS.map(m => el('option', { value: m, textContent: m[0].toUpperCase() + m.slice(1) })))
for (const id of ['nfft', 'window', 'ch', 'scale', 'map', 'floor', 'ceil', 'layout']) {
  const name = () => (id === 'floor' || id === 'ceil' ? against() : '') + id
  $(id).value = opt[name()]
  if (!$(id).value) $(id).value = opt[name()] = defaults[name()]
  on(id, 'change', () => {
    let v = $(id).value
    if (id === 'floor' || id === 'ceil') {
      const [lo, hi] = against() ? [-20, 90] : [-140, 10], [a, b] = levels(), gap = opt.lines ? 5 : 10
      v = Number.isFinite(parseFloat(v)) ? clamp(parseFloat(v), lo, hi) : defaults[name()]
      v = id === 'floor' ? Math.min(v, b - gap) : Math.max(v, a + gap)
      $(id).value = v
    }
    opt[name()] = v
    localStorage.setItem('spectre', JSON.stringify(opt))
    paintLegend()
    if (!track) return
    if (id === 'scale') setView({ ...view, f0: view.f0 <= 20 ? 0 : view.f0 })
    if (id === 'layout') setBands()
    if (['nfft', 'window', 'ch'].includes(id)) { load(0); loadAverage() }
    draw()
  })
}
paintLegend()
const showRel = () => {
  for (const id of ['rel', 'lines']) $(id).ariaPressed = String(against() === id)
  for (const id of ['floor', 'ceil']) {
    $(id).min = against() ? -20 : -140
    $(id).max = against() ? 90 : 10
    $(id).value = opt[against() + id]
  }
}
showRel()
for (const id of ['rel', 'lines']) on(id, 'click', () => {
  const now = against() !== id
  opt.rel = opt.lines = false
  opt[id] = now
  localStorage.setItem('spectre', JSON.stringify(opt))
  showRel()
  load(0)
  draw()
})
on('signal', 'change', e => setSignal(e.target.value))
for (const b of document.querySelectorAll('#tab-repair [data-op]')) b.addEventListener('click', () => addEdit(b.dataset.op))
on('learn', 'click', () => {
  if (!sel || sel.t1 - sel.t0 < 0.1) return toast('Select at least 0.1 s with noise only')
  sample = [sel.t0, sel.t1]
  renderRecipe()
})
on('process', 'click', process)
on('selfind', 'click', findSimilar)
on('authentic', 'click', checkAuthenticity)
on('lasso', 'click', () => press('lasso'))
on('selsave', 'click', guard(async () => {
  const as = $('format').value
  const name = `${track.name} ${sel.t0.toFixed(2)}-${sel.t1.toFixed(2)} s.${as === 'mp3' ? 'mp3' : 'wav'}`
  downloadBlob(name, await extract(as))
}))
on('tune', 'click', analyseMusic)
on('compare', 'click', compareTracks)

on('open', 'click', () => $('file').click())
on('file', 'change', e => { importFiles([...e.target.files]); e.target.value = '' })
on('yt', 'submit', guard(async e => {
  e.preventDefault()
  const url = $('yturl').value.trim()
  if (!url) return
  const t = await (await api('POST', 'youtube', JSON.stringify({ url }))).json()
  $('yturl').value = ''
  location.hash = t.id
  refresh()
}))
on('tracks', 'change', e => { location.hash = e.target.value })
on('delete', 'click', guard(async () => {
  const o = $('tracks').selectedOptions[0]
  if (!o || !confirm(`Delete “${o.textContent}” from the library? The original file is not touched.${library.some(v => v.parent === o.value) ? ' Versions made from it remain, but can no longer be compared with it.' : ''}`)) return
  await api('DELETE', `tracks/${o.value}`)
  location.hash = ''
  refresh()
}))
window.addEventListener('hashchange', () => refresh())

on('play', 'click', toggle)
on('loop', 'click', () => { press('loop'); if (sel) playSel = true })
on('follow', 'click', () => press('follow'))
on('speed', 'change', e => { player.speed = +e.target.value })
on('volume', 'input', e => player.setVolume(e.target.value ** 2))
on('tin', 'click', () => zoomTime(0.5)); on('tout', 'click', () => zoomTime(2))
on('fin', 'click', () => moveFreq(0.7)); on('fout', 'click', () => moveFreq(1 / 0.7))
on('fit', 'click', fit); on('back', 'click', back)
on('png', 'click', exportPNG); on('csv', 'click', exportCSV); on('export', 'click', exportAudio)
on('help', 'click', () => $('helpbox').showModal())

const zoomSelection = () => sel && setView({ t0: sel.t0, t1: sel.t1, f0: sel.f0 ?? view.f0, f1: sel.f1 ?? view.f1 }, true)
on('selplay', 'click', playSelection); on('selzoom', 'click', zoomSelection)
on('selmute', 'click', () => custom('mute')); on('selsolo', 'click', () => custom('solo'))
on('selmark', 'click', addMarker); on('selclear', 'click', () => setSelection(null))
on('addmark', 'click', addMarker)
on('allon', 'click', () => { muted.clear(); solo.clear(); cuts = []; applyBands() })
on('sort', 'change', renderFindings)
on('showboxes', 'change', draw)
on('rescan', 'click', guard(async () => {
  await api('POST', `tracks/${track.id}/analyze`, JSON.stringify({ sensitivity: +$('sens').value }))
  refresh()
}))
on('birds', 'click', guard(async () => {
  await api('POST', `tracks/${track.id}/birds`, JSON.stringify({ sensitivity: +$('sens').value }))
  seen = '' // report the outcome even if it comes before the next poll
  refresh()
}))
for (const b of document.querySelectorAll('nav button')) b.addEventListener('click', () => openTab(b.dataset.tab))

selectable('over', true); selectable('wave', false); selectable('ruler', false)
on('over', 'pointerleave', () => { hover = null; $('tip').hidden = true; draw() })
on('lanes', 'wheel', e => wheel(e, local(e).x))
on('lanes', 'click', e => { if (track) flip(muted, clamp(Math.floor((1 - local(e).y) * bands.length), 0, bands.length - 1)) })
on('spectrum', 'pointermove', e => { slicePointer = local(e).x * local(e).w; if (track) paintSpectrum() })
on('spectrum', 'pointerleave', () => { slicePointer = null; if (track) paintSpectrum() })

on('faxis', 'wheel', e => wheel(e, 0, true))
on('faxis', 'dblclick', () => track && setView({ ...view, f0: 0, f1: nyq() }))
let axisY = null
on('faxis', 'pointerdown', e => { axisY = local(e).y; $('faxis').setPointerCapture(e.pointerId) })
on('faxis', 'pointermove', e => { if (axisY != null && track) { const y = local(e).y; moveFreq(1, 0.5, y - axisY); axisY = y } })
on('faxis', 'pointerup', () => { axisY = null })

const jump = e => { const t = local(e).x * track.duration, d = span(); setView({ ...view, t0: t - d / 2, t1: t + d / 2 }) }
on('overview', 'pointerdown', e => {
  if (!track) return
  $('overview').setPointerCapture(e.pointerId)
  // With everything in view there is nowhere to move, so the click seeks.
  if (span() > 0.999 * track.duration) seek(local(e).x * track.duration)
  else jump(e)
})
on('overview', 'pointermove', e => { if (e.buttons === 1 && track) jump(e) })
on('overview', 'wheel', e => wheel(e, 0.5))

document.addEventListener('keydown', e => {
  // The list keeps the focus after a recording is picked; Space plays it.
  const picked = e.key === ' ' && e.target === $('tracks')
  if (!picked && e.target.matches('input:not([type=range]):not([type=checkbox]), select') || e.metaKey || e.ctrlKey || e.altKey || $('helpbox').open) return
  if (e.key === '?') return $('helpbox').showModal()
  if (!track) return
  // Space on a focused button must press only that button.
  if (e.key === ' ' && e.target.matches('button, input')) return
  if (e.key.startsWith('Arrow') && e.target.matches('input')) return
  const move = d => seek(player.time + d * span() * (e.shiftKey ? 0.1 : 0.01))
  const action = {
    ' ': toggle, ArrowLeft: () => move(-1), ArrowRight: () => move(1),
    '+': () => zoomTime(0.5), '=': () => zoomTime(0.5), '-': () => zoomTime(2), 0: fit,
    z: zoomSelection, Backspace: back, n: () => nextFinding(1), p: () => nextFinding(-1),
    l: () => $('loop').click(), a: () => $('lasso').click(), s: playSelection, m: addMarker, Escape: () => setSelection(null),
  }[e.key.length === 1 ? e.key.toLowerCase() : e.key]
  if (action) { e.preventDefault(); action() }
})

document.addEventListener('dragover', e => { e.preventDefault(); document.body.classList.add('drag') })
document.addEventListener('dragleave', e => { if (!e.relatedTarget) document.body.classList.remove('drag') })
document.addEventListener('drop', e => {
  e.preventDefault()
  document.body.classList.remove('drag')
  if (e.dataTransfer.files.length) importFiles([...e.dataTransfer.files])
})

new ResizeObserver(() => { draw(); if (track && full) load(300) }).observe($('stage'))

enable()
refresh()
guard(async () => {
  const h = await (await api('GET', 'health')).json()
  const miss = []
  if (!h.ffmpeg) miss.push('ffmpeg is not installed, so recordings can not be imported (brew install ffmpeg).')
  if (!h.ytdlp) miss.push('YouTube is off until you run “spectre setup”.')
  $('health').textContent = miss.join(' ')
})()
