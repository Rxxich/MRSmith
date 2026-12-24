import { useEffect, useRef } from 'react'

const WAIT = 420
/** A second hint right after the first needs no wait: the hand is reading them. */
const NEAR = 500

/**
 * The words of `title`, drawn by the panel: sooner than the browser's own,
 * in the same look everywhere. While a hint is up the attribute is off the
 * element, so the browser does not show a second one.
 */
export function Hints() {
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const tip = box.current
    if (!tip || typeof tip.showPopover !== 'function') return
    let el: HTMLElement | null = null
    let text = ''
    let timer = 0
    let watch = 0
    let gone = 0

    const hide = () => {
      window.clearTimeout(timer)
      window.clearInterval(watch)
      if (el && text && !el.hasAttribute('title') && el.dataset.hinted) el.setAttribute('title', text)
      if (el) delete el.dataset.hinted
      el = null
      text = ''
      if (tip.matches(':popover-open')) {
        gone = Date.now()
        tip.classList.remove('is-on')
        tip.hidePopover()
      }
    }
    const show = () => {
      if (!el?.isConnected) return hide()
      tip.textContent = text
      tip.showPopover()
      const a = el.getBoundingClientRect()
      const b = tip.getBoundingClientRect()
      const gap = 8
      const under = a.bottom + gap + b.height <= innerHeight || a.top < b.height + gap
      const x = Math.min(innerWidth - b.width - 8, Math.max(8, a.left + a.width / 2 - b.width / 2))
      tip.style.left = `${Math.round(x)}px`
      tip.style.top = `${Math.round(under ? Math.min(innerHeight - b.height - 4, a.bottom + gap) : a.top - b.height - gap)}px`
      tip.classList.add('is-on')
      watch = window.setInterval(() => !el?.isConnected && hide(), 200)
    }
    const take = (target: EventTarget | null, wait: number) => {
      const at = target instanceof Element ? target.closest<HTMLElement>('[title], [data-hinted], .truncate') : null
      if (at === el) return
      hide()
      if (!at || !(at instanceof HTMLElement)) return
      const own = at.getAttribute('title')
      if (own) {
        at.removeAttribute('title')
        at.dataset.hinted = '1'
        text = own
      } else if (at.classList.contains('truncate') && at.scrollWidth > at.clientWidth + 1) text = at.textContent || ''
      if (!text.trim()) return
      el = at
      timer = window.setTimeout(show, Date.now() - gone < NEAR ? 0 : wait)
    }
    const over = (e: PointerEvent) => e.pointerType === 'mouse' && !e.buttons && take(e.target, WAIT)
    const out = (e: PointerEvent) => e.relatedTarget === null && hide()
    const focus = (e: FocusEvent) => e.target instanceof Element && e.target.matches(':focus-visible') && take(e.target, 700)

    const opt = { passive: true, capture: true }
    document.addEventListener('pointerover', over, opt)
    document.addEventListener('pointerout', out, opt)
    document.addEventListener('focusin', focus)
    for (const n of ['pointerdown', 'keydown', 'wheel', 'scroll'] as const) window.addEventListener(n, hide, opt)
    return () => {
      hide()
      document.removeEventListener('pointerover', over, opt)
      document.removeEventListener('pointerout', out, opt)
      document.removeEventListener('focusin', focus)
      for (const n of ['pointerdown', 'keydown', 'wheel', 'scroll'] as const) window.removeEventListener(n, hide, opt)
    }
  }, [])
  return <div className="hint" ref={box} popover="manual" role="tooltip" />
}
