import { expect, test, type Page } from "@playwright/test";
import { scenarios } from "../src/api/fake";

/** Texts that are cut off, and texts with too little contrast to their background. */
const flaws = (page: Page) => page.evaluate(() => {
  const found: string[] = [];
  if (document.documentElement.scrollWidth > document.documentElement.clientWidth) found.push("the page scrolls sideways");
  const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
  const paint = (colors: string[]) => {
    canvas.clearRect(0, 0, 1, 1);
    for (const c of colors) {
      canvas.fillStyle = c;
      canvas.fillRect(0, 0, 1, 1);
    }
    const [r, g, b] = [...canvas.getImageData(0, 0, 1, 1).data].map((v) => (v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  for (const e of document.querySelectorAll<HTMLElement>("body *")) {
    const text = [...e.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent!.trim()).join("");
    const box = e.getBoundingClientRect();
    if (!text || !box.width || e.closest("option, summary + *") || getComputedStyle(e).visibility === "hidden") continue;
    if (e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).display !== "inline") found.push(`cut off: ${text}`);
    if (e.closest(":disabled")) continue;
    const layers: string[] = [];
    for (let p: HTMLElement | null = e; p; p = p.parentElement) layers.unshift(getComputedStyle(p).backgroundColor);
    const [a, b] = [paint(layers), paint([...layers, getComputedStyle(e).color])].sort((x, y) => y - x);
    const contrast = (a + 0.05) / (b + 0.05);
    if (contrast < 4.5) found.push(`contrast ${contrast.toFixed(2)}: ${text}`);
  }
  return found;
});

const looks = [
  { name: "vi-light", language: "vi", colorScheme: "light", width: 720, height: 560 },
  { name: "vi-dark", language: "vi", colorScheme: "dark", width: 720, height: 560 },
  { name: "en-light", language: "en", colorScheme: "light", width: 560, height: 480 },
  { name: "en-dark", language: "en", colorScheme: "dark", width: 560, height: 480 },
] as const;

for (const look of looks) {
  test.describe(look.name, () => {
    test.use({ colorScheme: look.colorScheme, viewport: { width: look.width, height: look.height }, deviceScaleFactor: 2 });
    const open = (page: Page, scenario: string) => page.goto(`/preview.html?scenario=${scenario}&language=${look.language}&delay=0`);
    const check = async (page: Page, name: string) => {
      await page.evaluate(() => document.fonts.ready);
      await page.screenshot({ path: `test-results/screens/${look.name}/${name}.png`, fullPage: true });
      expect(await flaws(page), name).toEqual([]);
    };

    for (const scenario of scenarios)
      test(scenario, async ({ page }) => {
        await open(page, scenario);
        await page.locator("h1").waitFor();
        await check(page, scenario);
      });

    test("the first steps", async ({ page }) => {
      await open(page, "first-open");
      await page.locator(".choice", { hasText: "OpenRouter" }).click();
      await page.locator(".secret input").fill("sai");
      await page.locator("form .button.main").click();
      await page.locator(".notice.stop").waitFor();
      await check(page, "step-1-wrong-key");
      await page.locator(".secret input").fill("sk-or-0123456789");
      await page.locator("form .button.main").click();
      await page.locator("select").first().waitFor();
      await check(page, "step-1-models");
      await page.locator(".actions .main").click();
      await page.locator(".toollist input").first().check();
      await page.locator(".changes dt").first().waitFor();
      await check(page, "step-2");
      await page.locator(".actions .main").click();
      await page.locator(".notice.go").waitFor();
      await page.locator(".actions .main").click();
      await page.locator(".button.main").click();
      await page.locator(".notice.go").waitFor();
      await check(page, "step-3");
    });

    test("the other screens", async ({ page }) => {
      await open(page, "key-problem");
      await page.locator("nav button").nth(1).click();
      await page.locator(".cards li").first().waitFor();
      await check(page, "providers");
      await page.locator("nav button").nth(2).click();
      await page.locator(".mode label:last-child").last().click();
      await page.locator(".changes dt").first().waitFor();
      await check(page, "tools");
      await page.locator("nav button").nth(0).click();
      await page.locator(".routes .link").first().click();
      await page.locator(".panel > .button").first().click();
      await page.locator(".add select").nth(1).waitFor();
      await check(page, "models");
    });
  });
}
