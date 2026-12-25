/**
 * The unsaved changes of «Защита» outlive a look at another page. What other
 * pages add to the exceptions meanwhile goes in here too: saving the draft
 * later would throw it out again.
 */
export interface Draft {
  excludeText: string
}

let kept: Draft | null = null

export const guardDraft = {
  get: <T extends Draft>() => kept as T | null,
  set: (d: Draft | null) => {
    kept = d
  },
  pass(ips: string[]) {
    if (!kept) return
    const have = new Set(kept.excludeText.split(/[\s,;]+/))
    const more = ips.filter((ip) => !have.has(ip))
    if (more.length) kept = { ...kept, excludeText: [kept.excludeText.trimEnd(), ...more].filter(Boolean).join('\n') }
  },
}
