import test from 'node:test'
import assert from 'node:assert/strict'
import {
  MAX_RECORDS,
  MAX_STATE_BYTES,
  SCHEMA_VERSION,
  buildSnapshot,
  createRecord,
  normalizeState,
  stateBytes,
  trimState,
} from '../src/model.js'

test('createRecord redacts content and sanitizes environment', () => {
  const record = createRecord({
    fields: {
      type: 'bug',
      title: '登录失败 foo@example.com',
      description: 'password=hunter2 无法登录',
    },
    environment: {
      os: 'Windows',
      hostVersion: '1.2.3',
      topicId: 'private-topic',
      token: 'secret',
    },
  })
  assert.equal(record.title.includes('foo@example.com'), false)
  assert.equal(record.description.includes('hunter2'), false)
  assert.deepEqual(record.environment, { hostVersion: '1.2.3', os: 'Windows' })
  assert.equal(record.issueUrl, '')
  assert.ok(record.id)
})

test('normalizeState preserves unknown or old versions instead of overwriting them', () => {
  assert.throws(() => normalizeState({ schemaVersion: 1, records: [] }))
  assert.throws(() => normalizeState('legacy-bytes'))
  const state = normalizeState(null)
  assert.deepEqual(state.records, [])
  assert.deepEqual(state.draft, { type: 'bug', title: '', description: '' })
})

test('normalizeState sanitizes stored state and drops invalid entries', () => {
  const state = normalizeState({
    schemaVersion: SCHEMA_VERSION,
    draft: { type: 'bad', title: ' 标题 ', description: 5 },
    environment: { os: 'Windows', topicId: 'private', hostVersion: '1.0.0' },
    envChoices: { os: false, hostVersion: 'yes', extra: true },
    records: [
      {
        id: 'fb-1',
        type: 'suggestion',
        title: ' 建议 ',
        description: ' 描述 ',
        environment: { os: 'Linux', token: 'secret' },
        submittedAt: '2025-01-02T03:04:05.000Z',
        issueUrl: 'https://github.com/meow-club/clowder-ai-air/issues/9',
      },
      { id: 'bad', title: '', description: 'x' },
      null,
    ],
  })
  assert.equal(state.draft.type, 'bug')
  assert.equal(state.draft.description, '')
  assert.deepEqual(state.environment, { hostVersion: '1.0.0', os: 'Windows' })
  assert.deepEqual(state.envChoices, { os: false, extra: true })
  assert.equal(state.records.length, 1)
  assert.equal(state.records[0].title, '建议')
  assert.deepEqual(state.records[0].environment, { os: 'Linux' })
  assert.equal(state.records[0].issueUrl, 'https://github.com/meow-club/clowder-ai-air/issues/9')
})

test('state trims record count and UTF-8 bytes below the persistence limit', () => {
  const long = '长'.repeat(5000)
  const records = Array.from({ length: MAX_RECORDS + 4 }, (_, index) => ({
    id: `fb-${index}`,
    type: 'bug',
    title: `标题 ${index}`,
    description: long,
    environment: {},
    submittedAt: new Date().toISOString(),
    issueUrl: '',
  }))
  const state = trimState({
    draft: { type: 'bug', title: '草稿', description: '' },
    environment: {},
    envChoices: {},
    records,
  })
  assert.ok(state.records.length <= MAX_RECORDS)
  assert.ok(stateBytes(state) <= MAX_STATE_BYTES)
  assert.ok(Buffer.byteLength(JSON.stringify(buildSnapshot(state))) < 128 * 1024)
})
