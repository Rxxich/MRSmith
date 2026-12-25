import { useAutoAnimate } from '@formkit/auto-animate/react'

/**
 * A ref for a list whose rows come, go and move smoothly (AutoAnimate: the
 * browser's own animations, a few hundred bytes of work per change). It
 * keeps still for people who asked the system for less motion.
 */
export function useListMotion<T extends HTMLElement>() {
  return useListMotionSwitch<T>()[0]
}

/** The same with a switch, for a list whose rows are also moved by hand. */
export function useListMotionSwitch<T extends HTMLElement>() {
  return useAutoAnimate<T>({ duration: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' })
}
