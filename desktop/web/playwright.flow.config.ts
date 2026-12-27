import { defineConfig } from "@playwright/test";

// flow.spec.ts uses the app that `npm run flow` has built.
export default defineConfig({
  testDir: "e2e",
  testMatch: "flow.spec.ts",
  fullyParallel: true,
  forbidOnly: true,
  reporter: "line",
  outputDir: "test-results/flow",
  use: { screenshot: "only-on-failure" },
});
