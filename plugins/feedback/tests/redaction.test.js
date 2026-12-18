import test from 'node:test'
import assert from 'node:assert/strict'
import { redactFeedbackFields, redactText, redactionChanged } from '../src/redact.js'
import { buildGitHubIssueUrl } from '../src/validation.js'

const fields = {
  type: 'bug',
  title: '登录失败 mail foo@example.com',
  description: '使用 password=hunter2 和 token=ghp_1234567890abcdef 时失败。',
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
  for (const secret of [
    'foo@example.com', '13800138000', '11010519491231002X', 'abcdef123456',
    'hunter2', 'sk-1234567890abcdef', 'user:pass', 'token=xyz', '#part', 'alice', 'bob',
    '10.0.0.12',
  ]) assert.equal(result.includes(secret), false, secret)
  assert.equal(result.includes('24.18.0'), true)
})

test('redaction handles empty values and reports changed fields', () => {
  assert.equal(redactText(''), '')
  assert.equal(redactText(null), '')
  assert.equal(redactText(123), '')
  assert.equal(redactText('普通问题描述'), '普通问题描述')
  assert.equal(redactionChanged({ title: '正常标题', description: '正常描述' }), false)
  assert.equal(redactionChanged({ title: 'mail foo@example.com' }), true)
})

test('redacted fields keep only type, title and description', () => {
  const result = redactFeedbackFields({ ...fields, steps: 'secret', expected: 'secret' })
  assert.deepEqual(Object.keys(result).sort(), ['description', 'title', 'type'])
  assert.equal(result.type, 'bug')
  assert.equal(result.title.includes('foo@example.com'), false)
  assert.equal(result.description.includes('hunter2'), false)
  assert.equal(result.description.includes('ghp_1234567890abcdef'), false)
})

test('buildGitHubIssueUrl encodes redacted fields and allowlisted environment only', () => {
  const built = buildGitHubIssueUrl({
    fields,
    environment: {
      os: 'Windows',
      browser: 'Chrome',
      topicId: 'topic-secret',
      workId: 'work-secret',
      path: '/secret',
    },
  })
  assert.equal(built.ok, true)
  const url = new URL(built.value.url)
  assert.equal(url.origin, 'https://github.com')
  assert.equal(url.pathname, '/meow-club/clowder-ai-air/issues/new')
  const title = url.searchParams.get('title')
  const body = url.searchParams.get('body')
  assert.ok(title.startsWith('[功能异常]'))
  for (const secret of ['foo@example.com', 'hunter2', 'ghp_1234567890abcdef', 'topic-secret', 'work-secret', '/secret']) {
    assert.equal(title.includes(secret) || body.includes(secret), false, secret)
  }
  assert.ok(body.includes('- 系统：Windows'))
  assert.ok(body.includes('- 浏览器：Chrome'))
  assert.ok(built.value.markdown.startsWith('# [功能异常]'))
  assert.equal(built.value.markdown.includes('hunter2'), false)
  assert.equal(built.value.body, body)
})
