import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// The Go binary embeds web/dist and serves it on the same origin as /api.
export default defineConfig({
  base: "/",
  plugins: [react()],
  server: { port: 5173, proxy: { "/api": { target: "http://127.0.0.1:8080", changeOrigin: false } } },
  build: { outDir: "dist", emptyOutDir: true },
  test: { environment: "jsdom", globals: true, setupFiles: ["./src/test-setup.ts"] },
});
