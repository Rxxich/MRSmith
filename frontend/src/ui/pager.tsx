import { type ReactNode, useEffect, useState } from 'react'
import { IconCheck, IconChevronLeft, IconChevronRight, IconSelector } from '@tabler/icons-react'
import { fmtNum } from '../lib/format'
import { Button } from './core'
import { Menu } from './menu'

/** How many rows a page of a list may have. */
const SIZES = [10, 15, 20, 25, 30, 50, 100]
const USUAL = 20

export interface Pages {
  page: number
  size: number
  /** Rows before this page. */
  offset: number
  go: (page: number) => void
  resize: (size: number) => void
}

function kept(name: string) {
  try {
    const v = Number(localStorage.getItem(`mrsmith.rows.${name}`))
    return SIZES.includes(v) ? v : USUAL
  } catch {
    return USUAL
  }
}

/**
 * The page of a list and how many rows it has: the number is remembered per
 * list, and new filters (another key) start from the first page.
 */
export function usePages(name: string, key: string): Pages {
  const [size, setSize] = useState(() => kept(name))
  const [at, setAt] = useState({ key, page: 0 })
  const page = at.key === key ? at.page : 0
  return {
    page,
    size,
    offset: page * size,
    go: (p) => setAt({ key, page: p }),
    resize: (n) => {
      try {
        localStorage.setItem(`mrsmith.rows.${name}`, String(n))
      } catch {
        /* private window: for this visit only */
      }
      // the first row in sight stays on the page
      setAt({ key, page: Math.floor((page * size) / n) })
      setSize(n)
    },
  }
}

/** Under a long list: which rows these are, how many to show, and the way to the others. */
export function Pager({ at, total, children }: { at: Pages; total: number; children?: ReactNode }) {
  const { page, size, go } = at
  const pages = Math.max(1, Math.ceil(total / size))
  // The list has become shorter than the page one is on.
  const gone = page > 0 && page >= pages
  useEffect(() => {
    if (gone) go(pages - 1)
  }, [gone, pages]) // eslint-disable-line react-hooks/exhaustive-deps
  if (total <= SIZES[0] && !children) return null
  const from = Math.min(total, page * size + 1)
  const to = Math.min(total, (page + 1) * size)
  return (
    <nav className="pager" aria-label="Страницы">
      <span className="small muted tnum">
        {fmtNum(from)}–{fmtNum(to)} из {fmtNum(total)}
      </span>
      {children}
      {total > SIZES[0] && (
        <span className="pager-size">
          <span className="small muted" aria-hidden>
            Строк на странице
          </span>
          <Menu
            label={`Строк на странице: ${size}`}
            narrow
            size="sm"
            text={
              <>
                {size}
                <IconSelector size={14} aria-hidden />
              </>
            }
            items={SIZES.map((n) => ({ label: String(n), checked: n === size, note: n === size ? <IconCheck size={15} aria-hidden /> : undefined, onClick: () => at.resize(n) }))}
          />
        </span>
      )}
      {pages > 1 && (
        <span className="pager-nav">
          <Button size="sm" variant="ghost" iconOnly aria-label="В начало" disabled={page === 0} onClick={() => go(0)}>
            «
          </Button>
          <Button size="sm" variant="ghost" iconOnly icon={<IconChevronLeft size={16} />} aria-label="Назад" disabled={page === 0} onClick={() => go(page - 1)} />
          <span className="small tnum pager-at">
            {fmtNum(Math.min(page + 1, pages))} / {fmtNum(pages)}
          </span>
          <Button size="sm" variant="ghost" iconOnly icon={<IconChevronRight size={16} />} aria-label="Вперёд" disabled={page >= pages - 1} onClick={() => go(page + 1)} />
          <Button size="sm" variant="ghost" iconOnly aria-label="В конец" disabled={page >= pages - 1} onClick={() => go(pages - 1)}>
            »
          </Button>
        </span>
      )}
    </nav>
  )
}
