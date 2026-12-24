// Builds the canvas's page into ../built, which the app embeds. Run it with
// `make canvas`, from the repo's root.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = path.join(here, "../built");
const excalidraw = path.join(here, "node_modules/@excalidraw/excalidraw/dist/prod");

// What we change in Excalidraw. Each must match exactly once over all its
// files, or the build fails: a new version is then looked at by a person.
const patches = [
  {
    // Its laser pointer's trails ask for a frame 60 times a second for ever,
    // though they only show other people's pointers, which we never have. A
    // frame callback that returns true stops.
    name: "idle laser trails",
    from: /onFrame\(\)\{this\.updateCollabTrails\(\)\}/g,
    to: "onFrame(){this.updateCollabTrails();return this.app.state.collaborators.size===0}",
  },
  {
    // A font it can't load from us it gets from a CDN. We leave one out
    // (Xiaolai, below), and the page loads nothing from the network.
    name: "CDN fonts",
    from: /\w+\.push\(new URL\(\w+,\w+\.ASSETS_FALLBACK_URL\)\),/g,
    to: "",
  },
];

const count = patches.map(() => 0);

const patchExcalidraw = {
  name: "agentyard-excalidraw",
  setup(b) {
    b.onLoad({ filter: /@excalidraw[\\/]excalidraw[\\/]dist[\\/]prod[\\/][^\\/]*\.js$/ }, (args) => {
      let code = fs.readFileSync(args.path, "utf8");
      patches.forEach((p, i) => {
        code = code.replace(p.from, () => (count[i]++, p.to));
      });
      return { contents: code, loader: "js" };
    });
    // The app is in English: the other languages can't be chosen.
    b.onLoad({ filter: /@excalidraw[\\/]excalidraw[\\/]dist[\\/]prod[\\/]locales[\\/]/ }, (args) =>
      path.basename(args.path).startsWith("en-") ? undefined : { contents: "export default {}", loader: "js" },
    );
  },
};

for (const f of fs.readdirSync(out)) if (f !== ".gitignore") fs.rmSync(path.join(out, f), { recursive: true });

const result = await build({
  absWorkingDir: here,
  entryPoints: { canvas: "src/main.tsx" },
  outdir: out,
  bundle: true,
  splitting: true,
  format: "esm",
  minify: true,
  target: ["es2022", "safari16"],
  conditions: ["production"],
  define: { "process.env.NODE_ENV": '"production"', "import.meta.env": '{"PROD":true}' },
  loader: { ".woff2": "file" },
  chunkNames: "js/[name]-[hash]",
  assetNames: "css/[name]-[hash]",
  legalComments: "none",
  logLevel: "warning",
  plugins: [patchExcalidraw],
});
if (result.warnings.length) throw new Error("esbuild has warnings (above)");
patches.forEach((p, i) => {
  if (count[i] !== 1) {
    fs.rmSync(path.join(out, "canvas.js"), { force: true }); // no page without it
    throw new Error(`the patch "${p.name}" matched ${count[i]} times in Excalidraw, not once: look at build.mjs against this version`);
  }
});

// The fonts text is drawn in, all but Xiaolai's 12 MB for Chinese, Japanese
// and Korean, which are drawn in a system font instead.
fs.cpSync(path.join(excalidraw, "fonts"), path.join(out, "fonts"), { recursive: true, filter: (f) => path.basename(f) !== "Xiaolai" });
fs.copyFileSync(path.join(here, "canvas.html"), path.join(out, "canvas.html"));
