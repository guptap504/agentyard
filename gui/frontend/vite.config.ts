import fs from "node:fs";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import wails from "@wailsio/runtime/plugins/vite";

// excalidrawFonts copies Excalidraw's fonts into the build, at
// /excalidraw/fonts, so the canvas never fetches them from a CDN (the
// webview may be offline, and the app shouldn't call out for them).
function excalidrawFonts(): Plugin {
  let outDir = "dist";
  return {
    name: "agentyard-excalidraw-fonts",
    apply: "build",
    configResolved(c) {
      outDir = path.resolve(c.root, c.build.outDir);
    },
    closeBundle() {
      const from = path.resolve(__dirname, "node_modules/@excalidraw/excalidraw/dist/prod/fonts");
      fs.cpSync(from, path.join(outDir, "excalidraw/fonts"), { recursive: true });
    },
  };
}

export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  resolve: { alias: { "@": path.resolve(__dirname, "./src") } },
  plugins: [react(), tailwindcss(), wails("./bindings"), excalidrawFonts()],
});
