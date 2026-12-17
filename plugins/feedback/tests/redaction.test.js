import test from 'node:test'
import assert from 'node:assert/strict'
import { redactText, redactFeedbackFields, redactionChanged } from '../src/redact.js'
import { buildGitHubIssueUrl, buildWebhookPayload } from '../src/validation.js'

const validFields = {
  type: 'bug',
  title: '登录失败 mail foo@example.com',
  description: '使用 password=hunter2 和 token=ghp_1234567890abcdef 时失败。',
  steps: '1. 打开 https://user:pass@example.com/path?token=abc#frag\n2. 查看 C:\\Users\\alice\\secret.txt',
  expected: '正常登录，不要暴露 192.168.1.20 或 13800138000。',
}

test('redactText hides common sensitive values but keeps normal text', () => {
  const text = [
    '联系 foo@example.com 或 13800138000，身份证 11010519491231002X。',
    'Authorization: Bearer abcdef123456',
    'password: "secret pass" api_key=sk-1234567890abcdef',
    '地址 https://user:pass@example.com/a?token=xyz#part',
    '路径 C:\\Users\\alice\\file.txt 与 /home/bob/app.js',
    '内网 10.0.0.12 与版本号 24.18.0。',
  ].join('\n')
  const result = redactText(text)
  assert.ok(!result.includes('foo@example.com'))
  assert.ok(!result.includes('13800138000'))
  assert.ok(!result.includes('11010519491231002X'))
  assert.ok(!result.includes('abcdef123456'))
  assert.ok(!result.includes('hunter2'))
  assert.ok(!result.includes('sk-1234567890abcdef'))
  assert.ok(!result.includes('user:pass'))
  assert.ok(!result.includes('token=xyz'))
  assert.ok(!result.includes('#part'))
  assert.ok(!result.includes('alice'))
  assert.ok(!result.includes('bob'))
  assert.ok(!result.includes('10.0.0.12'))
  assert.ok(result.includes('24.18.0'))
})

test('redactText is safe for empty or non-string values and redactionChanged reports changes', () => {
  assert.equal(redactText(''), '')
  assert.equal(redactText(null), '')
  assert.equal(redactText(123), '')
  assert.equal(redactText('普通问题描述'), '普通问题描述')
  assert.equal(redactionChanged({ title: '正常标题', description: '正常描述' }), false)
  assert.equal(redactionChanged({ title: 'mail foo@example.com' }), true)
})

test('redactFeedbackFields redacts only text fields', () => {
  const result = redactFeedbackFields(validFields)
  assert.equal(result.type, 'bug')
  assert.ok(!result.title.includes('foo@example.com'))
  assert.ok(!result.description.includes('hunter2'))
  assert.ok(!result.description.includes('ghp_1234567890abcdef'))
  assert.ok(!result.steps.includes('user:pass'))
  assert.ok(!result.steps.includes('token=abc'))
  assert.ok(!result.steps.includes('alice'))
  assert.ok(!result.expected.includes('192.168.1.20'))
  assert.ok(!result.expected.includes('13800138000'))
})

test('buildGitHubIssueUrl builds encoded github issues/new URL from redacted fields only', () => {
  const built = buildGitHubIssueUrl({
    target: { owner: 'acme', repo: 'app' },
    fields: validFields,
    environment: {
      platform: 'Windows',
      browser: 'Chrome',
      topicId: 'topic-secret',
      workId: 'work-secret',
      nested: { path: '/secret' },
    },
    id: 'fb-test-01020304',
  })
  assert.equal(built.ok, true)
  const url = new URL(built.value.url)
  assert.equal(url.origin, 'https://github.com')
  assert.equal(url.pathname, '/acme/app/issues/new')
  const title = url.searchParams.get('title')
  const body = url.searchParams.get('body')
  assert.match(title, /^\[功能异常\]/)
  assert.ok(!title.includes('foo@example.com'))
  assert.ok(!body.includes('hunter2'))
  assert.ok(!body.includes('ghp_1234567890abcdef'))
  assert.ok(!body.includes('user:pass'))
  assert.ok(!body.includes('foo@example.com'))
  assert.ok(!body.includes('alice'))
  assert.ok(!body.includes('topic-secret'))
  assert.ok(!body.includes('work-secret'))
  assert.ok(!body.includes('/secret'))
  assert.ok(body.includes('- 平台：Windows'))
  assert.ok(body.includes('- 浏览器：Chrome'))
  assert.ok(body.includes('反馈编号：fb-test-01020304'))
  assert.ok(built.value.body === body)
})

test('buildWebhookPayload includes only redacted allowlisted data and no webhook URL', () => {
  const payload = buildWebhookPayload({
    id: 'fb-test-01020304',
    createdAt: '2025-01-02T03:04:05.000Z',
    fields: validFields,
    environment: {
      platform: 'Windows',
      language: 'zh-CN',
      topicId: 'topic-secret',
      path: 'C:\\Users\\alice',
    },
  })
  const json = JSON.stringify(payload)
  assert.equal(payload.schema, 'clowder-feedback/v1')
  assert.equal(payload.id, 'fb-test-01020304')
  assert.equal(payload.createdAt, '2025-01-02T03:04:05.000Z')
  assert.ok(!json.includes('hunter2'))
  assert.ok(!json.includes('ghp_1234567890abcdef'))
  assert.ok(!json.includes('foo@example.com'))
  assert.ok(!json.includes('13800138000'))
  assert.ok(!json.includes('topic-secret'))
  assert.ok(!json.includes('webhookUrl'))
  assert.ok(!json.includes('alice'))
  assert.deepEqual(payload.environment, { platform: 'Windows', language: 'zh-CN' })
})
