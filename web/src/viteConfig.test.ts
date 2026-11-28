import { describe, expect, it } from 'vitest'
import { devProxy } from '../vite.helpers'

describe('vite dev server', () => {
  it('forwards the API under the base path to the Go server', () => {
    expect(devProxy('/', undefined)).toEqual({ '/api': { target: 'http://127.0.0.1:8080', changeOrigin: false } })
    expect(devProxy('/aquarea/', ' http://10.0.0.5:9000 ')).toEqual({
      '/aquarea/api': { target: 'http://10.0.0.5:9000', changeOrigin: false },
    })
  })
})
