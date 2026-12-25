import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// Node's environment, without pulling in @types/node for one variable.
declare const process: { env: Record<string, string | undefined> }

// The Go server embeds the build; asset URLs stay relative so the panel can
// live under any path (MRSMITH_PANEL_PATH) via <base href>.
export default defineConfig({
  base: './',
  plugins: [react()],
  build: {
    outDir: '../backend/internal/webui/dist',
    emptyOutDir: true,
    assetsInlineLimit: 0, // CSP forbids data: fonts and scripts
    sourcemap: false,
    // A file per page, and one for what several of them share: by itself
    // the bundler makes a file of every icon.
    rolldownOptions: { output: { codeSplitting: { groups: [{ name: 'shared', minShareCount: 2 }] } } },
  },
  server: {
    port: 5173,
    // MRSMITH_DEV_API points the dev server at another panel (a test one).
    proxy: {
      '/api': process.env.MRSMITH_DEV_API || 'http://127.0.0.1:8080',
      '/r/': process.env.MRSMITH_DEV_API || 'http://127.0.0.1:8080',
      '/f/': process.env.MRSMITH_DEV_API || 'http://127.0.0.1:8080',
    },
  },
})
