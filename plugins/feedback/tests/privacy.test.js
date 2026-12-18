import test from 'node:test'
import assert from 'node:assert/strict'
import { redactText } from '../src/redact.js'
import { extractHostEnvironment } from '../src/environment.js'

test('host context drops topic ids, tokens, files and unlisted fields', () => {
  const context = {
    os: 'win32',
    hostVersion: '2.3.1',
    appVersion: '9.9.9',
    token: 'secret',
    topicId: 'private',
    file: { bytes: new ArrayBuffer(42) },
    project: 'C:\\Users\\person',
  }
  assert.deepEqual(extractHostEnvironment(context), { hostVersion: '2.3.1', os: 'Windows' })
})

test('outgoing preview removes auth headers, JSON secrets and multiline private keys', () => {
  const sample =
    'Authorization: Bearer abc123secretvalue\nCookie: sid=private; another=secret\n' +
    '{"apiKey":"secret"}\n-----BEGIN PRIVATE KEY-----\nabc123secretvalue\n-----END PRIVATE KEY-----'
  assert.doesNotMatch(redactText(sample), /secret|private/i)
})
