const provider =
  /(?:^|[^A-Za-z0-9])(?:sk[-_]|rk_(?:live|test)_|gh[pousr]_|github_pat_|glpat-|ttp_|xox[baprs]-|xai-|AIza|AKIA|ASIA|npm_|hf_|ya29\.|ops_|op_service_account_)[\w-]{12,}/i
const labeled =
  /[\w.-]*(?:api[-_ ]?key|secret|token|password|passwd|private[-_ ]?key|access[-_ ]?key)[\w.-]*["']?\s*[:=]\s*["']?([^\s"']{8,})/gi
const authorization = /\b(?:bearer|basic)\s+([\w.+/=-]{12,})/gi
const privateKey = /-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----/
const jwt = /eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{8,}/
const opaque = /^[\w.+/=-]{32,512}$/
const gitHash = /^[a-f0-9]{40}$/i

const hasDigit = (s: string) => /\d/.test(s)
const hasLetter = (s: string) => /[A-Za-z]/.test(s)

function secretShaped(value: string) {
  if (/^[$<{%(]/.test(value) || /^https?:/i.test(value)) return false
  if (hasDigit(value) && hasLetter(value)) return true
  return value.length >= 20 && /[A-Z]/.test(value) && /[a-z]/.test(value)
}

export function likelyCredential(value: string) {
  if (jwt.test(value) || privateKey.test(value)) return true
  for (const m of value.matchAll(authorization)) if (hasDigit(m[1]) && hasLetter(m[1])) return true
  if (provider.test(value)) return true
  for (const m of value.matchAll(labeled)) if (secretShaped(m[1])) return true
  const token = value.trim()
  if (gitHash.test(token)) return false
  return (
    /^[a-f0-9]{32,128}$/i.test(token) ||
    (opaque.test(token) && /[A-Z]/.test(token) && /[a-z]/.test(token) && /\d/.test(token))
  )
}
