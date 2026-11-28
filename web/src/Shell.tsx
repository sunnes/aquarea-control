import { useState } from 'react'
import { NavLink, Outlet, useNavigate } from 'react-router'
import { ApiError, logout } from './api'
import { useTheme } from './theme'

const NAV = [
  { to: '/', label: 'Dashboard', end: true },
  { to: '/parameters', label: 'Parameters' },
  { to: '/tasks', label: 'Tasks' },
  { to: '/history', label: 'History' },
  { to: '/settings', label: 'Settings' },
]

export default function Shell() {
  const navigate = useNavigate()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { theme, toggle } = useTheme()

  async function onLogout() {
    setBusy(true)
    setError(null)
    try {
      await logout()
    } catch (err) {
      // A 401 means the session is already gone: that is logged out too.
      if (!(err instanceof ApiError && err.status === 401)) {
        setError(
          err instanceof ApiError && err.status !== 0
            ? `Could not log out: ${err.message}. Try again.`
            : 'Could not log out: the server cannot be reached. Try again.',
        )
        setBusy(false)
        return
      }
    }
    navigate('/login', { replace: true })
  }

  return (
    <div className="shell">
      <header className="topbar">
        <div className="topbar-inner">
          <div className="brand">
            <span className="brand-mark" aria-hidden="true" />
            <span className="brand-name">Aquarea</span>
          </div>
          <nav className="nav" aria-label="Main">
            {NAV.map((n) => (
              <NavLink key={n.to} to={n.to} end={n.end} className="nav-link">
                {n.label}
              </NavLink>
            ))}
          </nav>
          <div className="topbar-actions">
            <button
              type="button"
              className="btn btn-quiet btn-theme"
              onClick={toggle}
              aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
              title={theme === 'dark' ? 'Light theme' : 'Dark theme'}
            >
              <span aria-hidden="true">{theme === 'dark' ? '☀' : '☾'}</span>
            </button>
            <button type="button" className="btn btn-quiet btn-logout" onClick={onLogout} disabled={busy}>
              {busy ? 'Logging out…' : 'Log out'}
            </button>
          </div>
        </div>
      </header>
      <main className="content">
        {error && (
          <div className="banner banner-danger banner-top" role="alert">
            {error}
          </div>
        )}
        <Outlet />
      </main>
    </div>
  )
}
