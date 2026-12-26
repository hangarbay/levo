import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// Levo desktop shell build config. The app is a framework-agnostic Vite + React
// bundle so a native shell (e.g. Tauri) can host it later without changes.
export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: false,
  },
  build: {
    outDir: "dist",
    sourcemap: false,
    target: "es2022",
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    css: false,
    restoreMocks: true,
  },
});
