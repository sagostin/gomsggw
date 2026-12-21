/** Round axis ticks from 0 to a clean maximum at or above `max`. */
export function niceTicks(max: number, count = 4): number[] {
  if (!(max > 0)) return [0, 1]
  const raw = max / count
  const mag = Math.pow(10, Math.floor(Math.log10(raw)))
  const norm = raw / mag
  const step = (norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 5 ? 5 : 10) * mag
  const top = Math.ceil(max / step) * step
  const ticks: number[] = []
  for (let v = 0; v <= top + step / 2; v += step) ticks.push(Math.round(v * 1e6) / 1e6)
  return ticks
}

/** Compact axis label: full under 10,000, then 10K / 1.2M. */
export function tickLabel(v: number, axisMax: number): string {
  if (axisMax < 10_000) return v.toLocaleString()
  return new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 }).format(v)
}

/** Evenly spaced indices for about `count` x-axis labels. */
export function tickIndices(length: number, count = 6): number[] {
  if (length <= 1) return length ? [0] : []
  const step = Math.max(1, Math.round((length - 1) / (count - 1)))
  const out: number[] = []
  for (let i = 0; i < length; i += step) out.push(i)
  return out
}
