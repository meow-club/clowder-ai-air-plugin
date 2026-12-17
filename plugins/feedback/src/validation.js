// Pure validation and builders for feedback, GitHub targets and HTTPS webhooks.

import { redactFeedbackFields, redactText } from './redact.js'
import { environmentEntries, sanitizeEnvironment } from './environment.js'

export const FEEDBACK_TYPES = [
  { value: 'bug', label: '功能异常' },
  { value: 'suggestion', label: '体验建议' },
  { value: 'performance', label: '性能问题' },
  { value: 'ui', label: '界面显示' },
  { value: 'other', label: '其他' },
]

export const FIELD_LIMITS = {
  title: 120,
  description: 5000,
  steps: 5000,
  expected: 3000,
}

const TYPE_LABELS = new Map(FEEDBACK_TYPES.map(item => [item.value, item.label]))
const OWNER_RE = /^[A-Za-z0-9](?:[A-Za-z0-9]|-(?=[A-Za-z0-9])){0,38}$/
const REPO_RE = /^[A-Za-z0-9._-]{1,100}$/
const BLOCKED_HOST_SUFFIXES = [
  '.local', '.localhost', '.internal', '.lan', '.home', '.home.arpa', '.arpa',
  '.localdomain', '.intranet', '.corp', '.private',
  '.nip.io', '.sslip.io', '.xip.io', '.localtest.me', '.lvh.me', '.vcap.me',
]

export function feedbackTypeLabel(type) {
  return TYPE_LABELS.get(type) || '其他'
}

function normalizeText(raw) {
  if (typeof raw !== 'string') return ''
  return raw.replace(/\r\n?/g, '\n').replace(/\u0000/g, '').trim()
}

export function validateFeedbackFields(fields) {
  const source = fields && typeof fields === 'object' && !Array.isArray(fields) ? fields : {}
  const errors = {}
  const type = typeof source.type === 'string' ? source.type.trim() : ''
  if (!TYPE_LABELS.has(type)) errors.type = '请选择有效的问题类型。'
  const title = normalizeText(source.title)
  const description = normalizeText(source.description)
  const steps = normalizeText(source.steps)
  const expected = normalizeText(source.expected)
  if (!title) errors.title = '请填写标题。'
  else if (title.length > FIELD_LIMITS.title) errors.title = `标题不能超过 ${FIELD_LIMITS.title} 个字符。`
  if (!description) errors.description = '请填写问题描述。'
  else if (description.length > FIELD_LIMITS.description) errors.description = `问题描述不能超过 ${FIELD_LIMITS.description} 个字符。`
  if (steps.length > FIELD_LIMITS.steps) errors.steps = `复现步骤不能超过 ${FIELD_LIMITS.steps} 个字符。`
  if (expected.length > FIELD_LIMITS.expected) errors.expected = `期望结果不能超过 ${FIELD_LIMITS.expected} 个字符。`
  return {
    ok: Object.keys(errors).length === 0,
    errors,
    value: { type, title, description, steps, expected },
  }
}

export function validateGitHubTarget(input, repoArg) {
  const isObject = input && typeof input === 'object' && !Array.isArray(input)
  const ownerRaw = isObject ? input.owner : input
  const repoRaw = isObject ? input.repo : repoArg
  const owner = typeof ownerRaw === 'string' ? ownerRaw.trim() : ''
  const repo = typeof repoRaw === 'string' ? repoRaw.trim() : ''
  if (!owner) return { ok: false, field: 'owner', error: '请填写 GitHub 仓库所有者（owner）。' }
  if (!repo) return { ok: false, field: 'repo', error: '请填写 GitHub 仓库名（repo）。' }
  if (!OWNER_RE.test(owner)) {
    return { ok: false, field: 'owner', error: 'owner 只能包含字母、数字和单个连字符，不能以连字符开头或结尾，最多 39 个字符。' }
  }
  if (!REPO_RE.test(repo) || repo === '.' || repo === '..') {
    return { ok: false, field: 'repo', error: 'repo 只能包含字母、数字、点、下划线和连字符（最多 100 个字符），且不能是 . 或 ..。' }
  }
  return { ok: true, value: { owner, repo } }
}

function buildIssueBody(redacted, environment, id) {
  const lines = []
  const addSection = (heading, content) => {
    lines.push(`### ${heading}`, '', content, '')
  }
  addSection('问题描述', redacted.description)
  if (redacted.steps) addSection('复现步骤', redacted.steps)
  if (redacted.expected) addSection('期望结果', redacted.expected)
  const entries = environmentEntries(environment)
  if (entries.length) {
    lines.push('### 环境摘要', '')
    for (const entry of entries) lines.push(`- ${entry.label}：${entry.value}`)
    lines.push('')
  }
  if (id) lines.push('---', `反馈编号：${id}`)
  return lines.join('\n').trimEnd()
}

export function buildGitHubIssueUrl({ target, fields, environment, id }) {
  const targetCheck = validateGitHubTarget(target)
  if (!targetCheck.ok) throw new Error(targetCheck.error)
  const fieldsCheck = validateFeedbackFields(fields)
  if (!fieldsCheck.ok) throw new Error(Object.values(fieldsCheck.errors)[0])
  const redacted = redactFeedbackFields(fieldsCheck.value)
  const safeEnvironment = sanitizeEnvironment(environment)
  const title = `[${feedbackTypeLabel(redacted.type)}] ${redacted.title}`.trim()
  const body = buildIssueBody(redacted, safeEnvironment, id)
  const { owner, repo } = targetCheck.value
  const url = `https://github.com/${owner}/${repo}/issues/new?title=${encodeURIComponent(title)}&body=${encodeURIComponent(body)}`
  return { ok: true, value: { url, title, body, redacted, environment: safeEnvironment, target: { owner, repo } } }
}

export function buildWebhookPayload({ id, createdAt, fields, environment }) {
  const fieldsCheck = validateFeedbackFields(fields)
  if (!fieldsCheck.ok) throw new Error(Object.values(fieldsCheck.errors)[0])
  const redacted = redactFeedbackFields(fieldsCheck.value)
  return {
    schema: 'clowder-feedback/v1',
    id,
    createdAt,
    type: redacted.type,
    title: redacted.title,
    description: redacted.description,
    steps: redacted.steps,
    expected: redacted.expected,
    environment: sanitizeEnvironment(environment),
  }
}

export function validateIssueUrl(raw, target) {
  const text = typeof raw === 'string' ? raw.trim() : ''
  if (!text) return { ok: false, error: '请填写 Issue 链接。' }
  if (text.length > 500) return { ok: false, error: 'Issue 链接过长。' }
  if (/[\s\\<>"'`]/.test(text)) return { ok: false, error: 'Issue 链接格式无效。' }
  if (/^https?:\/\/[^/?#]*:\d/i.test(text)) return { ok: false, error: 'Issue 链接不能包含端口。' }
  if (text.includes('?') || text.includes('#')) return { ok: false, error: 'Issue 链接不能包含查询参数或片段。' }
  let parsed
  try {
    parsed = new URL(text)
  } catch {
    return { ok: false, error: 'Issue 链接格式无效。' }
  }
  if (parsed.protocol !== 'https:') return { ok: false, error: '请使用 https://github.com 的 Issue 链接。' }
  if (parsed.hostname.toLowerCase() !== 'github.com') return { ok: false, error: 'Issue 链接必须指向 github.com。' }
  if (parsed.username || parsed.password || parsed.port || parsed.search || parsed.hash) {
    return { ok: false, error: 'Issue 链接不能包含凭据、端口、查询参数或片段。' }
  }
  const segments = parsed.pathname.split('/').filter(Boolean)
  if (segments.length !== 4 || segments[2] !== 'issues') {
    return { ok: false, error: '请输入形如 https://github.com/owner/repo/issues/123 的 Issue 链接。' }
  }
  let decoded
  try {
    decoded = segments.map(segment => decodeURIComponent(segment))
  } catch {
    return { ok: false, error: 'Issue 链接格式无效。' }
  }
  const [owner, repo, , number] = decoded
  const targetCheck = validateGitHubTarget(owner, repo)
  if (!targetCheck.ok) return { ok: false, error: 'Issue 链接中的 owner/repo 无效。' }
  if (!/^[1-9]\d{0,9}$/.test(number)) return { ok: false, error: 'Issue 编号无效。' }

  let finalOwner = targetCheck.value.owner
  let finalRepo = targetCheck.value.repo
  if (target != null) {
    const required = validateGitHubTarget(target)
    if (!required.ok) return { ok: false, error: required.error }
    if (required.value.owner.toLowerCase() !== finalOwner.toLowerCase() ||
        required.value.repo.toLowerCase() !== finalRepo.toLowerCase()) {
      return { ok: false, error: '回填的 Issue 链接与当前目标 owner/repo 不一致。' }
    }
    finalOwner = required.value.owner
    finalRepo = required.value.repo
  }
  return {
    ok: true,
    value: {
      url: `https://github.com/${finalOwner}/${finalRepo}/issues/${number}`,
      owner: finalOwner,
      repo: finalRepo,
      number: Number(number),
    },
  }
}

export function validateWebhookUrl(raw) {
  const text = typeof raw === 'string' ? raw.trim() : ''
  if (!text) return { ok: false, error: '请先配置 HTTPS Webhook 地址。' }
  if (text.length > 2048) return { ok: false, error: 'Webhook 地址过长。' }
  if (/[\s\\\u0000-\u001f\u007f]/.test(text)) return { ok: false, error: 'Webhook 地址不能包含空白或反斜杠。' }
  if (!/^https:\/\//i.test(text)) return { ok: false, error: 'Webhook 地址必须以 https:// 开头。' }
  if (text.includes('?') || text.includes('#')) {
    return { ok: false, error: 'Webhook 地址不能包含查询参数或片段。' }
  }
  const authority = text.replace(/^https:\/\//i, '').split('/')[0]
  if (!authority) return { ok: false, error: 'Webhook 地址缺少域名。' }
  if (authority.includes('@')) return { ok: false, error: 'Webhook 地址不能包含凭据。' }
  if (authority.includes(':') || authority.startsWith('[')) return { ok: false, error: 'Webhook 地址不能使用 IP 或自定义端口。' }
  let parsed
  try {
    parsed = new URL(text)
  } catch {
    return { ok: false, error: 'Webhook 地址格式无效。' }
  }
  if (parsed.protocol !== 'https:') return { ok: false, error: 'Webhook 地址必须以 https:// 开头。' }
  if (parsed.username || parsed.password || parsed.port || parsed.search || parsed.hash) {
    return { ok: false, error: 'Webhook 地址不能包含凭据、端口、查询参数或片段。' }
  }
  const host = parsed.hostname.toLowerCase()
  if (!host || host.endsWith('.')) return { ok: false, error: 'Webhook 地址域名无效。' }
  if (host.includes(':') || host.startsWith('[')) return { ok: false, error: 'Webhook 地址不能使用 IP。' }
  if (/^\d{1,3}(?:\.\d{1,3}){3}$/.test(host)) return { ok: false, error: 'Webhook 地址不能使用 IP。' }
  if (host === 'localhost' || host.endsWith('.localhost')) {
    return { ok: false, error: 'Webhook 地址不能指向本机。' }
  }
  if (BLOCKED_HOST_SUFFIXES.some(suffix => host.endsWith(suffix))) {
    return { ok: false, error: 'Webhook 地址不能指向本机、内网或保留域名。' }
  }
  if (!host.includes('.')) return { ok: false, error: '请使用公网域名，不能使用单个主机名。' }
  const labels = host.split('.')
  if (labels.some(label => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) {
    return { ok: false, error: 'Webhook 地址域名格式无效。' }
  }
  const tld = labels[labels.length - 1]
  if (!/^(?:[a-z]{2,63}|xn--[a-z0-9-]{2,59})$/.test(tld)) {
    return { ok: false, error: 'Webhook 地址必须使用公网域名，不能使用 IP。' }
  }
  return { ok: true, value: text, host }
}

export function sanitizeErrorMessage(error, secrets = []) {
  let text = error instanceof Error ? error.message : String(error ?? '')
  for (const secret of secrets) {
    if (typeof secret !== 'string' || secret.length < 8) continue
    text = text.split(secret).join('[已隐藏地址]')
  }
  return redactText(text).trim().slice(0, 240) || '操作失败，请重试。'
}
