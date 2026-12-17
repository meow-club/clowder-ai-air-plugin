import test from 'node:test'
import assert from 'node:assert/strict'
import {
  browserEnvironment,
  collectEnvironment,
  environmentEntries,
  extractHostEnvironment,
  removeEnvironmentField,
  sanitizeEnvironment,
  ENV_FIELD_LIST,
} from '../src/environment.js'

test('host environment keeps only strict whitelist fields and drops topicId or arbitrary data', () => {
  const host = {
    topicId: 'topic-secret',
    workId: 'work-secret',
    token: 'ghp_1234567890abcdef',
    file: { name: 'secret.docx', path: 'C:\\Users\\alice' },
    platform: 'win32',
    os: 'Windows 11',
    hostVersion: '1.4.2',
    appVersion: 2.1,
    browser: 'chrome',
    engine: 'blink',
    arch: 'x64',
    language: 'zh-CN',
    locale: 'zh-CN',
    runtime: 'electron',
    runtimeVersion: '30.0.1',
    secret: 'hidden',
    extra: 'not allowed',
  }
  const result = extractHostEnvironment(host)
  assert.deepEqual(result, {
    platform: 'Windows',
    os: 'Windows',
    arch: 'x64',
    browser: 'Chrome',
    engine: 'Blink',
    language: 'zh-CN',
    locale: 'zh-CN',
    runtime: 'Electron',
    runtimeVersion: '30.0.1',
    hostVersion: '1.4.2',
    appVersion: '2.1',
  })
  const env = sanitizeEnvironment(host)
  assert.ok(!('topicId' in env))
  assert.ok(!('workId' in env))
  assert.ok(!('token' in env))
  assert.ok(!('file' in env))
  assert.ok(!('secret' in env))
  assert.ok(!JSON.stringify(env).includes('topic-secret'))
  assert.ok(!JSON.stringify(env).includes('alice'))
  for (const key of Object.keys(env)) {
    assert.ok(ENV_FIELD_LIST.some(item => item.key === key))
  }
})

test('host environment accepts only safe enum and numeric version shapes', () => {
  const result = extractHostEnvironment({
    platform: 'C:\\Users\\alice',
    os: 'https://evil.example/x',
    browser: 'chrome; rm -rf',
    arch: 'mips',
    engine: 'unknown-engine',
    runtime: 'secret-runtime',
    hostVersion: 'v1.2.3',
    appVersion: '1.2.3.4.5',
    runtimeVersion: -1,
    osVersion: 11,
    browserVersion: '128.0.6613.120',
    language: 'zh_CN',
    locale: 'not a locale',
  })
  assert.deepEqual(result, {
    osVersion: '11',
    browserVersion: '128.0.6613.120',
  })
  assert.deepEqual(extractHostEnvironment(null), {})
  assert.deepEqual(extractHostEnvironment([]), {})
  assert.deepEqual(extractHostEnvironment('host'), {})
})

test('browserEnvironment derives platform, browser, engine and language from browser fields', () => {
  const chrome = browserEnvironment({
    platform: 'Win32',
    language: 'zh-CN',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.6613.120 Safari/537.36',
  })
  assert.deepEqual(chrome, {
    platform: 'Windows',
    browser: 'Chrome',
    browserVersion: '128.0.6613.120',
    engine: 'Blink',
    engineVersion: '128.0.6613.120',
    language: 'zh-CN',
  })
  const safari = browserEnvironment({
    platform: 'MacIntel',
    language: 'en-US',
    userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15',
  })
  assert.equal(safari.platform, 'macOS')
  assert.equal(safari.browser, 'Safari')
  assert.equal(safari.browserVersion, '17.6')
  assert.equal(safari.engine, 'WebKit')
  assert.equal(safari.engineVersion, '605.1.15')
  assert.equal(safari.language, 'en-US')
  const firefox = browserEnvironment({
    platform: 'Linux x86_64',
    language: 'en-GB',
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0',
  })
  assert.equal(firefox.platform, 'Linux')
  assert.equal(firefox.browser, 'Firefox')
  assert.equal(firefox.browserVersion, '132.0')
  assert.equal(firefox.engine, 'Gecko')
  assert.ok(!('userAgent' in chrome))
  assert.deepEqual(browserEnvironment({}), {})
})

test('collectEnvironment supplements browser fields and never leaks topicId', () => {
  const nav = {
    platform: 'Win32',
    language: 'zh-CN',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/128.0.0.0 Safari/537.36',
  }
  const onlyTopic = collectEnvironment({ topicId: 'topic-123' }, nav)
  assert.equal(onlyTopic.platform, 'Windows')
  assert.equal(onlyTopic.browser, 'Chrome')
  assert.equal(onlyTopic.language, 'zh-CN')
  assert.ok(!JSON.stringify(onlyTopic).includes('topic-123'))

  const withHost = collectEnvironment({ topicId: 'topic-123', platform: 'Linux', hostVersion: '3.2.1' }, nav)
  assert.equal(withHost.platform, 'Linux')
  assert.equal(withHost.hostVersion, '3.2.1')
  assert.equal(withHost.browser, 'Chrome')
})

test('environment entries and removal preserve whitelist order and safety', () => {
  const env = {
    platform: 'Windows',
    browser: 'Chrome',
    language: 'zh-CN',
    topicId: 'secret',
    hostVersion: '1.0.0',
  }
  const entries = environmentEntries(env)
  assert.deepEqual(entries.map(item => item.key), ['platform', 'browser', 'language', 'hostVersion'])
  assert.deepEqual(entries.map(item => item.label), ['平台', '浏览器', '语言', '宿主版本'])
  const removed = removeEnvironmentField(env, 'browser')
  assert.deepEqual(removed, { platform: 'Windows', language: 'zh-CN', hostVersion: '1.0.0' })
  assert.ok(!('topicId' in removed))
})
