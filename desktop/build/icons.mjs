// Draws appicon.png and menubar.png: the D-Solutions mark, a D on a rounded square.
// Run it in desktop/web after npm ci: node ../build/icons.mjs
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";

const require = createRequire(join(process.cwd(), "package.json"));
const { chromium } = require("@playwright/test");
const font = readFileSync(join(process.cwd(), "node_modules/@fontsource/ibm-plex-sans/files/ibm-plex-sans-latin-700-normal.woff2")).toString("base64");
const page = (size, body) => `<style>
  @font-face { font-family: Plex; font-weight: 700; src: url(data:font/woff2;base64,${font}) }
  * { margin: 0 } body { width: ${size}px; height: ${size}px; font: 700 100px Plex } svg { display: block }</style>${body}`;

const browser = await chromium.launch();
async function draw(file, size, scale, body) {
  const tab = await browser.newPage({ viewport: { width: size, height: size }, deviceScaleFactor: scale });
  await tab.setContent(page(size, body));
  await tab.evaluate(() => document.fonts.ready);
  await tab.screenshot({ path: new URL(file, import.meta.url).pathname, omitBackground: true });
}
// macOS wants an 824 px square in a picture of 1024 px.
await draw("appicon.png", 1024, 1, `<svg width="1024" height="1024">
  <defs><filter id="s" x="-20%" y="-20%" width="140%" height="140%"><feDropShadow dx="0" dy="10" stdDeviation="12" flood-opacity=".3"/></filter></defs>
  <rect x="100" y="100" width="824" height="824" rx="186" fill="#FFD300" filter="url(#s)"/>
  <text x="505" y="708" font-size="560" text-anchor="middle" fill="#1E3A8A">D</text></svg>`);
// The menu bar uses only the opacity; the D is a hole.
await draw("menubar.png", 22, 2, `<svg width="22" height="22"><path fill-rule="evenodd" d="M6.5 3h9A3.5 3.5 0 0 1 19 6.5v9a3.5 3.5 0 0 1-3.5 3.5h-9A3.5 3.5 0 0 1 3 15.5v-9A3.5 3.5 0 0 1 6.5 3ZM7.6 6.6v8.8h3.1c2.8 0 4.5-1.7 4.5-4.4s-1.7-4.4-4.5-4.4H7.6Zm2 1.7h1c1.6 0 2.5.9 2.5 2.7s-.9 2.7-2.5 2.7h-1V8.3Z"/></svg>`);
await browser.close();
