import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, '..', '')
  const addr = process.env.LISTEN_ADDR || env.LISTEN_ADDR || ':8090'
  const target = addr.replace(/^(?:0\.0\.0\.0)?:/, '127.0.0.1:').replace(/^\[::\]:/, '[::1]:')
  const tls = !!(process.env.TLS_CERT_FILE || env.TLS_CERT_FILE)
  return {
    plugins: [react(), tailwindcss()],
    server: {
      port: 5173,
      proxy: {
        '/api': `http${tls ? 's' : ''}://${target}`,
        '/ws': {
          target: `ws${tls ? 's' : ''}://${target}`,
          ws: true,
        },
      },
    },
  }
})
