import test from 'node:test'
import assert from 'node:assert/strict'
import {
  FIELD_LIMITS,
  buildGitHubIssueUrl,
  buildWebhookPayload,
  feedbackTypeLabel,
  sanitizeErrorMessage,
  validateFeedbackFields,
  validateGitHubTarget,
  validateIssueUrl,
  validateWebhookUrl,
} from '../src/validation.js'

test('validateFeedbackFields normalizes text and reports field errors', () => {
  const ok = validateFeedbackFields({
    type: 'bug',
    title: '  标题  ',
    description: '第一行\r\n第二行',
    steps: '',
    expected: '期望',
  })
  assert.equal(ok.ok, true)
  assert.deepEqual(ok.value, {
    type: 'bug',
    title: '标题',
    description: '第一行\n第二行',
    steps: '',
    expected: '期望',
  })
  assert.equal(feedbackTypeLabel('bug'), '功能异常')
  assert.equal(feedbackTypeLabel('unknown'), '其他')

  const missing = validateFeedbackFields({ type: 'invalid', title: '  ', description: '' })
  assert.equal(missing.ok, false)
  assert.ok(missing.errors.type)
  assert.ok(missing.errors.title)
  assert.ok(missing.errors.description)

  const tooLong = validateFeedbackFields({
    type: 'suggestion',
    title: 'a'.repeat(FIELD_LIMITS.title + 1),
    description: 'b'.repeat(FIELD_LIMITS.description + 1),
    steps: 'c'.repeat(FIELD_LIMITS.steps + 1),
    expected: 'd'.repeat(FIELD_LIMITS.expected + 1),
  })
  assert.equal(tooLong.ok, false)
  assert.ok(tooLong.errors.title)
  assert.ok(tooLong.errors.description)
  assert.ok(tooLong.errors.steps)
  assert.ok(tooLong.errors.expected)
})

test('GitHub target validation restricts owner and repo shapes', () => {
  assert.deepEqual(validateGitHubTarget('acme-org', 'clowder.app_2'), {
    ok: true,
    value: { owner: 'acme-org', repo: 'clowder.app_2' },
  })
  assert.deepEqual(validateGitHubTarget({ owner: ' a ', repo: ' b ' }), {
    ok: true,
    value: { owner: 'a', repo: 'b' },
  })
  for (const [owner, repo] of [
    ['', 'repo'],
    ['owner', ''],
    ['-owner', 'repo'],
    ['owner-', 'repo'],
    ['own--er', 'repo'],
    ['owner/evil', 'repo'],
    ['owner', 'repo/extra'],
    ['owner', '..'],
    ['owner', '.'],
    ['owner', 'bad repo'],
    ['a'.repeat(40), 'repo'],
    ['owner', 'r'.repeat(101)],
    ['owner', 'repo?x=1'],
  ]) {
    assert.equal(validateGitHubTarget(owner, repo).ok, false, `${owner}/${repo} should be rejected`)
  }
})

test('issue URL backfill must match the configured target and issue path', () => {
  const target = { owner: 'Acme', repo: 'App' }
  const valid = validateIssueUrl('https://github.com/acme/app/issues/42/', target)
  assert.equal(valid.ok, true)
  assert.equal(valid.value.url, 'https://github.com/Acme/App/issues/42')
  assert.equal(valid.value.number, 42)

  for (const raw of [
    '',
    'http://github.com/acme/app/issues/42',
    'https://evil.example/acme/app/issues/42',
    'https://github.com.evil.example/acme/app/issues/42',
    'https://user:pass@github.com/acme/app/issues/42',
    'https://github.com:443/acme/app/issues/42',
    'https://github.com/acme/app/issues/42?x=1',
    'https://github.com/acme/app/issues/42#issuecomment-1',
    'https://github.com/acme/app/pull/42',
    'https://github.com/acme/other/issues/42',
    'https://github.com/acme/app/issues/0',
    'https://github.com/acme/app/issues/abc',
    'javascript:alert(1)',
    'https://github.com/acme/app/issues/42 extra',
  ]) {
    assert.equal(validateIssueUrl(raw, target).ok, false, raw)
  }
  assert.equal(validateIssueUrl('https://github.com/acme/app/issues/1', { owner: 'acme', repo: 'other' }).ok, false)
})

test('webhook URL validation allows only clean public HTTPS targets', () => {
  const valid = validateWebhookUrl('https://hooks.example.com/services/feedback')
  assert.equal(valid.ok, true)
  assert.equal(valid.value, 'https://hooks.example.com/services/feedback')
  assert.equal(valid.host, 'hooks.example.com')
  assert.equal(validateWebhookUrl('HTTPS://hooks.example.com/feedback').ok, true)

  for (const raw of [
    '',
    'http://hooks.example.com/feedback',
    'https://localhost/feedback',
    'https://hooks.localhost/feedback',
    'https://hooks.local/feedback',
    'https://hooks.internal/feedback',
    'https://hooks.lan/feedback',
    'https://hooks.home.arpa/feedback',
    'https://hooks.nip.io/feedback',
    'https://127.0.0.1/feedback',
    'https://192.168.1.20/feedback',
    'https://[::1]/feedback',
    'https://user:pass@hooks.example.com/feedback',
    'https://hooks.example.com/feedback?token=abc',
    'https://hooks.example.com/feedback#frag',
    'https://hooks.example.com:443/feedback',
    'https://hooks.example.com:8443/feedback',
    'https://singlelabel/feedback',
    'https://hooks.example.com./feedback',
    'https://hooks.example.com/feedback path',
    'https://hooks.example.com\\feedback',
    'https://hooks.example.123/feedback',
    'ftp://hooks.example.com/feedback',
  ]) {
    assert.equal(validateWebhookUrl(raw).ok, false, raw)
  }
})

test('builders enforce valid fields and sanitize error messages', () => {
  assert.throws(() => buildGitHubIssueUrl({
    target: { owner: 'owner', repo: 'repo' },
    fields: { type: 'bug', title: '', description: 'x' },
    environment: {},
    id: 'fb-x-01020304',
  }), /标题/)
  assert.throws(() => buildWebhookPayload({
    id: 'fb-x-01020304',
    createdAt: '2025-01-01T00:00:00.000Z',
    fields: { type: 'bad', title: 't', description: 'd' },
    environment: {},
  }), /类型/)
  const error = new Error('failed https://hooks.example.com/secret?token=abc Bearer abcdef123456')
  const safe = sanitizeErrorMessage(error, ['https://hooks.example.com/secret?token=abc'])
  assert.ok(!safe.includes('secret'))
  assert.ok(!safe.includes('abcdef123456'))
  assert.ok(!safe.includes('token=abc'))
})
