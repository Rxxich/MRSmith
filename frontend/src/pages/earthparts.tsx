import { useContext, useEffect, useRef, useState, type CSSProperties } from 'react'
import { SIGNS } from '../earth/signs'
import { fmtNum, plural } from '../lib/format'
import type { MapKind } from '../lib/types'
import { Counter } from '../ui/counter'
import { LayerColors } from './mapparts'

/** The sign of a layer: the same thin lines in the filters, the cards, the journal and on the Earth. */
export function Sign({ kind, size = 16 }: { kind: MapKind; size?: number }) {
  const color = useContext(LayerColors)[kind]
  return (
    <svg className="earth-sign" style={{ '--c': color } as CSSProperties} width={size} height={size} viewBox="0 0 24 24" aria-hidden>
      {SIGNS[kind].map((d) => (
        <path key={d} d={d} />
      ))}
    </svg>
  )
}

const CALM_MS = 3_000
/** A number that rolls like the others of the panel, every three seconds at most: events come faster than its digits settle. Out of sight it does not roll. */
export function Num({ value, forms, seen = true }: { value: number; forms?: [string, string, string]; seen?: boolean }) {
  const [shown, setShown] = useState(value)
  const last = useRef(-CALM_MS)
  useEffect(() => {
    if (value === shown || !seen) return
    const t = window.setTimeout(
      () => {
        last.current = performance.now()
        setShown(value)
      },
      Math.max(0, last.current + CALM_MS - performance.now()),
    )
    return () => window.clearTimeout(t)
  }, [value, shown, seen])
  return (
    <>
      {seen ? <Counter value={shown} /> : fmtNum(value)}
      {forms && ` ${plural(seen ? shown : value, forms)}`}
    </>
  )
}

/** "Falkenstein, Германия": the country a tone lower. */
export function Town({ place }: { place?: string }) {
  if (!place) return <span className="truncate muted">место неизвестно</span>
  const at = place.indexOf(', ')
  return (
    <span className="truncate">
      {at < 0 ? place : place.slice(0, at)}
      {at >= 0 && <span className="muted"> {place.slice(at + 2)}</span>}
    </span>
  )
}
