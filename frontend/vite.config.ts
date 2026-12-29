import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { defineConfig } from "vitest/config";

export default defineConfig({
  base: "/",
  plugins: [react(), tailwindcss(), {
    name: "afterglow-practice",
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        if (/^\/practice\/?(?:\?|$)/.test(req.url ?? "")) req.url = "/practice.html";
        next();
      });
    },
  }],
  server: {
    host: "127.0.0.1",
    proxy: {
      "/readyz": "http://127.0.0.1:8080",
      "/api": "http://127.0.0.1:8080",
    },
  },
  build: {
    outDir: "dist",
  },
  test: {
    environment: "node",
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
