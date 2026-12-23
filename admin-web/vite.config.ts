import { resolve } from "node:path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig } from "vite"

const proxyTarget = process.env.VITE_PROXY_TARGET || "http://127.0.0.1:18081"

// https://vite.dev/config/
export default defineConfig({
  base: "/admin/",
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": resolve(import.meta.dirname, "./src"),
    },
  },
  build: {
    rolldownOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return
          if (id.includes("recharts") || id.includes("d3-")) return "charts"
          if (id.includes("@tanstack")) return "table"
          if (id.includes("@base-ui") || id.includes("@radix")) return "ui"
          if (
            id.includes("react-router") ||
            id.includes("/react/") ||
            id.includes("react-dom")
          ) {
            return "react"
          }
        },
      },
    },
  },
  server: {
    proxy: {
      "/api": {
        target: proxyTarget,
        changeOrigin: true,
      },
    },
  },
})
