import test from 'node:test'
import assert from 'node:assert/strict'
import { redactText } from '../src/redact.js'
import { extractHostEnvironment } from '../src/environment.js'

test('environment drops opaque host data, paths, credentials and free-form version strings', () => {
  const context = {
    os: 'win32',
    appVersion: '2.3.1',
    token: 'secret',
    topicId: 'private',
    file: { bytes: new ArrayBuffer(42) },
    runtimeVersion: '2.0; private',
    project: 'C:\\Users\\person',
  }
  assert.deepEqual(extractHostEnvironment(context), { os: 'Windows', appVersion: '2.3.1' })
})

test('outgoing preview removes complete auth headers, JSON secrets and multiline private keys', () => {
  const sample =
    'Authorization: Bearer abc123secretvalue\nCookie: sid=private; another=secret\n' +
    '{"apiKey":"secret"}\n-----BEGIN PRIVATE KEY-----\nabc123secretvalue\n-----END PRIVATE KEY-----'
  assert.doesNotMatch(redactText(sample), /secret|private/i)
})
