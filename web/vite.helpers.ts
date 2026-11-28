// Pure helpers for vite.config.ts (kept apart so tests can import them
// without the Node globals the config itself uses).

// The app is served by the Go binary under BASE_PATH (for example /aquarea/
// behind nginx). Build with VITE_BASE_PATH set to that path.
export function normaliseBase(raw: string | undefined): string {
  let b = (raw ?? '').trim()
  if (b === '') return '/'
  if (!b.startsWith('/')) b = '/' + b
  if (!b.endsWith('/')) b += '/'
  return b
}

// `npm run dev` forwards ${BASE}api to the Go server (VITE_API_TARGET,
// default http://127.0.0.1:8080), which serves the API under the same base.
export function devProxy(base: string, rawTarget: string | undefined): Record<string, { target: string; changeOrigin: boolean }> {
  const target = (rawTarget ?? '').trim() || 'http://127.0.0.1:8080'
  return { [`${base}api`]: { target, changeOrigin: false } }
}
