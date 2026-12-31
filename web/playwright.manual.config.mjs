import config from './playwright.config.mjs'

export default {
  ...config,
  testMatch: ['**/agent-profiles.e2e.mjs', '**/delegation.e2e.mjs'],
}
