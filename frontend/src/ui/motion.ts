import { useAutoAnimate } from '@formkit/auto-animate/react'

/**
 * A ref for a list whose rows come, go and move smoothly (AutoAnimate: the
 * browser's own animations, a few hundred bytes of work per change). It
 * keeps still for people who asked the system for less motion.
 */
export function useListMotion<T extends HTMLElement>() {
  const [ref] = useAutoAnimate<T>({ duration: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' })
  return ref
}
