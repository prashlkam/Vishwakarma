import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The Go server embeds the output. During development, run the server with
// `go run ./cmd/vishwakarma serve --no-open` and Vite passes API calls on.
export default defineConfig({
  plugins: [react()],
  build: { outDir: "../internal/ui/dist", emptyOutDir: true, chunkSizeWarningLimit: 1200 },
  server: { proxy: { "/api": { target: "http://127.0.0.1:7420", changeOrigin: false } } },
});
