import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

/** One file that opens without a server, to show the interface to somebody. */
const single: Plugin = {
  name: "single-file",
  enforce: "post",
  generateBundle(_, bundle) {
    const page = Object.values(bundle).find((f) => f.type === "asset" && f.fileName.endsWith(".html"));
    if (page?.type !== "asset") throw new Error("no page");
    let html = String(page.source).replace(/\s*<(script type="module"|link rel="stylesheet")[^>]*>(<\/script>)?/g, "");
    for (const f of Object.values(bundle)) {
      if (f === page) continue;
      if (f.type === "chunk") html = html.replace("</body>", () => `<script type="module">${f.code.replaceAll("</script", "<\\/script")}</script></body>`);
      else html = html.replace("</head>", () => `<style>${f.source}</style></head>`);
      delete bundle[f.fileName];
    }
    page.source = html;
  },
};

export default defineConfig({
  plugins: [react(), single],
  publicDir: false,
  build: { outDir: "dist-preview", assetsInlineLimit: Infinity, rolldownOptions: { input: "preview.html" } },
});
