// Compact persisted state: one draft, environment choices and recent submissions.

import { redactFeedbackFields } from './redact.js'
import { sanitizeEnvironment } from './environment.js'
import {
  DEFAULT_TARGET,
  FIELD_LIMITS,
  FEEDBACK_TYPES,
  validateFeedbackFields,
  validateIssueUrl,
} from './validation.js'

export const SCHEMA_VERSION = 2
export const MAX_RECORDS = 8
export const MAX_STATE_BYTES = 110 * 1024

const TYPE_VALUES = new Set(FEEDBACK_TYPES.map(item => item.value))
const encoder = new TextEncoder()

function isObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function createId(now = Date.now()) {
  const bytes = new Uint8Array(4)
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes)
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return `fb-${Math.max(0, Math.floor(now)).toString(36)}-${hex}`
}

function normalizeDraft(raw) {
  const source = isObject(raw) ? raw : {}
  return {
    type: TYPE_VALUES.has(source.type) ? source.type : 'bug',
    title: typeof source.title === 'string' ? source.title.slice(0, FIELD_LIMITS.title) : '',
    description: typeof source.description === 'string'
      ? source.description.slice(0, FIELD_LIMITS.description)
      : '',
  }
}

function normalizeChoices(raw) {
  if (!isObject(raw)) return {}
  const result = {}
  for (const [key, value] of Object.entries(raw)) {
    if (typeof value === 'boolean') result[key] = value
  }
  return result
}

function normalizeRecord(raw) {
  if (!isObject(raw)) return null
  const title = typeof raw.title === 'string' ? raw.title.slice(0, FIELD_LIMITS.title).trim() : ''
  const description = typeof raw.description === 'string'
    ? raw.description.slice(0, FIELD_LIMITS.description).trim()
    : ''
  if (!title || !description) return null
  const issueCheck = typeof raw.issueUrl === 'string' && raw.issueUrl
    ? validateIssueUrl(raw.issueUrl, DEFAULT_TARGET)
    : null
  return {
    id: typeof raw.id === 'string' && raw.id ? raw.id.slice(0, 80) : '',
    type: TYPE_VALUES.has(raw.type) ? raw.type : 'other',
    title,
    description,
    environment: sanitizeEnvironment(raw.environment),
    submittedAt: typeof raw.submittedAt === 'string' ? raw.submittedAt.slice(0, 40) : '',
    issueUrl: issueCheck?.ok ? issueCheck.value.url : '',
  }
}

export function createEmptyState() {
  return {
    draft: { type: 'bug', title: '', description: '' },
    environment: {},
    envChoices: {},
    records: [],
  }
}

export function normalizeState(raw) {
  if (raw == null) return createEmptyState()
  if (!isObject(raw)) throw new Error('已保存的反馈数据格式无法识别，已原样保留。')
  if (raw.schemaVersion !== SCHEMA_VERSION) {
    throw new Error('已保存的反馈数据版本不受支持，已原样保留。')
  }
  const records = []
  if (Array.isArray(raw.records)) {
    for (const item of raw.records) {
      const record = normalizeRecord(item)
      if (!record) continue
      if (!record.id) record.id = createId()
      records.push(record)
    }
  }
  const state = {
    draft: normalizeDraft(raw.draft),
    environment: sanitizeEnvironment(raw.environment),
    envChoices: normalizeChoices(raw.envChoices),
    records,
  }
  return trimState(state)
}

function cloneRecord(record) {
  return {
    id: record.id,
    type: record.type,
    title: record.title,
    description: record.description,
    environment: sanitizeEnvironment(record.environment),
    submittedAt: record.submittedAt,
    issueUrl: record.issueUrl,
  }
}

export function buildSnapshot(state) {
  return {
    schemaVersion: SCHEMA_VERSION,
    draft: normalizeDraft(state.draft),
    environment: sanitizeEnvironment(state.environment),
    envChoices: normalizeChoices(state.envChoices),
    records: (Array.isArray(state.records) ? state.records : []).map(cloneRecord),
  }
}

export function stateBytes(state) {
  return encoder.encode(JSON.stringify(buildSnapshot(state))).byteLength
}

export function trimState(state) {
  if (!Array.isArray(state.records)) state.records = []
  state.records = state.records.slice(0, MAX_RECORDS)
  while (state.records.length && stateBytes(state) > MAX_STATE_BYTES) {
    state.records = state.records.slice(0, -1)
  }
  return state
}

export function createRecord({ fields, environment, issueUrl = '', now = new Date() }) {
  const check = validateFeedbackFields(fields)
  if (!check.ok) {
    const error = new Error(Object.values(check.errors)[0])
    error.fieldErrors = check.errors
    throw error
  }
  let canonicalUrl = ''
  if (issueUrl) {
    const urlCheck = validateIssueUrl(issueUrl, DEFAULT_TARGET)
    if (!urlCheck.ok) throw new Error(urlCheck.error)
    canonicalUrl = urlCheck.value.url
  }
  const redacted = redactFeedbackFields(check.value)
  const date = now instanceof Date && !Number.isNaN(now.getTime()) ? now : new Date()
  return {
    id: createId(date.getTime()),
    type: redacted.type,
    title: redacted.title,
    description: redacted.description,
    environment: sanitizeEnvironment(environment),
    submittedAt: date.toISOString(),
    issueUrl: canonicalUrl,
  }
}
