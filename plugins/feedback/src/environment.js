// Strict environment allowlist. Host context only contributes os and hostVersion.

export const ENV_FIELD_LIST = [
  { key: 'hostVersion', label: '宿主版本', kind: 'version' },
  { key: 'os', label: '系统', kind: 'platform' },
  { key: 'browser', label: '浏览器', kind: 'browser' },
  { key: 'browserVersion', label: '浏览器版本', kind: 'version' },
  { key: 'language', label: '语言', kind: 'locale' },
]

const HOST_KEYS = new Set(['os', 'hostVersion'])
const FIELD_BY_KEY = Object.fromEntries(ENV_FIELD_LIST.map(item => [item.key, item]))

const PLATFORM_MAP = new Map([
  ['win32', 'Windows'], ['windows', 'Windows'], ['windows nt', 'Windows'],
  ['darwin', 'macOS'], ['macos', 'macOS'], ['mac', 'macOS'], ['macintel', 'macOS'],
  ['macintosh', 'macOS'], ['osx', 'macOS'],
  ['linux', 'Linux'], ['linux x86_64', 'Linux'],
  ['android', 'Android'],
  ['ios', 'iOS'], ['iphone', 'iOS'], ['ipad', 'iOS'],
])

const BROWSER_MAP = new Map([
  ['chrome', 'Chrome'], ['chromium', 'Chromium'],
  ['edge', 'Edge'], ['msedge', 'Edge'],
  ['firefox', 'Firefox'], ['safari', 'Safari'],
  ['brave', 'Brave'], ['opera', 'Opera'],
])

const VERSION_RE = /^v?\d{1,4}(?:\.\d{1,4}){0,3}$/
const LOCALE_RE = /^[A-Za-z]{2,3}(?:-[A-Za-z]{4})?(?:-[A-Za-z]{2}|-\d{3})?$/

function cleanVersion(raw) {
  if (typeof raw !== 'string') return ''
  const text = raw.trim()
  return VERSION_RE.test(text) ? text : ''
}

function cleanLocale(raw) {
  if (typeof raw !== 'string') return ''
  const text = raw.trim()
  return LOCALE_RE.test(text) ? text : ''
}

function cleanPlatform(raw) {
  if (typeof raw !== 'string') return ''
  const key = raw.trim().toLowerCase()
  if (PLATFORM_MAP.has(key)) return PLATFORM_MAP.get(key)
  const withVersion = key.match(/^(windows|macos|linux|android|ios)(?:[ -]\d{1,2})?$/)
  return withVersion ? PLATFORM_MAP.get(withVersion[1]) : ''
}

function cleanBrowser(raw) {
  if (typeof raw !== 'string') return ''
  return BROWSER_MAP.get(raw.trim().toLowerCase()) || ''
}

function cleanField(kind, raw) {
  if (kind === 'version') return cleanVersion(raw)
  if (kind === 'locale') return cleanLocale(raw)
  if (kind === 'platform') return cleanPlatform(raw)
  if (kind === 'browser') return cleanBrowser(raw)
  return ''
}

export function sanitizeEnvironment(input) {
  if (!input || typeof input !== 'object' || Array.isArray(input)) return {}
  const result = {}
  for (const item of ENV_FIELD_LIST) {
    if (!Object.prototype.hasOwnProperty.call(input, item.key)) continue
    const value = cleanField(item.kind, input[item.key])
    if (value) result[item.key] = value
  }
  return result
}

// Only os and hostVersion are taken from host readScopedContext.
export function extractHostEnvironment(hostContext) {
  if (!hostContext || typeof hostContext !== 'object' || Array.isArray(hostContext)) return {}
  const result = {}
  for (const key of HOST_KEYS) {
    const item = FIELD_BY_KEY[key]
    if (!item || !Object.prototype.hasOwnProperty.call(hostContext, key)) continue
    const value = cleanField(item.kind, hostContext[key])
    if (value) result[key] = value
  }
  return result
}

function pickVersion(userAgent, pattern) {
  const match = userAgent.match(pattern)
  if (!match) return ''
  const parts = match[1].split('.').slice(0, 4).join('.')
  return VERSION_RE.test(parts) ? parts : ''
}

function parseUserAgent(userAgent) {
  const ua = typeof userAgent === 'string' ? userAgent.slice(0, 512) : ''
  if (!ua) return {}
  const chromeVersion = pickVersion(ua, /\b(?:HeadlessChrome|Chrome)\/([\d.]+)/)
  if (/\bEdg\//.test(ua)) {
    return { browser: 'Edge', browserVersion: pickVersion(ua, /\bEdg\/([\d.]+)/) }
  }
  if (/\b(?:Firefox|FxiOS)\//.test(ua)) {
    return { browser: 'Firefox', browserVersion: pickVersion(ua, /\b(?:Firefox|FxiOS)\/([\d.]+)/) }
  }
  if (/\bChromium\//.test(ua) && !/\bChrome\//.test(ua)) {
    return { browser: 'Chromium', browserVersion: pickVersion(ua, /\bChromium\/([\d.]+)/) }
  }
  if (/\bChrome\//.test(ua)) {
    return { browser: 'Chrome', browserVersion: chromeVersion }
  }
  if (/\bSafari\//.test(ua) && /\bVersion\//.test(ua)) {
    return { browser: 'Safari', browserVersion: pickVersion(ua, /\bVersion\/([\d.]+)/) }
  }
  return {}
}

function platformFromUserAgent(userAgent) {
  const ua = typeof userAgent === 'string' ? userAgent.slice(0, 512) : ''
  if (/Windows/i.test(ua)) return 'Windows'
  if (/Android/i.test(ua)) return 'Android'
  if (/iPhone|iPad|iPod/i.test(ua)) return 'iOS'
  if (/Macintosh|Mac OS X/i.test(ua)) return 'macOS'
  if (/Linux/i.test(ua)) return 'Linux'
  return ''
}

export function browserEnvironment(navigation = {}) {
  const raw = navigation && typeof navigation === 'object' ? navigation : {}
  const userAgent = typeof raw.userAgent === 'string' ? raw.userAgent : ''
  const result = {}
  const os = cleanPlatform(raw.platform) || platformFromUserAgent(userAgent)
  if (os) result.os = os
  const parsed = parseUserAgent(userAgent)
  if (parsed.browser) result.browser = parsed.browser
  if (parsed.browserVersion) result.browserVersion = parsed.browserVersion
  const language = cleanLocale(raw.language)
  if (language) result.language = language
  return sanitizeEnvironment(result)
}

export function collectEnvironment(hostContext, navigation = {}) {
  return sanitizeEnvironment({
    ...browserEnvironment(navigation),
    ...extractHostEnvironment(hostContext),
  })
}

export function environmentEntries(environment) {
  const safe = sanitizeEnvironment(environment)
  return ENV_FIELD_LIST
    .filter(item => safe[item.key])
    .map(item => ({ key: item.key, label: item.label, value: safe[item.key] }))
}
