import { join } from 'node:path'
import { defineConfig } from 'playwright/test'
import { scenarios } from './e2e/scope.mjs'

export default defineConfig({
  testDir: './e2e',
  testMatch: scenarios(process.env.GITHUB_EVENT_NAME),
  globalSetup: './e2e/prepare.mjs',
  workers: process.env.GITHUB_ACTIONS ? 3 : 2,
  timeout: 120_000,
  reporter: 'list',
  preserveOutput: 'failures-only',
  // Playwright empties its output directory before running. Keep other captures intact.
  outputDir: join(process.env.TASKTO_WEB_E2E_RESULTS || 'e2e-results', 'playwright'),
  use: {
    actionTimeout: 15_000,
    trace: { mode: 'retain-on-failure', sources: false },
    screenshot: { mode: 'only-on-failure', fullPage: true },
  },
})
