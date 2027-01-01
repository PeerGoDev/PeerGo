import { defineConfig, devices } from "@playwright/test"

const port = Number(process.env.PEERGO_E2E_PORT ?? 4173)
const baseURL = `http://127.0.0.1:${port}`
const chromeExecutable = process.env.PEERGO_E2E_CHROME
const video =
  process.env.PEERGO_E2E_VIDEO === "off" ? "off" : "retain-on-failure"

export default defineConfig({
  testDir: "./e2e",
  outputDir: "./test-results",
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 2 : 0,
  workers: process.env.CI ? 2 : undefined,
  reporter: process.env.CI
    ? [["line"], ["html", { open: "never" }]]
    : [["list"], ["html", { open: "never" }]],
  use: {
    baseURL,
    launchOptions: chromeExecutable
      ? { executablePath: chromeExecutable }
      : undefined,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
    video,
  },
  expect: { timeout: 10_000 },
  webServer: {
    command: `node node_modules/vite/bin/vite.js preview --host 127.0.0.1 --port ${port}`,
    // Probe a Vite-owned static asset so CI never depends on Core being up.
    url: `${baseURL}/favicon.ico`,
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
  projects: [
    {
      name: "chromium-desktop",
      use: { ...devices["Desktop Chrome"] },
    },
    {
      name: "chromium-mobile",
      use: { ...devices["Pixel 7"] },
    },
  ],
})
