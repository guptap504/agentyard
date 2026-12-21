import fs from "node:fs";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import wails from "@wailsio/runtime/plugins/vite";

// excalidrawFonts copies Excalidraw's fonts into the build, at
// /excalidraw/fonts, so the canvas never fetches them from a CDN (the
// webview may be offline, and the app shouldn't call out for them). All
// but Xiaolai, its CJK font: 12 MB of the app for one script. CJK text
// on a canvas is drawn in a system font instead.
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
      fs.cpSync(from, path.join(outDir, "excalidraw/fonts"), {
        recursive: true,
        filter: (src) => path.basename(src) !== "Xiaolai",
      });
    },
  };
}

// excalidrawOffline takes out the CDN Excalidraw falls back to for a font
// it can't load from the app (esm.sh): with Xiaolai left out, CJK text
// would fetch it from there. The build fails if the code it changes isn't
// found, so an Excalidraw upgrade can't bring the fallback back unseen.
function excalidrawOffline(): Plugin {
  const fallback = /(\w+)\.push\(new URL\(\w+,\w+\.ASSETS_FALLBACK_URL\)\),/g;
  let found = 0;
  return {
    name: "agentyard-excalidraw-offline",
    apply: "build",
    transform(code, id) {
      if (!id.includes("@excalidraw/excalidraw/") || !code.includes("ASSETS_FALLBACK_URL")) return null;
      const out = code.replace(fallback, () => (found++, ""));
      return out === code ? null : { code: out, map: null };
    },
    buildEnd() {
      if (found !== 1) this.error(`expected to take Excalidraw's CDN font fallback out once, did ${found} times: check vite.config.ts against this Excalidraw`);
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
  build: {
    rollupOptions: {
      // The app, and the canvas's sandboxed frame (canvas.html): its own
      // page and bundle, which never loads the Wails runtime.
      input: { main: path.resolve(__dirname, "index.html"), canvas: path.resolve(__dirname, "canvas.html") },
    },
  },
  plugins: [react(), tailwindcss(), wails("./bindings"), excalidrawFonts(), excalidrawOffline()],
});
