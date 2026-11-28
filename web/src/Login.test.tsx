import { describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { json, mockFetch, renderApp, stateBody, tasksStatus } from './test-utils'

function submit(password: string) {
  fireEvent.change(screen.getByLabelText(/password/i), { target: { value: password } })
  fireEvent.click(screen.getByRole('button', { name: /sign in/i }))
}

describe('Login', () => {
  it('Login shows error on wrong password', async () => {
    mockFetch({ 'POST /api/login': () => json({ error: 'invalid password' }, 401) })
    renderApp('/login')
    expect(screen.queryByLabelText(/user/i)).toBeNull()
    submit('nope')
    expect(await screen.findByRole('alert')).toHaveTextContent(/wrong password/i)
    expect(screen.getByLabelText(/password/i)).toHaveValue('')
  })

  it('Login shows retry time on 429', async () => {
    mockFetch({
      'POST /api/login': () => json({ error: 'too many failed logins' }, 429, { 'Retry-After': '42' }),
    })
    renderApp('/login')
    submit('nope')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(/too many attempts/i)
    expect(alert).toHaveTextContent(/42 s/)
  })

  it('successful login opens the dashboard', async () => {
    mockFetch({
      'POST /api/login': () => json({ expiresAt: '2026-11-18T00:00:00Z' }),
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/login')
    submit('right')
    await waitFor(() => expect(screen.getByTestId('tank-temp')).toHaveTextContent('47.5'))
  })

  it('401 from any API call returns to login', async () => {
    mockFetch({
      'GET /api/state': () => json({ error: 'login required' }, 401),
      'GET /api/tasks/status': () => json({ error: 'login required' }, 401),
    })
    renderApp('/')
    expect(await screen.findByLabelText(/password/i)).toBeInTheDocument()
  })
})
