import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import {defineConfig} from 'vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {alias: {'@': path.resolve(import.meta.dirname, 'src')}},
  // The Go bridge embeds this folder. Its CSP blocks data: URLs, so never inline assets.
  build: {outDir: '../web', emptyOutDir: true, assetsInlineLimit: 0},
})
