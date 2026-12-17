// Pure feedback ledger operations: drafts, history, stable IDs, imports and explicit sends.

import { redactFeedbackFields } from './redact.js'
import { sanitizeEnvironment } from './environment.js'
import {
  FEEDBACK_TYPES,
  feedbackTypeLabel,
  validateFeedbackFields,
  validateGitHubTarget,
  validateIssueUrl,
  validateWebhookUrl,
  buildGitHubIssueUrl,
  buildWebhookPayload,
} from './validation.js'

export const SCHEMA_VERSION = 1
export const STATUSES = [
  { value: 'draft', label: '草稿' },
  { value: 'ready', label: '待提交' },
  { value: 'submitted', label: '已提交' },
  { value: 'tracking', label: '跟进中' },
  { value: 'resolved', label: '已解决' },
  { value: 'closed', label: '已关闭' },
]
const STATUS_VALUES = new Set(STATUSES.map(item => item.value))
const HISTORY_KINDS = new Set([
  'created', 'saved', 'github-link', 'issue', 'status',
  'webhook-confirm', 'webhook-sent', 'webhook-failed', 'imported', 'event',
])
const HISTORY_LIMIT = 100
const MAX_IMPORT_RECORDS = 1000
const ID_RE = /^fb-[a-z0-9]+-[a-f0-9]{8}$/

export function isValidFeedbackId(id) {
  return typeof id === 'string' && ID_RE.test(id)
}

export function statusLabel(status) {
  return STATUSES.find(item => item.value === status)?.label || '草稿'
}

export function createFeedbackId(now = Date.now(), randomBytes) {
  let bytes = randomBytes
  if (!(bytes instanceof Uint8Array) || bytes.length < 4) {
    bytes = new Uint8Array(4)
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes)
    else for (let i = 0; i < 4; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  }
  const hex = Array.from(bytes.slice(0, 4), byte => byte.toString(16).padStart(2, '0')).join('')
  const ms = typeof now === 'number' && Number.isFinite(now) ? Math.max(0, Math.floor(now)) : Date.now()
  return `fb-${ms.toString(36)}-${hex}`
}

export function createEmptyLedger() {
  return {
    schemaVersion: SCHEMA_VERSION,
    editorId: '',
    settings: { githubTarget: { owner: '', repo: '' } },
    records: [],
  }
}

function cloneJson(value) {
  return value == null ? value : JSON.parse(JSON.stringify(value))
}

function timeValue(now = new Date()) {
  const candidate = typeof now === 'function' ? now() : now
  if (candidate instanceof Date && !Number.isNaN(candidate.getTime())) return candidate.toISOString()
  if (typeof candidate === 'number' && Number.isFinite(candidate)) return new Date(candidate).toISOString()
  if (typeof candidate === 'string') {
    const ms = Date.parse(candidate)
    if (!Number.isNaN(ms)) return new Date(ms).toISOString()
  }
  return new Date().toISOString()
}

function parseIso(value) {
  if (typeof value !== 'string' || !value.trim()) return ''
  const ms = Date.parse(value)
  return Number.isNaN(ms) ? '' : new Date(ms).toISOString()
}

function makeError(message, extras = {}) {
  const error = new Error(message)
  Object.assign(error, extras)
  return error
}

function fieldValidationError(errors) {
  const first = Object.values(errors)[0] || '内容校验失败。'
  return makeError(first, { fieldErrors: errors })
}

function targetError(check) {
  return makeError(check.error, { field: check.field || 'target' })
}

function fieldsFromRecord(record) {
  return {
    type: record.type,
    title: record.title,
    description: record.description,
    steps: record.steps || '',
    expected: record.expected || '',
  }
}

function sameFields(a, b) {
  return ['type', 'title', 'description', 'steps', 'expected'].every(key => (a[key] || '') === (b[key] || ''))
}

function sameEnvironment(a, b) {
  return JSON.stringify(sanitizeEnvironment(a)) === JSON.stringify(sanitizeEnvironment(b))
}

function appendHistory(record, entry) {
  const history = Array.isArray(record.history) ? record.history : []
  history.push(entry)
  record.history = history.slice(-HISTORY_LIMIT)
}

function ensureLedgerShape(ledger) {
  const next = cloneJson(ledger || createEmptyLedger())
  next.schemaVersion = SCHEMA_VERSION
  if (!next.settings || typeof next.settings !== 'object') next.settings = {}
  if (!next.settings.githubTarget || typeof next.settings.githubTarget !== 'object') {
    next.settings.githubTarget = { owner: '', repo: '' }
  }
  if (!Array.isArray(next.records)) next.records = []
  if (typeof next.editorId !== 'string') next.editorId = ''
  return next
}

function emptyGithub() {
  return { target: null, generatedUrl: '', issueUrl: '' }
}

function validateGeneratedGithubUrl(raw, target) {
  if (typeof raw !== 'string') return { ok: false, error: '提交链接无效。' }
  const text = raw.trim()
  if (!text || text.length > 120000 || /[\s\\\u0000-\u001f\u007f]/.test(text)) {
    return { ok: false, error: '提交链接无效。' }
  }
  if (!target) return { ok: false, error: '提交链接缺少目标仓库。' }
  let parsed
  try {
    parsed = new URL(text)
  } catch {
    return { ok: false, error: '提交链接无效。' }
  }
  if (parsed.protocol !== 'https:' || parsed.hostname.toLowerCase() !== 'github.com' ||
      parsed.username || parsed.password || parsed.port || parsed.hash) {
    return { ok: false, error: '提交链接必须指向 github.com。' }
  }
  const segments = parsed.pathname.split('/').filter(Boolean)
  if (segments.length !== 4 || segments[2] !== 'issues' || segments[3] !== 'new') {
    return { ok: false, error: '提交链接路径无效。' }
  }
  if (segments[0].toLowerCase() !== target.owner.toLowerCase() ||
      segments[1].toLowerCase() !== target.repo.toLowerCase()) {
    return { ok: false, error: '提交链接与目标仓库不一致。' }
  }
  if (!parsed.search) return { ok: false, error: '提交链接缺少预填内容。' }
  const title = parsed.searchParams.get('title')
  const body = parsed.searchParams.get('body')
  if (!title || !body) return { ok: false, error: '提交链接缺少标题或正文。' }
  return { ok: true, value: text }
}

function normalizeHistory(rawHistory, fallback) {
  const result = []
  if (!Array.isArray(rawHistory)) return result
  for (const raw of rawHistory) {
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) continue
    const at = parseIso(raw.at)
    if (!at) continue
    const status = STATUS_VALUES.has(raw.status) ? raw.status : fallback
    const kind = HISTORY_KINDS.has(raw.kind) ? raw.kind : 'event'
    const note = typeof raw.note === 'string' ? raw.note.trim().slice(0, 300) : ''
    result.push({ at, kind, status, note })
  }
  return result.slice(-HISTORY_LIMIT)
}

export function sanitizeRecord(raw, { lenient = false } = {}) {
  const fail = error => ({ ok: false, error })
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return fail('记录格式无效。')
  if (!isValidFeedbackId(raw.id)) return fail('反馈编号无效。')
  const fieldsCheck = validateFeedbackFields(raw)
  if (!fieldsCheck.ok) return fail(Object.values(fieldsCheck.errors)[0])
  const createdAt = parseIso(raw.createdAt)
  if (!createdAt) return fail('创建时间无效。')
  const updatedAt = parseIso(raw.updatedAt || raw.createdAt)
  if (!updatedAt) return fail('更新时间无效。')
  const status = raw.status == null ? 'draft' : raw.status
  if (!STATUS_VALUES.has(status)) return fail('状态无效。')

  const githubRaw = raw.github
  const github = emptyGithub()
  if (githubRaw != null) {
    if (typeof githubRaw !== 'object' || Array.isArray(githubRaw)) return fail('GitHub 状态无效。')
    if (githubRaw.target != null) {
      const targetCheck = validateGitHubTarget(githubRaw.target)
      if (!targetCheck.ok) return fail(targetCheck.error)
      github.target = targetCheck.value
    }
    if (githubRaw.generatedUrl) {
      const generatedCheck = validateGeneratedGithubUrl(githubRaw.generatedUrl, github.target)
      if (!generatedCheck.ok) return fail(generatedCheck.error)
      github.generatedUrl = generatedCheck.value
    }
    if (githubRaw.issueUrl) {
      const issueCheck = validateIssueUrl(githubRaw.issueUrl, github.target)
      if (!issueCheck.ok) return fail(issueCheck.error)
      github.issueUrl = issueCheck.value.url
    }
    if (github.issueUrl && !github.generatedUrl) return fail('Issue 链接缺少对应的提交链接。')
  }

  const webhook = { sentAt: '' }
  const webhookRaw = raw.webhook
  if (webhookRaw != null) {
    if (typeof webhookRaw !== 'object' || Array.isArray(webhookRaw)) return fail('Webhook 状态无效。')
    if (webhookRaw.sentAt) {
      const sentAt = parseIso(webhookRaw.sentAt)
      if (!sentAt) return fail('Webhook 提交时间无效。')
      webhook.sentAt = sentAt
    }
  }

  let history = normalizeHistory(raw.history, status)
  if (!history.length) {
    history = [{
      at: createdAt,
      kind: lenient ? 'event' : 'imported',
      status,
      note: lenient ? '已载入本地记录' : '导入的反馈记录',
    }]
  }
  const fields = fieldsCheck.value
  return {
    ok: true,
    value: {
      id: raw.id,
      createdAt,
      updatedAt: updatedAt < createdAt ? createdAt : updatedAt,
      type: fields.type,
      title: fields.title,
      description: fields.description,
      steps: fields.steps,
      expected: fields.expected,
      environment: sanitizeEnvironment(raw.environment),
      status,
      github,
      webhook,
      history,
    },
  }
}

function normalizeTargetSetting(rawTarget) {
  if (!rawTarget || typeof rawTarget !== 'object' || Array.isArray(rawTarget)) return { owner: '', repo: '' }
  const owner = typeof rawTarget.owner === 'string' ? rawTarget.owner.trim() : ''
  const repo = typeof rawTarget.repo === 'string' ? rawTarget.repo.trim() : ''
  if (!owner && !repo) return { owner: '', repo: '' }
  const check = validateGitHubTarget(owner, repo)
  return check.ok ? check.value : { owner: '', repo: '' }
}

export function normalizeStoredLedger(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return createEmptyLedger()
  if (raw.schemaVersion != null && raw.schemaVersion !== SCHEMA_VERSION) return createEmptyLedger()
  const ledger = createEmptyLedger()
  ledger.settings.githubTarget = normalizeTargetSetting(raw.settings?.githubTarget)
  const seen = new Map()
  if (Array.isArray(raw.records)) {
    for (const item of raw.records.slice(0, MAX_IMPORT_RECORDS)) {
      const check = sanitizeRecord(item, { lenient: true })
      if (!check.ok) continue
      const record = check.value
      if (seen.has(record.id)) {
        const existing = seen.get(record.id)
        if (record.updatedAt > existing.updatedAt) seen.set(record.id, record)
      } else {
        seen.set(record.id, record)
      }
    }
  }
  ledger.records = Array.from(seen.values())
  if (isValidFeedbackId(raw.editorId) && seen.has(raw.editorId)) ledger.editorId = raw.editorId
  return ledger
}

export function updateGithubTargetSetting(ledger, target) {
  const next = ensureLedgerShape(ledger)
  const owner = typeof target?.owner === 'string' ? target.owner.trim() : ''
  const repo = typeof target?.repo === 'string' ? target.repo.trim() : ''
  if (!owner && !repo) {
    next.settings.githubTarget = { owner: '', repo: '' }
    return next
  }
  const check = validateGitHubTarget(owner, repo)
  if (!check.ok) throw targetError(check)
  next.settings.githubTarget = check.value
  return next
}

export function saveDraft(ledger, input = {}, now = new Date()) {
  const fieldsCheck = validateFeedbackFields(input.fields)
  if (!fieldsCheck.ok) throw fieldValidationError(fieldsCheck.errors)
  const timestamp = timeValue(now)
  const id = input.id ? String(input.id) : createFeedbackId(Date.parse(timestamp), undefined)
  if (!isValidFeedbackId(id)) throw makeError('反馈编号格式无效。')
  const safeEnvironment = sanitizeEnvironment(input.environment)
  const fields = fieldsCheck.value
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  next.editorId = id

  if (index >= 0) {
    const current = next.records[index]
    const recordChanged = !sameFields(current, fields) || !sameEnvironment(current.environment, safeEnvironment)
    if (!recordChanged) {
      return { ledger: next, record: current, created: false, changed: false }
    }
    const updated = {
      ...current,
      ...fields,
      environment: safeEnvironment,
      updatedAt: timestamp,
    }
    appendHistory(updated, { at: timestamp, kind: 'saved', status: updated.status, note: '更新了反馈内容' })
    next.records[index] = updated
    return { ledger: next, record: updated, created: false, changed: true }
  }

  const record = {
    id,
    createdAt: timestamp,
    updatedAt: timestamp,
    ...fields,
    environment: safeEnvironment,
    status: 'draft',
    github: emptyGithub(),
    webhook: { sentAt: '' },
    history: [{ at: timestamp, kind: 'created', status: 'draft', note: '创建草稿' }],
  }
  next.records.push(record)
  return { ledger: next, record, created: true, changed: true }
}

export function generateGitHubLinkInLedger(ledger, input = {}, now = new Date()) {
  const fieldsCheck = validateFeedbackFields(input.fields)
  if (!fieldsCheck.ok) throw fieldValidationError(fieldsCheck.errors)
  const targetCheck = validateGitHubTarget(input.target)
  if (!targetCheck.ok) throw targetError(targetCheck)
  const timestamp = timeValue(now)
  const id = input.id ? String(input.id) : createFeedbackId(Date.parse(timestamp), undefined)
  if (!isValidFeedbackId(id)) throw makeError('反馈编号格式无效。')
  const safeEnvironment = sanitizeEnvironment(input.environment)
  const fields = fieldsCheck.value
  const target = targetCheck.value
  const built = buildGitHubIssueUrl({ target, fields, environment: safeEnvironment, id })
  if (!built.ok) throw makeError('无法生成 GitHub 提交链接。')
  const url = built.value.url
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  next.editorId = id
  next.settings.githubTarget = target

  if (index >= 0) {
    const current = next.records[index]
    if (current.github?.issueUrl) throw makeError('该反馈已回填 Issue 链接，不能重新生成提交链接。')
    const sameTarget = current.github?.target?.owner?.toLowerCase() === target.owner.toLowerCase() &&
      current.github?.target?.repo?.toLowerCase() === target.repo.toLowerCase()
    const sameContent = sameFields(current, fields) && sameEnvironment(current.environment, safeEnvironment)
    if (current.github?.generatedUrl === url && sameTarget && sameContent) {
      return { ledger: next, record: current, created: false, changed: false, url, preview: built.value }
    }
    const previousUrl = current.github?.generatedUrl || ''
    const nextStatus = current.status === 'draft' ? 'ready' : current.status
    const updated = {
      ...current,
      ...fields,
      environment: safeEnvironment,
      status: nextStatus,
      updatedAt: timestamp,
      github: {
        target,
        generatedUrl: url,
        issueUrl: current.github?.issueUrl || '',
      },
    }
    appendHistory(updated, {
      at: timestamp,
      kind: 'github-link',
      status: nextStatus,
      note: previousUrl ? '更新了 GitHub 提交链接' : '已生成 GitHub 提交链接',
    })
    next.records[index] = updated
    return { ledger: next, record: updated, created: false, changed: true, url, preview: built.value }
  }

  const record = {
    id,
    createdAt: timestamp,
    updatedAt: timestamp,
    ...fields,
    environment: safeEnvironment,
    status: 'ready',
    github: { target, generatedUrl: url, issueUrl: '' },
    webhook: { sentAt: '' },
    history: [{ at: timestamp, kind: 'created', status: 'ready', note: '创建记录并生成 GitHub 提交链接' }],
  }
  next.records.push(record)
  return { ledger: next, record, created: true, changed: true, url, preview: built.value }
}

export function backfillIssueUrlInLedger(ledger, input = {}, now = new Date()) {
  const id = String(input.id || '')
  if (!isValidFeedbackId(id)) throw makeError('反馈编号无效。')
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  if (index < 0) throw makeError('未找到对应的反馈记录。')
  const current = next.records[index]
  if (!current.github?.generatedUrl || !current.github?.target) {
    throw makeError('请先生成 GitHub 提交链接，再回填对应的 Issue 链接。')
  }
  const check = validateIssueUrl(input.issueUrl, current.github.target)
  if (!check.ok) throw makeError(check.error)
  const canonical = check.value.url
  if (current.github.issueUrl === canonical) {
    return { ledger: next, record: current, changed: false, statusChanged: false }
  }
  const timestamp = timeValue(now)
  const previousUrl = current.github.issueUrl
  const previousStatus = current.status
  const nextStatus = previousStatus === 'draft' || previousStatus === 'ready' ? 'submitted' : previousStatus
  const updated = {
    ...current,
    status: nextStatus,
    updatedAt: timestamp,
    github: { ...current.github, issueUrl: canonical },
  }
  appendHistory(updated, {
    at: timestamp,
    kind: 'issue',
    status: nextStatus,
    note: previousUrl
      ? '更新了 Issue 链接'
      : (nextStatus === 'submitted' && previousStatus !== 'submitted'
        ? '已回填 Issue 链接，标记为已提交'
        : '已回填 Issue 链接'),
  })
  next.records[index] = updated
  return { ledger: next, record: updated, changed: true, statusChanged: nextStatus !== previousStatus }
}

export function setStatusInLedger(ledger, id, status, now = new Date(), note) {
  if (!isValidFeedbackId(id)) throw makeError('反馈编号无效。')
  if (!STATUS_VALUES.has(status)) throw makeError('状态无效。')
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  if (index < 0) throw makeError('未找到对应的反馈记录。')
  const current = next.records[index]
  if (current.status === status) return { ledger: next, record: current, changed: false }
  const timestamp = timeValue(now)
  const customNote = typeof note === 'string' ? note.trim().slice(0, 200) : ''
  const updated = { ...current, status, updatedAt: timestamp }
  appendHistory(updated, {
    at: timestamp,
    kind: 'status',
    status,
    note: customNote || `手动更新状态为「${statusLabel(status)}」`,
  })
  next.records[index] = updated
  return { ledger: next, record: updated, changed: true }
}

export function prepareWebhookAttempt(ledger, input = {}, now = new Date()) {
  const fieldsCheck = validateFeedbackFields(input.fields)
  if (!fieldsCheck.ok) throw fieldValidationError(fieldsCheck.errors)
  const timestamp = timeValue(now)
  const id = input.id ? String(input.id) : createFeedbackId(Date.parse(timestamp), undefined)
  if (!isValidFeedbackId(id)) throw makeError('反馈编号格式无效。')
  const safeEnvironment = sanitizeEnvironment(input.environment)
  const fields = fieldsCheck.value
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  next.editorId = id

  if (index >= 0) {
    const current = next.records[index]
    if (current.webhook?.sentAt) throw makeError('该反馈已通过 Webhook 提交，不能重复发送。')
    const nextStatus = current.status === 'draft' ? 'ready' : current.status
    const updated = {
      ...current,
      ...fields,
      environment: safeEnvironment,
      status: nextStatus,
      updatedAt: timestamp,
      webhook: { sentAt: '' },
    }
    appendHistory(updated, {
      at: timestamp,
      kind: 'webhook-confirm',
      status: nextStatus,
      note: '已预览确认，准备通过 Webhook 提交',
    })
    next.records[index] = updated
    return { ledger: next, record: updated, created: false }
  }

  const record = {
    id,
    createdAt: timestamp,
    updatedAt: timestamp,
    ...fields,
    environment: safeEnvironment,
    status: 'ready',
    github: emptyGithub(),
    webhook: { sentAt: '' },
    history: [{ at: timestamp, kind: 'created', status: 'ready', note: '创建记录并确认通过 Webhook 提交' }],
  }
  next.records.push(record)
  return { ledger: next, record, created: true }
}

export async function sendWebhookOnce({ ledger, recordId, url, send, now = new Date() } = {}) {
  const urlCheck = validateWebhookUrl(url)
  if (!urlCheck.ok) throw makeError(urlCheck.error)
  if (!isValidFeedbackId(recordId)) throw makeError('反馈编号无效。')
  const existing = (ledger?.records || []).find(record => record.id === recordId)
  if (!existing) throw makeError('未找到对应的反馈记录。')
  if (existing.webhook?.sentAt) throw makeError('该反馈已通过 Webhook 提交，不能重复发送。')
  if (typeof send !== 'function') throw makeError('Webhook 提交通道不可用。')
  const payload = buildWebhookPayload({
    id: existing.id,
    createdAt: existing.createdAt,
    fields: fieldsFromRecord(existing),
    environment: existing.environment,
  })
  await send(urlCheck.value, payload, existing.id)
  const timestamp = timeValue(now)
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === recordId)
  if (index < 0) throw makeError('未找到对应的反馈记录。')
  const current = next.records[index]
  if (current.webhook?.sentAt) throw makeError('该反馈已通过 Webhook 提交，不能重复发送。')
  const nextStatus = current.status === 'draft' || current.status === 'ready' ? 'submitted' : current.status
  const updated = {
    ...current,
    status: nextStatus,
    updatedAt: timestamp,
    webhook: { sentAt: timestamp },
  }
  appendHistory(updated, {
    at: timestamp,
    kind: 'webhook-sent',
    status: nextStatus,
    note: '已通过 Webhook 提交',
  })
  next.records[index] = updated
  return { ledger: next, record: updated, payload, sentAt: timestamp }
}

export function markWebhookFailed(ledger, recordId, now = new Date()) {
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === recordId)
  if (index < 0) return { ledger: ledger, record: null, changed: false }
  const current = next.records[index]
  if (current.webhook?.sentAt) return { ledger, record: current, changed: false }
  const timestamp = timeValue(now)
  const updated = { ...current, updatedAt: timestamp }
  appendHistory(updated, {
    at: timestamp,
    kind: 'webhook-failed',
    status: updated.status,
    note: 'Webhook 提交失败，未自动重试',
  })
  next.records[index] = updated
  return { ledger: next, record: updated, changed: true }
}

export function removeRecordFromLedger(ledger, id) {
  const next = ensureLedgerShape(ledger)
  const index = next.records.findIndex(record => record.id === id)
  if (index < 0) return { ledger: next, removed: false }
  next.records.splice(index, 1)
  if (next.editorId === id) next.editorId = ''
  return { ledger: next, removed: true }
}

export function serializeLedger(ledger, exportedAt = new Date()) {
  const source = ensureLedgerShape(ledger)
  const records = []
  for (const record of source.records) {
    const check = sanitizeRecord(record)
    if (check.ok) records.push(check.value)
  }
  const targetCheck = validateGitHubTarget(source.settings.githubTarget)
  const githubTarget = targetCheck.ok ? targetCheck.value : { owner: '', repo: '' }
  return JSON.stringify({
    schemaVersion: SCHEMA_VERSION,
    exportedAt: timeValue(exportedAt),
    settings: { githubTarget },
    records,
  }, null, 2)
}

export function parseImport(text) {
  if (typeof text !== 'string' || !text.trim()) return { ok: false, error: '请先粘贴或选择 JSON 内容。' }
  if (text.length > 1000000) return { ok: false, error: 'JSON 内容超过 1 MB 限制。' }
  let data
  try {
    data = JSON.parse(text)
  } catch {
    return { ok: false, error: 'JSON 格式无效，请检查内容。' }
  }
  let recordsRaw
  let settingsRaw = null
  if (Array.isArray(data)) {
    recordsRaw = data
  } else if (data && typeof data === 'object') {
    if (data.schemaVersion != null && data.schemaVersion !== SCHEMA_VERSION) {
      return { ok: false, error: `仅支持 schemaVersion ${SCHEMA_VERSION} 的备份。` }
    }
    if (!Array.isArray(data.records)) return { ok: false, error: '导入内容缺少 records 数组。' }
    recordsRaw = data.records
    settingsRaw = data.settings
  } else {
    return { ok: false, error: '导入内容必须是 JSON 对象或记录数组。' }
  }
  if (recordsRaw.length > MAX_IMPORT_RECORDS) {
    return { ok: false, error: `记录数量超过限制（最多 ${MAX_IMPORT_RECORDS} 条）。` }
  }
  const records = []
  const ids = new Set()
  for (let i = 0; i < recordsRaw.length; i += 1) {
    const check = sanitizeRecord(recordsRaw[i])
    if (!check.ok) return { ok: false, error: `第 ${i + 1} 条记录无效：${check.error}` }
    if (ids.has(check.value.id)) return { ok: false, error: `导入内容包含重复编号：${check.value.id}` }
    ids.add(check.value.id)
    records.push(check.value)
  }
  let githubTarget = { owner: '', repo: '' }
  const rawTarget = settingsRaw && typeof settingsRaw === 'object' ? settingsRaw.githubTarget : null
  if (rawTarget != null) {
    const owner = typeof rawTarget.owner === 'string' ? rawTarget.owner.trim() : ''
    const repo = typeof rawTarget.repo === 'string' ? rawTarget.repo.trim() : ''
    if (owner || repo) {
      const targetCheck = validateGitHubTarget(owner, repo)
      if (!targetCheck.ok) return { ok: false, error: `GitHub 目标设置无效：${targetCheck.error}` }
      githubTarget = targetCheck.value
    }
  }
  return { ok: true, records, settings: { githubTarget } }
}

export function mergeImportedLedger(current, imported) {
  const next = ensureLedgerShape(current)
  const incomingTarget = normalizeTargetSetting(imported?.settings?.githubTarget)
  if (incomingTarget.owner && incomingTarget.repo) {
    next.settings.githubTarget = incomingTarget
  }
  const byId = new Map(next.records.map((record, index) => [record.id, index]))
  let added = 0
  let updated = 0
  let skipped = 0
  for (const item of imported?.records || []) {
    const check = sanitizeRecord(item)
    if (!check.ok) {
      skipped += 1
      continue
    }
    const record = check.value
    if (!byId.has(record.id)) {
      byId.set(record.id, next.records.length)
      next.records.push(record)
      added += 1
      continue
    }
    const index = byId.get(record.id)
    if (next.records[index].updatedAt < record.updatedAt) {
      next.records[index] = record
      updated += 1
    } else {
      skipped += 1
    }
  }
  return { ledger: next, added, updated, skipped }
}

export function recordFields(record) {
  return fieldsFromRecord(record)
}

export function redactedRecordFields(record) {
  return redactFeedbackFields(fieldsFromRecord(record))
}

export function feedbackTypes() {
  return FEEDBACK_TYPES.slice()
}
