// Search by words, forgiving: "ё" is "е", the wrong keyboard layout is read too.

const EN = "qwertyuiop[]asdfghjkl;'zxcvbnm,.`"
const RU = 'йцукенгшщзхъфывапролджэячсмитьбюё'
const swap = new Map([...[...EN].map((c, i) => [c, RU[i]] as const), ...[...RU].map((c, i) => [c, EN[i]] as const)])

export const norm = (s: string) => s.toLowerCase().replace(/ё/g, 'е')

/** What was meant if the keyboard was in the other language: "yjls" → "ноды". */
export const otherLayout = (s: string) => norm([...s.toLowerCase()].map((c) => swap.get(c) ?? c).join(''))

/** How well a text answers the words: 0 is not at all, more is better. */
export function score(text: string, words: string[]) {
  const t = norm(text)
  let sum = 0
  for (const w of words) {
    const i = t.indexOf(w)
    if (i < 0) return 0
    sum += i === 0 ? 4 : /[\s(«/.:·-]/.test(t[i - 1]) ? 3 : 1
  }
  return sum / words.length
}

const IP = /^(\d{1,3}(\.\d{1,3}){3}|[0-9a-f]*:[0-9a-f:]+)(\/\d{1,3})?$/i
const DOMAIN = /^([a-z0-9_*-]+\.)+[a-z][a-z0-9-]+$/i

/** An address or a domain, to look up in the rules and in the logs. */
export const looksLikeAddress = (s: string) => IP.test(s) || DOMAIN.test(s)
export const looksLikeIP = (s: string) => IP.test(s)
