import { useId, useRef, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { ApiError, login } from '../api'

export default function Login() {
  const navigate = useNavigate()
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    if (!password) {
      input.current?.focus()
      return
    }
    setBusy(true)
    setError(null)
    try {
      await login(password)
      navigate('/', { replace: true })
      return
    } catch (err) {
      setError(loginError(err))
      setPassword('')
      input.current?.focus()
    }
    setBusy(false)
  }

  const errId = `${id}-err`
  return (
    <main className="login">
      <form className="login-card" onSubmit={onSubmit} noValidate>
        <div className="brand brand-lg">
          <span className="brand-mark" aria-hidden="true" />
          <span className="brand-name">Aquarea</span>
        </div>
        <h1 className="login-title">Sign in</h1>
        <p className="login-sub">Owner access to the heat pump.</p>
        <label className="field-label" htmlFor={`${id}-pw`}>
          Password
        </label>
        <input
          ref={input}
          id={`${id}-pw`}
          className="input"
          type="password"
          name="password"
          autoComplete="current-password"
          autoFocus
          required
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errId : undefined}
        />
        <div className="login-error-slot">
          {error && (
            <p id={errId} className="form-error" role="alert">
              {error}
            </p>
          )}
        </div>
        <button type="submit" className="btn btn-primary btn-block" disabled={busy}>
          {busy ? 'Signing in…' : 'Sign in'}
        </button>
      </form>
    </main>
  )
}

function loginError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 401) return 'Wrong password. Try again.'
    if (err.status === 429) {
      return err.retryAfter != null
        ? `Too many attempts. Try again in ${err.retryAfter} s.`
        : 'Too many attempts. Wait a minute and try again.'
    }
    if (err.status === 0) return 'The server cannot be reached. Check the connection.'
  }
  return 'Sign-in failed. Try again in a moment.'
}
