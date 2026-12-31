import { playwright } from '@vitest/browser-playwright'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    include: ['e2e/*.browser.tsx'],
    browser: {
      enabled: true,
      headless: true,
      provider: playwright(),
      screenshotDirectory: 'e2e-results/components',
      instances: [{ browser: 'chromium', viewport: { width: 1024, height: 768 } }],
    },
  },
})
