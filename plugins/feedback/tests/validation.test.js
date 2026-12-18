import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_TARGET,
  FIELD_LIMITS,
  buildGitHubIssueUrl,
  feedbackTypeLabel,
  sanitizeErrorMessage,
  validateFeedbackFields,
  validateIssueUrl,
} from '../src/validation.js'

test('feedback validation normalizes text and reports field errors', () => {
  const ok = validateFeedbackFields({
    type: 'bug',
    title: '  标题  ',
    description: '第一行\r\n第二行',
  })
  assert.equal(ok.ok, true)
  assert.deepEqual(ok.value, { type: 'bug', title: '标题', description: '第一行\n第二行' })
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
  })
  assert.equal(tooLong.ok, false)
  assert.ok(tooLong.errors.title)
  assert.ok(tooLong.errors.description)
})

test('issue URL backfill requires a GitHub issue link for the default target', () => {
  const valid = validateIssueUrl(`https://github.com/${DEFAULT_TARGET.owner}/${DEFAULT_TARGET.repo}/issues/42/`)
  assert.equal(valid.ok, true)
  assert.equal(valid.value.url, `https://github.com/${DEFAULT_TARGET.owner}/${DEFAULT_TARGET.repo}/issues/42`)
  assert.equal(valid.value.number, 42)

  for (const raw of [
    '',
    'http://github.com/meow-club/clowder-ai-air/issues/42',
    'https://evil.example/meow-club/clowder-ai-air/issues/42',
    'https://github.com.evil.example/meow-club/clowder-ai-air/issues/42',
    'https://user:pass@github.com/meow-club/clowder-ai-air/issues/42',
    'https://github.com:443/meow-club/clowder-ai-air/issues/42',
    'https://github.com/meow-club/clowder-ai-air/issues/42?x=1',
    'https://github.com/meow-club/clowder-ai-air/issues/42#issuecomment-1',
    'https://github.com/meow-club/clowder-ai-air/pull/42',
    'https://github.com/meow-club/other/issues/42',
    'https://github.com/meow-club/clowder-ai-air/issues/0',
    'https://github.com/meow-club/clowder-ai-air/issues/abc',
    'javascript:alert(1)',
    'https://github.com/meow-club/clowder-ai-air/issues/42 extra',
  ]) {
    assert.equal(validateIssueUrl(raw).ok, false, raw)
  }
})

test('builders validate fields before generating output', () => {
  assert.throws(() => buildGitHubIssueUrl({
    fields: { type: 'bug', title: '', description: 'x' },
    environment: {},
  }), /标题/)
  assert.throws(() => buildGitHubIssueUrl({
    fields: { type: 'bad', title: 't', description: 'd' },
    environment: {},
  }), /类型/)
})

test('error messages are redacted before display', () => {
  const error = new Error('failed https://hooks.example.com/secret?token=abc Bearer abcdef123456')
  const safe = sanitizeErrorMessage(error, ['https://hooks.example.com/secret?token=abc'])
  assert.equal(safe.includes('secret'), false)
  assert.equal(safe.includes('abcdef123456'), false)
  assert.equal(safe.includes('token=abc'), false)
})
