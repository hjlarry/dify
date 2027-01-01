import type { XYPosition as GridPoint } from 'reactflow'
import type { LayoutEdge } from './grid-layout'
import { CARD_HEIGHT, CARD_WIDTH, COLUMN, ROW } from './grid-layout'

const CORNER_RADIUS = 12
function simplifyOrthogonalPoints(points: GridPoint[]): GridPoint[] {
  if (points.length <= 2) return points

  // Remove consecutive duplicate points
  const deduped: GridPoint[] = [points[0]!]
  for (let i = 1; i < points.length; i += 1) {
    const prev = deduped[deduped.length - 1]!
    const curr = points[i]!
    if (Math.hypot(curr.x - prev.x, curr.y - prev.y) > 0.5) deduped.push(curr)
  }

  if (deduped.length <= 2) return deduped

  // Collapse collinear intermediate points
  const collapsed: GridPoint[] = [deduped[0]!]
  for (let i = 1; i < deduped.length - 1; i += 1) {
    const prev = collapsed[collapsed.length - 1]!
    const curr = deduped[i]!
    const next = deduped[i + 1]!
    const sameX = Math.abs(prev.x - curr.x) < 0.5 && Math.abs(curr.x - next.x) < 0.5
    const sameY = Math.abs(prev.y - curr.y) < 0.5 && Math.abs(curr.y - next.y) < 0.5
    if (!sameX && !sameY) collapsed.push(curr)
  }
  collapsed.push(deduped[deduped.length - 1]!)

  return collapsed
}

/**
 * Converts an orthogonal polyline into an SVG path with straight segments
 * and smooth circular-arc rounded bends at every corner.
 */
export function buildRoundedOrthogonalPath(rawPoints: GridPoint[], radius = CORNER_RADIUS): string {
  const points = simplifyOrthogonalPoints(rawPoints)
  if (points.length === 0) return ''
  if (points.length === 1) return `M ${points[0]!.x} ${points[0]!.y}`

  const segments: string[] = [`M ${roundCoord(points[0]!.x)} ${roundCoord(points[0]!.y)}`]

  for (let i = 1; i < points.length - 1; i += 1) {
    const prev = points[i - 1]!
    const curr = points[i]!
    const next = points[i + 1]!

    const v1x = curr.x - prev.x
    const v1y = curr.y - prev.y
    const v2x = next.x - curr.x
    const v2y = next.y - curr.y

    const len1 = Math.hypot(v1x, v1y)
    const len2 = Math.hypot(v2x, v2y)

    if (len1 < 0.5 || len2 < 0.5) continue

    const ux1 = v1x / len1
    const uy1 = v1y / len1
    const ux2 = v2x / len2
    const uy2 = v2y / len2

    // If segments are collinear, draw a straight line to curr
    const cross = ux1 * uy2 - uy1 * ux2
    if (Math.abs(cross) < 0.01) {
      segments.push(`L ${roundCoord(curr.x)} ${roundCoord(curr.y)}`)
      continue
    }

    const r = Math.min(radius, len1 / 2, len2 / 2)
    const beforeX = curr.x - ux1 * r
    const beforeY = curr.y - uy1 * r
    const afterX = curr.x + ux2 * r
    const afterY = curr.y + uy2 * r
    const sweep = cross > 0 ? 1 : 0

    segments.push(`L ${roundCoord(beforeX)} ${roundCoord(beforeY)}`)
    segments.push(
      `A ${roundCoord(r)} ${roundCoord(r)} 0 0 ${sweep} ${roundCoord(afterX)} ${roundCoord(afterY)}`,
    )
  }

  const last = points[points.length - 1]!
  segments.push(`L ${roundCoord(last.x)} ${roundCoord(last.y)}`)
  return segments.join(' ')
}

function roundCoord(value: number): string {
  return Number(value.toFixed(2)).toString()
}

type IntervalSlot = {
  start: number
  end: number
}

/**
 * Greedy interval track allocator ensuring buses or corridor segments
 * with overlapping cross-axis spans receive distinct parallel tracks.
 */
function allocateTrackIndex(
  buckets: Map<number, IntervalSlot[][]>,
  bucketKey: number,
  a: number,
  b: number,
): number {
  const start = Math.min(a, b)
  const end = Math.max(a, b)
  const tracks = buckets.get(bucketKey) ?? []

  for (let i = 0; i < tracks.length; i += 1) {
    const overlaps = tracks[i]!.some((slot) => slot.start <= end + 2 && slot.end >= start - 2)
    if (!overlaps) {
      tracks[i]!.push({ start, end })
      return i
    }
  }

  tracks.push([{ start, end }])
  buckets.set(bucketKey, tracks)
  return tracks.length - 1
}

export type Route = {
  path: string
  label: GridPoint
  end: GridPoint
}

function groupEdges(edges: LayoutEdge[], by: 'source' | 'target') {
  const groups = new Map<string, LayoutEdge[]>()
  for (const edge of edges) {
    const group = groups.get(edge[by]) ?? []
    group.push(edge)
    groups.set(edge[by], group)
  }
  return groups
}

// Same shared stems as the minimap preview. Work with actual positions as well
// as grid cells so a connector follows its card throughout a drag.
export function routeEdges(positions: Map<string, GridPoint>, edges: LayoutEdge[]) {
  const routes = new Map<string, Route>()
  const paths = edges.filter((edge) => positions.has(edge.source) && positions.has(edge.target))
  const incoming = groupEdges(paths, 'target')
  const outgoing = groupEdges(paths, 'source')
  const sourceTracks = new Map<number, IntervalSlot[][]>()
  const targetTracks = new Map<number, IntervalSlot[][]>()
  const corridors = new Map<number, IntervalSlot[][]>()
  const stems = new Map<string, number>()
  const joins = new Map<string, number>()
  const rows = new Map<number, number[]>()
  for (const { x, y } of positions.values()) {
    const row = rows.get(y) ?? []
    row.push(x)
    rows.set(y, row)
  }
  for (const [id, { x, y }] of positions) {
    const fan = outgoing.get(id) ?? []
    const merge = incoming.get(id) ?? []
    const targets = fan.map((edge) => positions.get(edge.target)!.y)
    const sources = merge.map((edge) => positions.get(edge.source)!.y)
    if (targets.some((ty) => ty !== y)) {
      const track = allocateTrackIndex(
        sourceTracks,
        x,
        Math.min(y, ...targets),
        Math.max(y, ...targets),
      )
      stems.set(id, x + CARD_WIDTH + 30 + Math.min(3, track) * 14)
    }
    if (sources.length > 1 && sources.some((sy) => sy !== y)) {
      const track = allocateTrackIndex(
        targetTracks,
        x,
        Math.min(y, ...sources),
        Math.max(y, ...sources),
      )
      joins.set(id, x - 30 - Math.min(3, track) * 14)
    }
  }
  for (const edge of paths) {
    const from = positions.get(edge.source)!
    const to = positions.get(edge.target)!
    const siblings = outgoing.get(edge.source)!.filter((other) => other.target === edge.target)
    const rank = siblings.indexOf(edge) - (siblings.length - 1) / 2
    const offset = rank * Math.min(24, (CARD_HEIGHT - 20) / Math.max(1, siblings.length - 1))
    const start = { x: from.x + CARD_WIDTH, y: from.y + CARD_HEIGHT / 2 + offset }
    const end = { x: to.x, y: to.y + CARD_HEIGHT / 2 + offset }
    const gap = end.x - start.x
    const merge = outgoing.get(edge.source)!.length === 1 && joins.has(edge.target)
    let label: GridPoint
    let points: GridPoint[]
    const skip =
      to.x - from.x > COLUMN &&
      (from.y !== to.y || rows.get(from.y)!.some((x) => x > from.x && x < to.x))
    if (gap < 36 || skip) {
      // Jumping over a column or crossing back: run between rows, not through a card.
      const corridor = (to.y > from.y ? from.y + ROW : from.y) - (ROW - CARD_HEIGHT) / 2
      const track = allocateTrackIndex(corridors, corridor, start.x, end.x)
      const y = corridor + (track % 2 ? -1 : 1) * Math.min(18, Math.ceil(track / 2) * 9)
      const left = stems.get(edge.source) ?? start.x + 30
      const right = joins.get(edge.target) ?? end.x - 30
      points = [
        start,
        { x: left, y: start.y },
        { x: left, y },
        { x: right, y },
        { x: right, y: end.y },
        end,
      ]
      label = { x: left + Math.sign(right - left) * Math.min(110, Math.abs(right - left) / 2), y }
    } else {
      const bend = merge ? joins.get(edge.target) : stems.get(edge.source)
      const x = Math.max(start.x + 16, Math.min(bend ?? (start.x + end.x) / 2, end.x - 16))
      points = [start, { x, y: start.y }, { x, y: end.y }, end]
      label = merge
        ? { x: (x + start.x) / 2, y: start.y }
        : { x: ((bend ? x : start.x) + end.x) / 2, y: end.y }
    }
    routes.set(edge.id, { path: buildRoundedOrthogonalPath(points), label, end })
  }
  return routes
}
