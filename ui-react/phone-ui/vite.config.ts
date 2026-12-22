import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      // upload POSTs go to the kiosk edge (same-origin in production via the
      // captive portal; proxied here for the dev/demo server)
      '/session': 'http://localhost:8081',
    },
  },
})
