import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { cpSync, mkdirSync, readdirSync } from "node:fs";
import { resolve } from "node:path";

const out = resolve(import.meta.dirname, "../internal/webui/dist");

// The route logos are the TUI's own (internal/tui/logos): copied in, so
// the page and the terminal show the same marks.
function logos(): Plugin {
  return {
    name: "afk-logos",
    apply: "build",
    closeBundle() {
      const src = resolve(import.meta.dirname, "../internal/tui/logos");
      mkdirSync(resolve(out, "logos"), { recursive: true });
      for (const f of readdirSync(src)) {
        if (f.endsWith(".png")) cpSync(resolve(src, f), resolve(out, "logos", f));
      }
    },
  };
}

export default defineConfig({
  plugins: [react(), logos()],
  build: {
    outDir: out,
    emptyOutDir: true,
    assetsInlineLimit: 0,
    sourcemap: false,
    // The same build twice gives the same files, so CI can check that
    // what is committed is what the source builds.
    rollupOptions: { output: { entryFileNames: "assets/app-[hash].js", chunkFileNames: "assets/[name]-[hash].js", assetFileNames: "assets/[name]-[hash][extname]" } },
  },
  server: {
    proxy: { "/v1": "http://127.0.0.1:8485", "/signin": "http://127.0.0.1:8485", "/logos": "http://127.0.0.1:8485" },
  },
});
