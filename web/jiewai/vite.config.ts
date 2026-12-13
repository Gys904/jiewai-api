import { readFileSync } from 'node:fs'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig(({ command }) => {
  const version = command === 'build'
    ? readFileSync(new URL('../../VERSION', import.meta.url), 'utf8').trim()
    : undefined
  if (version === '') throw new Error('VERSION is empty')

  return {
    plugins: [react(), tailwindcss()],
    define: version === undefined ? undefined : {
      'import.meta.env.VITE_APP_VERSION': JSON.stringify(version),
    },
    build: {
      outDir: '../build/jiewai',
      emptyOutDir: true,
    },
    server: {
      proxy: {
        '/api': {
          target: process.env.VITE_PROXY_TARGET ?? 'http://167.104.165.18:3000',
          changeOrigin: true,
          cookieDomainRewrite: 'localhost',
        },
        '/v1': {
          target: process.env.VITE_PROXY_TARGET ?? 'http://167.104.165.18:3000',
          changeOrigin: true,
        },
      },
    },
  }
})
