/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { devProxy, normaliseBase } from './vite.helpers'

const base = normaliseBase(process.env.VITE_BASE_PATH)

export default defineConfig({
  base,
  plugins: [react()],
  // Dev only: forward the API to a running Go server (see vite.helpers.ts).
  server: { proxy: devProxy(base, process.env.VITE_API_TARGET) },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // The CSP forbids inline scripts; keep the module preload polyfill out.
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test-setup.ts'],
  },
})
