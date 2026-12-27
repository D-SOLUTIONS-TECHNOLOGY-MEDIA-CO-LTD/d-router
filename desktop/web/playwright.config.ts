import { defineConfig } from "@playwright/test";

// screens.spec.ts looks at every state with made-up data.
export default defineConfig({
  testDir: "e2e",
  fullyParallel: true,
  forbidOnly: true,
  reporter: "line",
  use: { baseURL: "http://127.0.0.1:5199" },
  webServer: { command: "npx vite --host 127.0.0.1 --port 5199 --strictPort", url: "http://127.0.0.1:5199/preview.html", reuseExistingServer: false },
});
