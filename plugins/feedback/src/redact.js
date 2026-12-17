// Pure redaction helpers for previews, GitHub links and webhook payloads.

function maskUrl(raw) {
  let out = raw.replace(/\/\/[^/@\s]+@/, '//[凭据已脱敏]@')
  const queryAt = out.indexOf('?')
  const hashAt = out.indexOf('#')
  const cuts = [queryAt, hashAt].filter(index => index >= 0)
  if (!cuts.length) return out
  const cut = Math.min(...cuts)
  const tail = out.slice(cut)
  const hasQuery = tail.includes('?')
  const hasHash = tail.includes('#')
  out = out.slice(0, cut)
  if (hasQuery) out += '?[参数已脱敏]'
  if (hasHash) out += '#[片段已脱敏]'
  return out
}

function maskIpv4(match) {
  const parts = match.split('.').map(Number)
  return parts.length === 4 && parts.every(n => n >= 0 && n <= 255) ? '[已隐藏地址]' : match
}

const TOKEN_RE = /\b(?:sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{8,}|xox[baprs]-[A-Za-z0-9-]{8,}|AKIA[0-9A-Z]{12,}|AIza[0-9A-Za-z_-]{10,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})\b/g
const ASSIGNMENT_RE = /((?:password|passwd|pwd|passcode|secret|client[_-]?secret|token|access[_-]?token|refresh[_-]?token|api[_-]?key|apikey|authorization|auth|cookie|session(?:id)?|credential|private[_-]?key|密码|口令|令牌|密钥)["']?\s*[:=：]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s,;，；]+)/gi

export function redactText(value) {
  if (typeof value !== 'string' || !value) return ''
  let text = value
  text = text.replace(/\bhttps?:\/\/[^\s<>"'）)】\]]+/gi, maskUrl)
  text = text.replace(/-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)/g, '[已脱敏私钥]')
  text = text.replace(/((?:authorization|cookie|set-cookie)\s*:\s*)[^\r\n]+/gi, '$1[已脱敏]')
  text = text.replace(/\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}/gi, '$1 [已脱敏]')
  text = text.replace(ASSIGNMENT_RE, '$1[已脱敏]')
  text = text.replace(TOKEN_RE, '[已脱敏凭证]')
  text = text.replace(/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g, '[已隐藏邮箱]')
  text = text.replace(/(?<!\d)(?:\+?86[ -]?)?1[3-9]\d{9}(?!\d)/g, '[已隐藏电话]')
  text = text.replace(/(?<!\d)0\d{2,3}-\d{7,8}(?!\d)/g, '[已隐藏电话]')
  text = text.replace(/(?<!\d)\d{17}[\dXx](?!\d)/g, '[已隐藏证件]')
  text = text.replace(/(?:\b[A-Za-z]:[\\/]|\/(?:Users|home)\/|\\\\)[^\r\n"'<>|，。；]+/gi, '[已隐藏路径]')
  text = text.replace(/\b(?:\d{1,3}\.){3}\d{1,3}\b/g, maskIpv4)
  return text
}

export function redactFeedbackFields(fields = {}) {
  return {
    type: typeof fields.type === 'string' ? fields.type : '',
    title: redactText(fields.title),
    description: redactText(fields.description),
    steps: redactText(fields.steps),
    expected: redactText(fields.expected),
  }
}

export function redactionChanged(fields = {}) {
  return ['title', 'description', 'steps', 'expected'].some(key =>
    redactText(fields[key]) !== (typeof fields[key] === 'string' ? fields[key] : ''))
}
