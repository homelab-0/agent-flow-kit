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
        // The gw- copies are the TUI's only.
        if (f.endsWith(".png") && !f.startsWith("gw-")) cpSync(resolve(src, f), resolve(out, "logos", f));
      }
    },
  };
}

// In development the page comes from Vite, so a change carries Vite's
// Origin, which the host refuses. The proxy says the host's own Origin
// instead, and only for a page Vite served.
const target = "http://127.0.0.1:8485";
const host = {
  target,
  changeOrigin: true,
  configure: (proxy: { on: (ev: "proxyReq", fn: (req: { getHeader: (k: string) => unknown; setHeader: (k: string, v: string) => void }) => void) => void }) =>
    proxy.on("proxyReq", (req) => {
      const o = String(req.getHeader("origin") ?? "");
      if (/^http:\/\/(localhost|127\.0\.0\.1):5173$/.test(o)) req.setHeader("origin", target);
    }),
};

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
    proxy: { "/v1": host, "/signin": host, "/logos": host },
  },
});
