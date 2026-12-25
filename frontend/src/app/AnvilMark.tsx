export function AnvilMark({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="currentColor" aria-hidden>
      <path d="M3 10h20c0 3.6-2.7 6.1-6.3 6.6V19h3v3.5H9.3V19h3v-2.4C7.6 16 4.6 13.6 3 10Z" />
      <path d="M23 10h6c-.8 2-2.8 3.2-6.2 3.4.2-1.1.2-2.2.2-3.4Z" opacity=".62" />
      <rect x="7" y="24.5" width="15.3" height="2.5" rx="1" opacity=".62" />
    </svg>
  )
}
