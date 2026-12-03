import path from "node:path";
import { defineConfig } from "vitest/config";

// Component tests run in jsdom with a mocked gateway (fetch and WebSocket
// are replaced in each test). They reuse the gateway responses captured in
// assistant/tests/fixtures, so both clients are tested against the same data.
export default defineConfig({
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  server: { fs: { allow: [".."] } },
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["./src/test/setup.ts"],
    css: false,
  },
});
