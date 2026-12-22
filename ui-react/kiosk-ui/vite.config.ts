import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import os from 'node:os'

// The phone uploads to the phone-ui dev server on 5174. Its LAN address can
// change on every restart (DHCP), so the kiosk asks this dev endpoint for the
// current URL and renders it as a QR — no typing IP addresses on the phone.
function phoneUrl(): string | null {
  const candidates: { name: string; ip: string }[] = []
  for (const [name, addrs] of Object.entries(os.networkInterfaces())) {
    for (const a of addrs ?? []) {
      if (a.family === 'IPv4' && !a.internal && a.address.startsWith('192.168.')) {
        candidates.push({ name, ip: a.address })
      }
    }
  }
  // Virtual adapters (VMware/WSL/Hyper-V) are not reachable from the phone.
  const physical = candidates.filter(
    (c) => !/VMware|vEthernet|WSL|Hyper-V|Loopback/i.test(c.name),
  )
  const hotspot = physical.find((c) => /Local Area Connection|Wi-Fi Direct/i.test(c.name))
  const wifi = physical.find((c) => /Wi-Fi/i.test(c.name))
  const ethernet = physical.find((c) => /Ethernet/i.test(c.name))
  const pick = hotspot ?? wifi ?? ethernet ?? physical[0]
  return pick ? `http://${pick.ip}:5174` : null
}

// https://vite.dev/config/
export default defineConfig({
  plugins: [
    react(),
    {
      name: 'connect-info',
      configureServer(server) {
        server.middlewares.use('/__connect', (_req, res) => {
          res.setHeader('Content-Type', 'application/json')
          res.setHeader('Cache-Control', 'no-store')
          res.end(JSON.stringify({ url: phoneUrl() }))
        })
      },
    },
  ],
})
