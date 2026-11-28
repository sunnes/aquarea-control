import { useCallback, useState } from 'react'

export type Theme = 'light' | 'dark'

const KEY = 'aquarea-theme'

/** The theme the viewer chose, or null to follow the system. Storage may be unavailable. */
function stored(): Theme | null {
  try {
    const v = localStorage.getItem(KEY)
    return v === 'light' || v === 'dark' ? v : null
  } catch {
    return null
  }
}

function systemTheme(): Theme {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-color-scheme: dark)').matches
    ? 'dark'
    : 'light'
}

/** Puts a chosen theme on <html data-theme>; without one the CSS follows the system. */
export function applyStoredTheme(): void {
  const t = stored()
  if (t) document.documentElement.dataset.theme = t
  else delete document.documentElement.dataset.theme
}

/** The current theme and a toggle that switches it and remembers the choice. */
export function useTheme(): { theme: Theme; toggle: () => void } {
  const [theme, setTheme] = useState<Theme>(() => {
    applyStoredTheme()
    return stored() ?? systemTheme()
  })
  const toggle = useCallback(() => {
    setTheme((t) => {
      const next: Theme = t === 'dark' ? 'light' : 'dark'
      document.documentElement.dataset.theme = next
      try {
        localStorage.setItem(KEY, next)
      } catch {
        // not remembered; the switch still applies to this page
      }
      return next
    })
  }, [])
  return { theme, toggle }
}
