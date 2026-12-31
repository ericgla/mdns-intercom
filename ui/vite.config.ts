import {execFileSync} from 'node:child_process'
import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import {defineConfig} from 'vite'

// The commit's date and ID, or the build date where there is no Git repository, as in Docker.
function version() {
  if (process.env.VERSION) return process.env.VERSION
  const git = (...args: string[]) => execFileSync('git', args, {encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore']}).trim()
  try {
    return git('show', '-s', '--date=format:%Y.%m.%d', '--format=%cd-%h') + (git('status', '--porcelain') && '-modified')
  } catch {
    return new Date().toISOString().slice(0, 10).replaceAll('-', '.')
  }
}

export default defineConfig({
  define: {__VERSION__: JSON.stringify(version())},
  plugins: [react(), tailwindcss()],
  resolve: {alias: {'@': path.resolve(import.meta.dirname, 'src')}},
  // The Go bridge embeds this folder. Its CSP blocks data: URLs, so never inline assets.
  build: {outDir: '../web', emptyOutDir: true, assetsInlineLimit: 0},
})
