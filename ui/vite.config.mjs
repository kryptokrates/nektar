import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const target = process.env.NEKTAR_API_URL || 'http://127.0.0.1:18420'

export default defineConfig({
  publicDir: 'public',
  plugins: [tailwindcss(), svelte()],
  resolve: {
    alias: {
      $lib: path.resolve(__dirname, './lib'),
      $components: path.resolve(__dirname, './components')
    }
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: {
      '/state': target,
      '/events': target,
      '/mcp': target,
      '/v1': target,
      '/verify': target,
      '/manifest.json': target,
      '/favicon.ico': target,
      '/icon-192.png': target
    }
  },
  build: { outDir: 'dist', emptyOutDir: true }
})
