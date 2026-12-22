import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: {
    // The phone must reach this server over the LAN/hotspot, never just
    // localhost. Binding all interfaces here means `npm run dev` is enough.
    host: true,
    port: 5174,
    strictPort: true,
    proxy: {
      // upload POSTs go to the kiosk edge (same-origin in production via the
      // captive portal; proxied here for the dev/demo server)
      '/session': 'http://localhost:8081',
    },
  },
})
