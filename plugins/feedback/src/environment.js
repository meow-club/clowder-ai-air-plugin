// Strict environment allowlist. Never serializes arbitrary host context fields such as topicId.

export const ENV_FIELD_LIST = [
  { key: 'platform', label: '平台', kind: 'platform' },
  { key: 'os', label: '系统', kind: 'platform' },
  { key: 'osVersion', label: '系统版本', kind: 'version' },
  { key: 'arch', label: '架构', kind: 'arch' },
  { key: 'browser', label: '浏览器', kind: 'browser' },
  { key: 'browserVersion', label: '浏览器版本', kind: 'version' },
  { key: 'engine', label: '渲染引擎', kind: 'engine' },
  { key: 'engineVersion', label: '引擎版本', kind: 'version' },
  { key: 'language', label: '语言', kind: 'locale' },
  { key: 'locale', label: '区域', kind: 'locale' },
  { key: 'runtime', label: '运行时', kind: 'runtime' },
  { key: 'runtimeVersion', label: '运行时版本', kind: 'version' },
  { key: 'hostVersion', label: '宿主版本', kind: 'version' },
  { key: 'appVersion', label: '应用版本', kind: 'version' },
]

const FIELD_BY_KEY = Object.fromEntries(ENV_FIELD_LIST.map(item => [item.key, item]))

const PLATFORM_MAP = new Map([
  ['win32', 'Windows'], ['windows', 'Windows'], ['windows nt', 'Windows'],
  ['darwin', 'macOS'], ['macos', 'macOS'], ['mac', 'macOS'], ['macintel', 'macOS'],
  ['macintosh', 'macOS'], ['macppc', 'macOS'], ['osx', 'macOS'],
  ['linux', 'Linux'], ['linux x86_64', 'Linux'],
  ['android', 'Android'],
  ['ios', 'iOS'], ['iphone', 'iOS'], ['ipad', 'iOS'],
])

const ARCH_MAP = new Map([
  ['x64', 'x64'], ['amd64', 'x64'], ['x86_64', 'x64'],
  ['arm64', 'arm64'], ['aarch64', 'arm64'],
  ['x86', 'x86'], ['ia32', 'x86'], ['i386', 'x86'], ['i686', 'x86'],
  ['arm', 'arm'],
])

const BROWSER_MAP = new Map([
  ['chrome', 'Chrome'], ['chromium', 'Chromium'],
  ['edge', 'Edge'], ['msedge', 'Edge'],
  ['firefox', 'Firefox'], ['safari', 'Safari'],
  ['brave', 'Brave'], ['opera', 'Opera'],
])

const ENGINE_MAP = new Map([
  ['blink', 'Blink'], ['gecko', 'Gecko'], ['webkit', 'WebKit'],
])

const RUNTIME_MAP = new Map([
  ['browser', 'Browser'], ['webview', 'WebView'], ['electron', 'Electron'],
  ['wails', 'Wails'], ['tauri', 'Tauri'],
])

const VERSION_RE = /^\d{1,4}(?:\.\d{1,4}){0,3}$/
const LOCALE_RE = /^[A-Za-z]{2,3}(?:-[A-Za-z]{4})?(?:-[A-Za-z]{2}|-\d{3})?$/

function cleanVersion(raw) {
  if (typeof raw === 'number') {
    if (!Number.isFinite(raw) || raw < 0 || raw > 999999) return ''
    const text = String(raw)
    return VERSION_RE.test(text) ? text : ''
  }
  if (typeof raw !== 'string') return ''
  const text = raw.trim()
  return VERSION_RE.test(text) ? text : ''
}

function cleanLocale(raw) {
  if (typeof raw !== 'string') return ''
  const text = raw.trim()
  return LOCALE_RE.test(text) ? text : ''
}

function cleanToken(raw, map) {
  if (typeof raw !== 'string') return ''
  return map.get(raw.trim().toLowerCase()) || ''
}

function cleanPlatform(raw) {
  if (typeof raw !== 'string') return ''
  const key = raw.trim().toLowerCase()
  if (PLATFORM_MAP.has(key)) return PLATFORM_MAP.get(key)
  const withVersion = key.match(/^(windows|macos|linux|android|ios)(?:[ -]\d{1,2})?$/)
  return withVersion ? PLATFORM_MAP.get(withVersion[1]) : ''
}

function cleanField(kind, raw) {
  if (kind === 'version') return cleanVersion(raw)
  if (kind === 'locale') return cleanLocale(raw)
  if (kind === 'platform') return cleanPlatform(raw)
  if (kind === 'arch') return cleanToken(raw, ARCH_MAP)
  if (kind === 'browser') return cleanToken(raw, BROWSER_MAP)
  if (kind === 'engine') return cleanToken(raw, ENGINE_MAP)
  if (kind === 'runtime') return cleanToken(raw, RUNTIME_MAP)
  return ''
}

export function extractHostEnvironment(hostContext) {
  if (!hostContext || typeof hostContext !== 'object' || Array.isArray(hostContext)) return {}
  const result = {}
  for (const item of ENV_FIELD_LIST) {
    if (!Object.prototype.hasOwnProperty.call(hostContext, item.key)) continue
    const value = cleanField(item.kind, hostContext[item.key])
    if (value) result[item.key] = value
  }
  return result
}

export function sanitizeEnvironment(input) {
  return extractHostEnvironment(input)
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
    return {
      browser: 'Edge',
      browserVersion: pickVersion(ua, /\bEdg\/([\d.]+)/),
      engine: 'Blink',
      engineVersion: chromeVersion,
    }
  }
  if (/\b(?:Firefox|FxiOS)\//.test(ua)) {
    const version = pickVersion(ua, /\b(?:Firefox|FxiOS)\/([\d.]+)/)
    return { browser: 'Firefox', browserVersion: version, engine: 'Gecko', engineVersion: version }
  }
  if (/\bChromium\//.test(ua) && !/\bChrome\//.test(ua)) {
    return {
      browser: 'Chromium',
      browserVersion: pickVersion(ua, /\bChromium\/([\d.]+)/),
      engine: 'Blink',
      engineVersion: pickVersion(ua, /\bChromium\/([\d.]+)/),
    }
  }
  if (/\bChrome\//.test(ua)) {
    return {
      browser: 'Chrome',
      browserVersion: chromeVersion,
      engine: 'Blink',
      engineVersion: chromeVersion,
    }
  }
  if (/\bSafari\//.test(ua) && /\bVersion\//.test(ua)) {
    return {
      browser: 'Safari',
      browserVersion: pickVersion(ua, /\bVersion\/([\d.]+)/),
      engine: 'WebKit',
      engineVersion: pickVersion(ua, /\bAppleWebKit\/([\d.]+)/),
    }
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
  const platform = cleanPlatform(raw.platform) || platformFromUserAgent(userAgent)
  if (platform) result.platform = platform
  const parsed = parseUserAgent(userAgent)
  for (const key of ['browser', 'browserVersion', 'engine', 'engineVersion']) {
    if (parsed[key]) result[key] = parsed[key]
  }
  const language = cleanLocale(raw.language)
  if (language) result.language = language
  return extractHostEnvironment(result)
}

export function collectEnvironment(hostContext, navigation = {}) {
  return {
    ...browserEnvironment(navigation),
    ...extractHostEnvironment(hostContext),
  }
}

export function removeEnvironmentField(environment, key) {
  const result = sanitizeEnvironment(environment)
  if (Object.prototype.hasOwnProperty.call(result, key)) delete result[key]
  return result
}

export function environmentEntries(environment) {
  const safe = sanitizeEnvironment(environment)
  return ENV_FIELD_LIST
    .filter(item => safe[item.key])
    .map(item => ({ key: item.key, label: item.label, value: safe[item.key] }))
}

export function environmentFieldLabel(key) {
  return FIELD_BY_KEY[key]?.label || '环境项'
}
