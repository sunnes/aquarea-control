import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import { json, mockFetch, renderApp, stateBody, tasksStatus } from './test-utils'

function systemDark(dark: boolean) {
  vi.stubGlobal('matchMedia', (q: string) => ({
    matches: dark && q.includes('dark'),
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
}

function routes() {
  mockFetch({ 'GET /api/state': () => json(stateBody()), 'GET /api/tasks/status': () => json(tasksStatus()) })
}

describe('theme switch', () => {
  afterEach(() => {
    localStorage.clear()
    delete document.documentElement.dataset.theme
  })

  it('follows the system until pressed, then switches and remembers', async () => {
    systemDark(false)
    routes()
    renderApp('/')
    const btn = await screen.findByRole('button', { name: /switch to dark theme/i })
    expect(document.documentElement.dataset.theme).toBeUndefined()
    fireEvent.click(btn)
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(localStorage.getItem('aquarea-theme')).toBe('dark')
    fireEvent.click(screen.getByRole('button', { name: /switch to light theme/i }))
    expect(document.documentElement.dataset.theme).toBe('light')
    expect(localStorage.getItem('aquarea-theme')).toBe('light')
  })

  it('starts dark on a dark system', async () => {
    systemDark(true)
    routes()
    renderApp('/')
    expect(await screen.findByRole('button', { name: /switch to light theme/i })).toBeInTheDocument()
  })

  it('applies a remembered choice', async () => {
    systemDark(true)
    localStorage.setItem('aquarea-theme', 'light')
    routes()
    renderApp('/')
    expect(await screen.findByRole('button', { name: /switch to dark theme/i })).toBeInTheDocument()
    expect(document.documentElement.dataset.theme).toBe('light')
  })
})
