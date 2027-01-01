// Free-form selections: closed polygons of points [time, frequency].

/** Frequency intervals inside of the polygon at time t, even-odd rule. Mirrors
 * internal/restore/lasso.go. */
export function spans(lasso, t) {
  const cut = []
  lasso.forEach((a, i) => {
    const b = lasso[(i + 1) % lasso.length]
    if ((a[0] <= t) !== (b[0] <= t)) cut.push(a[1] + (b[1] - a[1]) * (t - a[0]) / (b[0] - a[0]))
  })
  cut.sort((a, b) => a - b)
  return Array.from({ length: cut.length >> 1 }, (_, i) => [cut[2 * i], cut[2 * i + 1]])
}

/**
 * Turns a path of screen points {x, y} into a polygon. Long edges get extra
 * points, because a straight line on a logarithmic axis is a curve in Hz.
 */
export function polygon(path, toPoint, most = 600) {
  const keep = Math.max(1, Math.ceil(path.length / (most / 2)))
  const p = path.filter((_, i) => i % keep === 0), out = []
  const total = p.reduce((s, a, i) => { const b = p[(i + 1) % p.length]; return s + Math.hypot(b.x - a.x, b.y - a.y) }, 0)
  const step = Math.max(8, total / (most / 2))
  p.forEach((a, i) => {
    const b = p[(i + 1) % p.length], n = Math.max(1, Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / step))
    for (let k = 0; k < n; k++) out.push(toPoint(a.x + (b.x - a.x) * k / n, a.y + (b.y - a.y) * k / n))
  })
  return out
}

/** Selection with its bounding box, or null if it has no area. */
export function enclose(lasso) {
  const t = lasso.map(p => p[0]), f = lasso.map(p => p[1])
  const s = { t0: Math.min(...t), t1: Math.max(...t), f0: Math.min(...f), f1: Math.max(...f), lasso }
  return lasso.length >= 3 && s.t1 > s.t0 && s.f1 > s.f0 ? s : null
}
