import test from 'node:test'
import assert from 'node:assert/strict'
import {
  browserEnvironment,
  collectEnvironment,
  environmentEntries,
  extractHostEnvironment,
  sanitizeEnvironment,
} from '../src/environment.js'

test('host context only contributes strictly validated os and hostVersion', () => {
  const host = {
    os: 'win32',
    hostVersion: '1.2.3',
    topicId: 'topic-secret',
    appVersion: '9.9.9',
    platform: 'Linux',
    browser: 'chrome',
    token: 'ghp_1234567890abcdef',
    file: { name: 'secret.docx', path: 'C:\\Users\\alice' },
  }
  assert.deepEqual(extractHostEnvironment(host), { hostVersion: '1.2.3', os: 'Windows' })
  const bad = extractHostEnvironment({
    os: 'C:\\Users\\alice',
    hostVersion: '1.2.3; private',
    topicId: 'secret',
  })
  assert.deepEqual(bad, {})
  assert.deepEqual(extractHostEnvironment(null), {})
  assert.deepEqual(extractHostEnvironment([]), {})
})

test('sanitizeEnvironment keeps only known fields with strict shapes', () => {
  const result = sanitizeEnvironment({
    hostVersion: 'v2.0.1',
    os: 'macOS',
    browser: 'Chrome',
    browserVersion: '128.0.6613.120',
    language: 'zh-CN',
    platform: 'Linux',
    topicId: 'secret',
    path: '/home/alice',
    browserVersionBad: '128; x',
  })
  assert.deepEqual(result, {
    hostVersion: 'v2.0.1',
    os: 'macOS',
    browser: 'Chrome',
    browserVersion: '128.0.6613.120',
    language: 'zh-CN',
  })
  assert.deepEqual(sanitizeEnvironment({
    os: 'https://evil.example/x',
    browser: 'chrome; rm -rf',
    browserVersion: '128.0.6613.120.9.1',
    language: 'zh_CN',
  }), {})
})

test('browser summary exposes safe fields and never the raw user agent', () => {
  const chrome = browserEnvironment({
    platform: 'Win32',
    language: 'zh-CN',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.6613.120 Safari/537.36',
  })
  assert.deepEqual(chrome, {
    os: 'Windows',
    browser: 'Chrome',
    browserVersion: '128.0.6613.120',
    language: 'zh-CN',
  })
  assert.equal('userAgent' in chrome, false)
  const safari = browserEnvironment({
    platform: 'MacIntel',
    language: 'en-US',
    userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15',
  })
  assert.equal(safari.os, 'macOS')
  assert.equal(safari.browser, 'Safari')
  assert.equal(safari.browserVersion, '17.6')
  assert.deepEqual(browserEnvironment({}), {})
})

test('collectEnvironment merges browser summary with host allowlist only', () => {
  const nav = {
    platform: 'Win32',
    language: 'zh-CN',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/128.0.0.0 Safari/537.36',
  }
  const result = collectEnvironment({ topicId: 'topic-123', os: 'linux', hostVersion: '3.2.1', token: 'x' }, nav)
  assert.deepEqual(result, {
    os: 'Linux',
    browser: 'Chrome',
    browserVersion: '128.0.0.0',
    language: 'zh-CN',
    hostVersion: '3.2.1',
  })
  assert.equal(JSON.stringify(result).includes('topic-123'), false)
})

test('environment entries follow allowlist order and labels', () => {
  const entries = environmentEntries({
    browser: 'Chrome',
    language: 'zh-CN',
    topicId: 'secret',
    hostVersion: '1.0.0',
    os: 'Windows',
  })
  assert.deepEqual(entries, [
    { key: 'hostVersion', label: '宿主版本', value: '1.0.0' },
    { key: 'os', label: '系统', value: 'Windows' },
    { key: 'browser', label: '浏览器', value: 'Chrome' },
    { key: 'language', label: '语言', value: 'zh-CN' },
  ])
})
