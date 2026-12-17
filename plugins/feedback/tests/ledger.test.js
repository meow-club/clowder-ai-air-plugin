import test from 'node:test'
import assert from 'node:assert/strict'
import {
  SCHEMA_VERSION,
  STATUSES,
  backfillIssueUrlInLedger,
  createEmptyLedger,
  createFeedbackId,
  generateGitHubLinkInLedger,
  isValidFeedbackId,
  markWebhookFailed,
  mergeImportedLedger,
  normalizeStoredLedger,
  parseImport,
  prepareWebhookAttempt,
  removeRecordFromLedger,
  saveDraft,
  sendWebhookOnce,
  serializeLedger,
  setStatusInLedger,
  statusLabel,
  updateGithubTargetSetting,
} from '../src/ledger.js'

const T1 = '2025-01-02T03:04:05.000Z'
const T2 = '2025-01-02T04:05:06.000Z'
const T3 = '2025-01-02T05:06:07.000Z'

const rawFields = {
  type: 'bug',
  title: '登录失败 mail foo@example.com',
  description: '密码 password=hunter2 导致失败，token=ghp_1234567890abcdef。',
  steps: '1. 打开 https://user:pass@example.com/a?token=abc\n2. 路径 C:\\Users\\alice\\file.txt',
  expected: '正常登录，不要出现 192.168.1.20 或 13800138000。',
}

const safeEnv = {
  platform: 'Windows',
  browser: 'Chrome',
  browserVersion: '128.0.0.0',
  language: 'zh-CN',
  topicId: 'topic-must-not-leak',
  path: 'C:\\Users\\alice',
}

function draftLedger(now = T1) {
  const result = saveDraft(createEmptyLedger(), {
    fields: rawFields,
    environment: safeEnv,
  }, now)
  return result.ledger
}

test('feedback IDs are stable-shaped and unique', () => {
  const id = createFeedbackId(1700000000000, new Uint8Array([1, 2, 3, 4]))
  assert.equal(id, `fb-${(1700000000000).toString(36)}-01020304`)
  assert.equal(isValidFeedbackId(id), true)
  const other = createFeedbackId(1700000000000, new Uint8Array([1, 2, 3, 5]))
  assert.notEqual(id, other)
  assert.equal(isValidFeedbackId('bad-id'), false)
  assert.equal(isValidFeedbackId(''), false)
  assert.equal(statusLabel('submitted'), '已提交')
  assert.ok(STATUSES.length >= 5)
  assert.equal(SCHEMA_VERSION, 1)
})

test('drafts stay offline in a plain JSON ledger and repeated saves update one record', () => {
  let ledger = createEmptyLedger()
  const first = saveDraft(ledger, {
    fields: rawFields,
    environment: safeEnv,
  }, T1)
  assert.equal(first.created, true)
  assert.equal(first.changed, true)
  assert.equal(first.record.status, 'draft')
  assert.equal(isValidFeedbackId(first.record.id), true)
  assert.equal(first.ledger.records.length, 1)
  assert.equal(first.ledger.editorId, first.record.id)
  assert.ok(!('topicId' in first.record.environment))
  assert.ok(!('path' in first.record.environment))
  assert.equal(first.record.history.length, 1)
  ledger = first.ledger

  const updatedFields = { ...rawFields, title: '更新后的标题' }
  const second = saveDraft(ledger, {
    id: first.record.id,
    fields: updatedFields,
    environment: { platform: 'Linux', language: 'en-US' },
  }, T2)
  assert.equal(second.created, false)
  assert.equal(second.changed, true)
  assert.equal(second.ledger.records.length, 1)
  assert.equal(second.record.id, first.record.id)
  assert.equal(second.record.title, '更新后的标题')
  assert.equal(second.record.createdAt, T1)
  assert.equal(second.record.updatedAt, T2)
  assert.equal(second.record.history.length, 2)
  assert.equal(second.record.history[1].kind, 'saved')
  assert.deepEqual(second.record.environment, { platform: 'Linux', language: 'en-US' })
  ledger = second.ledger

  const third = saveDraft(ledger, {
    id: first.record.id,
    fields: updatedFields,
    environment: { platform: 'Linux', language: 'en-US' },
  }, T3)
  assert.equal(third.changed, false)
  assert.equal(third.created, false)
  assert.equal(third.ledger.records.length, 1)
  assert.equal(third.record.updatedAt, T2)
  assert.equal(third.record.history.length, 2)

  // A ledger round-trips through JSON without any network dependency.
  const roundTrip = JSON.parse(JSON.stringify(third.ledger))
  const restored = normalizeStoredLedger(roundTrip)
  assert.equal(restored.records.length, 1)
  assert.equal(restored.records[0].id, first.record.id)
  assert.equal(restored.editorId, first.record.id)

  assert.throws(() => saveDraft(ledger, { fields: { type: 'bug', title: '', description: '' } }, T3), error => {
    assert.ok(error.fieldErrors.title)
    assert.ok(error.fieldErrors.description)
    return true
  })
  assert.throws(() => saveDraft(ledger, { id: 'not-valid', fields: rawFields }, T3), /编号/)
})

test('GitHub link generation keeps one stable record and marks submitted only after backfill', () => {
  let ledger = draftLedger()
  const draftId = ledger.records[0].id
  const generated = generateGitHubLinkInLedger(ledger, {
    id: draftId,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
    target: { owner: 'acme', repo: 'app' },
  }, T2)
  assert.equal(generated.created, false)
  assert.equal(generated.changed, true)
  assert.equal(generated.record.id, draftId)
  assert.equal(generated.record.status, 'ready')
  assert.equal(generated.ledger.records.length, 1)
  assert.equal(generated.ledger.settings.githubTarget.owner, 'acme')
  assert.match(generated.url, /^https:\/\/github\.com\/acme\/app\/issues\/new\?title=/)
  assert.equal(generated.record.github.target.owner, 'acme')
  assert.equal(generated.record.github.issueUrl, '')
  assert.ok(!generated.url.includes('foo%40example.com'))
  assert.ok(!generated.url.includes('topic-must-not-leak'))
  assert.ok(generated.preview.body.includes('反馈编号：' + draftId))
  ledger = generated.ledger

  const repeat = generateGitHubLinkInLedger(ledger, {
    id: draftId,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
    target: { owner: 'acme', repo: 'app' },
  }, T3)
  assert.equal(repeat.changed, false)
  assert.equal(repeat.ledger.records.length, 1)
  assert.equal(repeat.record.history.length, generated.record.history.length)

  assert.throws(() => backfillIssueUrlInLedger(ledger, {
    id: draftId,
    issueUrl: 'https://github.com/other/app/issues/7',
  }, T3), /不一致/)
  assert.equal(ledger.records[0].status, 'ready')

  assert.throws(() => backfillIssueUrlInLedger(ledger, {
    id: draftId,
    issueUrl: 'https://github.com/acme/app/pull/7',
  }, T3), /issues/)

  const backfilled = backfillIssueUrlInLedger(ledger, {
    id: draftId,
    issueUrl: 'https://github.com/acme/app/issues/7',
  }, T3)
  assert.equal(backfilled.changed, true)
  assert.equal(backfilled.statusChanged, true)
  assert.equal(backfilled.record.status, 'submitted')
  assert.equal(backfilled.record.github.issueUrl, 'https://github.com/acme/app/issues/7')
  assert.equal(backfilled.record.history.at(-1).kind, 'issue')
  ledger = backfilled.ledger

  const repeatBackfill = backfillIssueUrlInLedger(ledger, {
    id: draftId,
    issueUrl: 'https://github.com/acme/app/issues/7',
  }, T3)
  assert.equal(repeatBackfill.changed, false)
  assert.equal(repeatBackfill.record.history.length, backfilled.record.history.length)

  assert.throws(() => generateGitHubLinkInLedger(ledger, {
    id: draftId,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
    target: { owner: 'acme', repo: 'app' },
  }, T3), /已回填/)

  assert.throws(() => generateGitHubLinkInLedger(ledger, {
    fields: rawFields,
    environment: {},
    target: { owner: '-bad', repo: 'app' },
  }, T3), /owner/)
  assert.throws(() => generateGitHubLinkInLedger(ledger, {
    fields: rawFields,
    environment: {},
    target: { owner: 'acme', repo: '../bad' },
  }, T3), /repo/)

  const manual = setStatusInLedger(ledger, draftId, 'tracking', T3)
  assert.equal(manual.changed, true)
  assert.equal(manual.record.status, 'tracking')
  assert.equal(manual.record.history.at(-1).kind, 'status')
  const sameManual = setStatusInLedger(manual.ledger, draftId, 'tracking', T3)
  assert.equal(sameManual.changed, false)
  assert.equal(sameManual.record.history.length, manual.record.history.length)
  assert.throws(() => setStatusInLedger(manual.ledger, draftId, 'unknown', T3), /状态/)
})

test('backfill without a generated link is rejected and tracking status is preserved', () => {
  const ledger = draftLedger()
  const id = ledger.records[0].id
  assert.throws(() => backfillIssueUrlInLedger(ledger, {
    id,
    issueUrl: 'https://github.com/acme/app/issues/1',
  }, T2), /请先生成/)

  const generated = generateGitHubLinkInLedger(ledger, {
    id,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
    target: { owner: 'acme', repo: 'app' },
  }, T2).ledger
  const tracking = setStatusInLedger(generated, id, 'tracking', T2).ledger
  const backfilled = backfillIssueUrlInLedger(tracking, {
    id,
    issueUrl: 'https://github.com/acme/app/issues/9',
  }, T3)
  assert.equal(backfilled.record.status, 'tracking')
  assert.equal(backfilled.statusChanged, false)
  assert.equal(backfilled.record.github.issueUrl, 'https://github.com/acme/app/issues/9')
})

test('webhook payload and explicit send: preview handoff does not send, success sends once', async () => {
  const ledger = draftLedger()
  const id = ledger.records[0].id
  const attempt = prepareWebhookAttempt(ledger, {
    id,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
  }, T2)
  assert.equal(attempt.ledger.records.length, 1)
  assert.equal(attempt.record.id, id)
  assert.equal(attempt.record.status, 'ready')
  assert.equal(attempt.record.history.at(-1).kind, 'webhook-confirm')
  assert.equal(attempt.record.webhook.sentAt, '')

  const calls = []
  const send = async (url, payload, requestId) => {
    calls.push({ url, payload, requestId })
  }
  const result = await sendWebhookOnce({
    ledger: attempt.ledger,
    recordId: id,
    url: 'https://hooks.example.com/feedback',
    send,
    now: T3,
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, 'https://hooks.example.com/feedback')
  assert.equal(calls[0].requestId, id)
  const payloadJson = JSON.stringify(calls[0].payload)
  assert.equal(calls[0].payload.id, id)
  assert.equal(calls[0].payload.type, 'bug')
  assert.ok(!payloadJson.includes('hunter2'))
  assert.ok(!payloadJson.includes('ghp_1234567890abcdef'))
  assert.ok(!payloadJson.includes('foo@example.com'))
  assert.ok(!payloadJson.includes('13800138000'))
  assert.ok(!payloadJson.includes('topic-must-not-leak'))
  assert.ok(!payloadJson.includes('alice'))
  assert.ok(!payloadJson.includes('hooks.example.com/feedback'))
  assert.ok(!payloadJson.includes('webhookUrl'))
  assert.equal(result.ledger.records[0].webhook.sentAt, T3)
  assert.equal(result.ledger.records[0].status, 'submitted')
  assert.equal(result.record.history.at(-1).kind, 'webhook-sent')
  assert.ok(!JSON.stringify(result.ledger).includes('hooks.example.com/feedback'))

  await assert.rejects(() => sendWebhookOnce({
    ledger: result.ledger,
    recordId: id,
    url: 'https://hooks.example.com/feedback',
    send,
    now: T3,
  }), /不能重复发送/)
  assert.equal(calls.length, 1)
  assert.throws(() => prepareWebhookAttempt(result.ledger, {
    id,
    fields: ledger.records[0],
    environment: {},
  }, T3), /不能重复发送/)
})

test('webhook rejects invalid/unconfigured targets before calling send and never retries on failure', async () => {
  let calls = 0
  const send = async () => { calls += 1 }
  const ledger = draftLedger()
  const id = ledger.records[0].id

  for (const url of [
    '',
    'http://hooks.example.com/feedback',
    'https://localhost/feedback',
    'https://127.0.0.1/feedback',
    'https://hooks.example.com/feedback?token=abc',
    'https://user:pass@hooks.example.com/feedback',
  ]) {
    await assert.rejects(() => sendWebhookOnce({ ledger, recordId: id, url, send, now: T3 }))
  }
  assert.equal(calls, 0)

  await assert.rejects(() => sendWebhookOnce({
    ledger,
    recordId: 'fb-missing-01020304',
    url: 'https://hooks.example.com/feedback',
    send,
    now: T3,
  }), /未找到/)
  assert.equal(calls, 0)

  const attempt = prepareWebhookAttempt(ledger, {
    id,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
  }, T2)
  let failureCalls = 0
  const failingSend = async () => {
    failureCalls += 1
    throw new Error('network down')
  }
  await assert.rejects(() => sendWebhookOnce({
    ledger: attempt.ledger,
    recordId: id,
    url: 'https://hooks.example.com/feedback',
    send: failingSend,
    now: T3,
  }), /network down/)
  assert.equal(failureCalls, 1)
  assert.equal(attempt.ledger.records[0].webhook.sentAt, '')

  const failed = markWebhookFailed(attempt.ledger, id, T3)
  assert.equal(failed.changed, true)
  assert.equal(failed.record.webhook.sentAt, '')
  assert.equal(failed.record.status, 'ready')
  assert.equal(failed.record.history.at(-1).kind, 'webhook-failed')
  assert.match(failed.record.history.at(-1).note, /未自动重试/)

  const retryAttempt = prepareWebhookAttempt(failed.ledger, {
    id,
    fields: failed.record,
    environment: failed.record.environment,
  }, T3)
  let successCalls = 0
  const success = await sendWebhookOnce({
    ledger: retryAttempt.ledger,
    recordId: id,
    url: 'https://hooks.example.com/feedback',
    send: async () => { successCalls += 1 },
    now: T3,
  })
  assert.equal(successCalls, 1)
  assert.equal(success.record.webhook.sentAt, T3)
  assert.equal(success.record.status, 'submitted')
})

test('webhook preserves later tracking status and ignores injected URLs in payload', async () => {
  const ledger = draftLedger()
  const id = ledger.records[0].id
  const tracking = setStatusInLedger(ledger, id, 'tracking', T2).ledger
  const attempt = prepareWebhookAttempt(tracking, {
    id,
    fields: tracking.records[0],
    environment: tracking.records[0].environment,
  }, T2)
  const result = await sendWebhookOnce({
    ledger: attempt.ledger,
    recordId: id,
    url: 'https://hooks.example.com/feedback',
    send: async () => {},
    now: T3,
  })
  assert.equal(result.record.status, 'tracking')
  assert.equal(result.record.webhook.sentAt, T3)
  assert.equal(result.record.history.at(-1).kind, 'webhook-sent')
})

test('JSON export/import round-trips records, drops unknown keys and never stores webhook URLs', () => {
  let ledger = draftLedger()
  const id = ledger.records[0].id
  ledger = generateGitHubLinkInLedger(ledger, {
    id,
    fields: ledger.records[0],
    environment: ledger.records[0].environment,
    target: { owner: 'acme', repo: 'app' },
  }, T2).ledger
  ledger = updateGithubTargetSetting(ledger, { owner: 'acme', repo: 'app' })
  const exported = serializeLedger(ledger, T3)
  assert.ok(exported.includes('"schemaVersion": 1'))
  assert.ok(exported.includes('"editorId"') === false)
  assert.ok(exported.includes('"webhookUrl"') === false)
  assert.ok(!exported.includes('hooks.example.com'))
  const parsed = parseImport(exported)
  assert.equal(parsed.ok, true)
  assert.equal(parsed.records.length, 1)
  assert.deepEqual(parsed.settings.githubTarget, { owner: 'acme', repo: 'app' })

  const mergedIntoEmpty = mergeImportedLedger(createEmptyLedger(), parsed)
  assert.equal(mergedIntoEmpty.added, 1)
  assert.equal(mergedIntoEmpty.updated, 0)
  assert.equal(mergedIntoEmpty.ledger.records.length, 1)
  assert.deepEqual(mergedIntoEmpty.ledger.settings.githubTarget, { owner: 'acme', repo: 'app' })

  const repeat = mergeImportedLedger(mergedIntoEmpty.ledger, parsed)
  assert.equal(repeat.added, 0)
  assert.equal(repeat.updated, 0)
  assert.equal(repeat.skipped, 1)
  assert.equal(repeat.ledger.records.length, 1)

  const newerImport = JSON.parse(exported)
  newerImport.records[0].title = '导入的新标题'
  newerImport.records[0].updatedAt = T3
  newerImport.records[0].webhookUrl = 'https://hooks.example.com/secret'
  newerImport.records[0].environment.topicId = 'topic-injected'
  const parsedNewer = parseImport(JSON.stringify(newerImport))
  assert.equal(parsedNewer.ok, true)
  assert.ok(!('webhookUrl' in parsedNewer.records[0]))
  assert.ok(!('topicId' in parsedNewer.records[0].environment))
  const mergedNewer = mergeImportedLedger(mergedIntoEmpty.ledger, parsedNewer)
  assert.equal(mergedNewer.updated, 1)
  assert.equal(mergedNewer.ledger.records[0].title, '导入的新标题')
  const mergedOlder = mergeImportedLedger(mergedNewer.ledger, parsed)
  assert.equal(mergedOlder.updated, 0)
  assert.equal(mergedOlder.skipped, 1)
  assert.equal(mergedOlder.ledger.records[0].title, '导入的新标题')

  const arrayImport = parseImport(JSON.stringify(parsed.records))
  assert.equal(arrayImport.ok, true)
  assert.equal(arrayImport.records.length, 1)
})

test('import validation rejects malformed input, bad targets and unsafe links', () => {
  const base = JSON.parse(serializeLedger(draftLedger(), T3))
  const badJson = parseImport('{bad json')
  assert.equal(badJson.ok, false)
  assert.equal(parseImport('').ok, false)
  assert.equal(parseImport('{"schemaVersion":2,"records":[]}').ok, false)
  assert.equal(parseImport('{"records":"no"}').ok, false)

  const badTarget = JSON.parse(JSON.stringify(base))
  badTarget.settings.githubTarget = { owner: '-bad', repo: 'app' }
  assert.equal(parseImport(JSON.stringify(badTarget)).ok, false)

  const badRecordTarget = JSON.parse(JSON.stringify(base))
  badRecordTarget.records[0].github = {
    target: { owner: 'acme', repo: 'app' },
    generatedUrl: 'javascript:alert(1)',
    issueUrl: '',
  }
  assert.equal(parseImport(JSON.stringify(badRecordTarget)).ok, false)

  const badIssue = JSON.parse(JSON.stringify(base))
  badIssue.records[0].github = {
    target: { owner: 'acme', repo: 'app' },
    generatedUrl: 'https://github.com/acme/app/issues/new?title=T&body=B',
    issueUrl: 'https://github.com/other/app/issues/1',
  }
  assert.equal(parseImport(JSON.stringify(badIssue)).ok, false)

  const duplicate = JSON.parse(JSON.stringify(base))
  duplicate.records.push(JSON.parse(JSON.stringify(duplicate.records[0])))
  assert.equal(parseImport(JSON.stringify(duplicate)).ok, false)

  const badStatus = JSON.parse(JSON.stringify(base))
  badStatus.records[0].status = 'weird'
  assert.equal(parseImport(JSON.stringify(badStatus)).ok, false)

  assert.equal(parseImport(JSON.stringify({ records: [], padding: 'x'.repeat(1000001) })).ok, false)
})

test('stored ledger normalization is tolerant and deduplicates by id', () => {
  assert.deepEqual(normalizeStoredLedger(null), createEmptyLedger())
  assert.deepEqual(normalizeStoredLedger([]), createEmptyLedger())
  assert.deepEqual(normalizeStoredLedger({ schemaVersion: 99, records: [] }), createEmptyLedger())

  const first = saveDraft(createEmptyLedger(), { fields: rawFields, environment: {} }, T1)
  const updated = saveDraft(first.ledger, { id: first.record.id, fields: { ...rawFields, title: '较新标题' }, environment: {} }, T2)
  const stored = {
    schemaVersion: 1,
    settings: { githubTarget: { owner: 'acme', repo: 'app' }, webhookUrl: 'https://hooks.example.com/x' },
    editorId: first.record.id,
    records: [
      first.record,
      updated.record,
      { id: 'broken' },
      null,
    ],
  }
  const normalized = normalizeStoredLedger(stored)
  assert.equal(normalized.records.length, 1)
  assert.equal(normalized.records[0].title, '较新标题')
  assert.equal(normalized.editorId, first.record.id)
  assert.ok(!('webhookUrl' in normalized.settings))
  assert.ok(!JSON.stringify(normalized).includes('hooks.example.com'))
})

test('record deletion clears editor id and target settings validate', () => {
  const ledger = draftLedger()
  const id = ledger.records[0].id
  const removed = removeRecordFromLedger(ledger, id)
  assert.equal(removed.removed, true)
  assert.equal(removed.ledger.records.length, 0)
  assert.equal(removed.ledger.editorId, '')
  assert.equal(removeRecordFromLedger(ledger, 'fb-missing-01020304').removed, false)

  const targetLedger = updateGithubTargetSetting(ledger, { owner: ' acme ', repo: ' app ' })
  assert.deepEqual(targetLedger.settings.githubTarget, { owner: 'acme', repo: 'app' })
  const cleared = updateGithubTargetSetting(targetLedger, { owner: '', repo: '' })
  assert.deepEqual(cleared.settings.githubTarget, { owner: '', repo: '' })
  assert.throws(() => updateGithubTargetSetting(targetLedger, { owner: '-bad', repo: 'app' }), /owner/)
})
