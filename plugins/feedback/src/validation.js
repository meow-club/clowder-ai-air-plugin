// Pure validation and builders for feedback and GitHub Issue links.

import { redactFeedbackFields, redactText } from './redact.js'
import { environmentEntries, sanitizeEnvironment } from './environment.js'

export const DEFAULT_TARGET = { owner: 'meow-club', repo: 'clowder-ai-air' }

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
}

const TYPE_LABELS = new Map(FEEDBACK_TYPES.map(item => [item.value, item.label]))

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
  if (!title) errors.title = '请填写标题。'
  else if (title.length > FIELD_LIMITS.title) errors.title = `标题不能超过 ${FIELD_LIMITS.title} 个字符。`
  if (!description) errors.description = '请填写问题描述。'
  else if (description.length > FIELD_LIMITS.description) errors.description = `问题描述不能超过 ${FIELD_LIMITS.description} 个字符。`
  return {
    ok: Object.keys(errors).length === 0,
    errors,
    value: { type, title, description },
  }
}

export function validateIssueUrl(raw, target = DEFAULT_TARGET) {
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
    return { ok: false, error: '请输入形如 https://github.com/meow-club/clowder-ai-air/issues/123 的 Issue 链接。' }
  }
  let decoded
  try {
    decoded = segments.map(segment => decodeURIComponent(segment))
  } catch {
    return { ok: false, error: 'Issue 链接格式无效。' }
  }
  const [owner, repo, , number] = decoded
  if (owner.toLowerCase() !== target.owner.toLowerCase() || repo.toLowerCase() !== target.repo.toLowerCase()) {
    return { ok: false, error: `Issue 链接必须属于 ${target.owner}/${target.repo}。` }
  }
  if (!/^[1-9]\d{0,9}$/.test(number)) return { ok: false, error: 'Issue 编号无效。' }
  return {
    ok: true,
    value: {
      url: `https://github.com/${target.owner}/${target.repo}/issues/${number}`,
      owner: target.owner,
      repo: target.repo,
      number: Number(number),
    },
  }
}

function buildIssueBody(redacted, environment) {
  const lines = ['### 问题描述', '', redacted.description]
  const entries = environmentEntries(environment)
  if (entries.length) {
    lines.push('', '### 环境摘要', '')
    for (const entry of entries) lines.push(`- ${entry.label}：${entry.value}`)
  }
  return lines.join('\n').trimEnd()
}

export function buildGitHubIssueUrl({ fields, environment, target = DEFAULT_TARGET }) {
  const fieldsCheck = validateFeedbackFields(fields)
  if (!fieldsCheck.ok) throw new Error(Object.values(fieldsCheck.errors)[0])
  const redacted = redactFeedbackFields(fieldsCheck.value)
  const safeEnvironment = sanitizeEnvironment(environment)
  const title = `[${feedbackTypeLabel(redacted.type)}] ${redacted.title}`.trim()
  const body = buildIssueBody(redacted, safeEnvironment)
  const markdown = `# ${title}\n\n${body}`
  const { owner, repo } = target
  const url = `https://github.com/${owner}/${repo}/issues/new?title=${encodeURIComponent(title)}&body=${encodeURIComponent(body)}`
  return {
    ok: true,
    value: {
      url,
      title,
      body,
      markdown,
      redacted,
      environment: safeEnvironment,
      target: { owner, repo },
    },
  }
}

export function sanitizeErrorMessage(error, secrets = []) {
  let text = error instanceof Error ? error.message : String(error ?? '')
  for (const secret of secrets) {
    if (typeof secret !== 'string' || secret.length < 8) continue
    text = text.split(secret).join('[已隐藏地址]')
  }
  text = redactText(text).trim().slice(0, 240)
  return text || '操作失败，请重试。'
}
