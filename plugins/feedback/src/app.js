// Feedback plugin UI: one native form, compact recent records and recoverable saves.

import { h } from './dom.js'
import {
  browserEnvironment,
  environmentEntries,
  extractHostEnvironment,
  sanitizeEnvironment,
} from './environment.js'
import {
  DEFAULT_TARGET,
  FEEDBACK_TYPES,
  FIELD_LIMITS,
  buildGitHubIssueUrl,
  feedbackTypeLabel,
  sanitizeErrorMessage,
  validateFeedbackFields,
  validateIssueUrl,
} from './validation.js'
import {
  MAX_RECORDS,
  buildSnapshot,
  createRecord,
  normalizeState,
  trimState,
} from './model.js'

const FIELD_ORDER = ['type', 'title', 'description']
const timeFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
})

function formatTime(iso) {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? '' : timeFormatter.format(date)
}

export async function mountApp({ root, request, store, navigatorRef, legacyPreserved = false }) {
  if (!root) throw new Error('缺少 #app 挂载点。')
  const nav = navigatorRef || globalThis.navigator || {}
  let state = null
  let loaded = false
  let persistent = false
  let dom = null
  let saveRunning = false
  let dirty = false
  let waiters = []

  function showLoading() {
    root.replaceChildren(
      h('div', { class: 'fb-app' },
        h('div', { class: 'fb-shell' },
          h('p', { class: 'fb-loading', role: 'status', text: '正在读取草稿…' })
        )
      )
    )
  }

  function renderLoadError(error) {
    loaded = false
    const retry = h('button', {
      class: 'btn subtle',
      type: 'button',
      'data-focus-key': 'retry-load',
      text: '重试',
      on: { click: () => { showLoading(); void loadState() } },
    })
    root.replaceChildren(
      h('div', { class: 'fb-app' },
        h('div', { class: 'fb-shell' },
          h('div', { class: 'fb-load-error', role: 'alert' },
            h('p', { class: 'fb-load-error-text', text: `无法读取已保存的草稿：${sanitizeErrorMessage(error)}` }),
            retry
          )
        )
      )
    )
  }

  async function loadState() {
    try {
      const raw = await store.load()
      persistent = Boolean(store.persistent)
      state = normalizeState(raw)
      loaded = true
      renderApp()
      void collectEnvironment()
    } catch (error) {
      renderLoadError(error)
    }
  }

  function setStatus(kind, message) {
    if (!dom) return
    dom.status.dataset.state = kind
    dom.status.textContent = message
    dom.retrySave.hidden = kind !== 'error'
  }

  function updatePersistentHint() {
    if (!dom) return
    dom.storageHint.hidden = persistent
  }

  function setNotice(message) {
    if (!dom) return
    dom.notice.textContent = message || ''
    dom.notice.hidden = !message
  }

  function clearNotice() {
    setNotice('')
  }

  function queueAutosave() {
    if (!loaded) return
    scheduleSave().catch(() => {})
  }

  function scheduleSave() {
    if (!loaded) return Promise.reject(new Error('尚未完成加载。'))
    dirty = true
    const promise = new Promise((resolve, reject) => waiters.push({ resolve, reject }))
    if (!saveRunning) {
      setStatus('saving', '正在保存…')
      void drainSaves()
    }
    return promise
  }

  async function drainSaves() {
    saveRunning = true
    try {
      while (dirty) {
        dirty = false
        const batch = waiters
        waiters = []
        const snapshot = buildSnapshot(state)
        try {
          await store.save(snapshot)
          persistent = Boolean(store.persistent)
          updatePersistentHint()
          setStatus(persistent ? 'saved' : 'session', persistent ? '已保存' : '')
          for (const waiter of batch) waiter.resolve()
        } catch (error) {
          setStatus('error', `保存失败：${sanitizeErrorMessage(error)}。输入已保留。`)
          for (const waiter of batch) waiter.reject(error)
          for (const waiter of waiters) waiter.reject(error)
          waiters = []
          dirty = false
          break
        }
      }
    } finally {
      saveRunning = false
      if (dirty) void drainSaves()
    }
  }

  function clearFieldError(field) {
    const entry = dom.fields[field]
    if (!entry) return
    entry.error.hidden = true
    entry.error.textContent = ''
    entry.control.removeAttribute('aria-invalid')
  }

  function setFieldError(field, message) {
    const entry = dom.fields[field]
    if (!entry) return
    entry.error.textContent = message
    entry.error.hidden = false
    entry.control.setAttribute('aria-invalid', 'true')
  }

  function reportFieldErrors(errors) {
    for (const field of FIELD_ORDER) {
      if (errors[field]) setFieldError(field, errors[field])
      else clearFieldError(field)
    }
    const first = FIELD_ORDER.find(field => errors[field])
    if (first) dom.fields[first].control.focus()
  }

  function validateForm() {
    const check = validateFeedbackFields(state.draft)
    if (!check.ok) {
      reportFieldErrors(check.errors)
      return null
    }
    for (const field of FIELD_ORDER) clearFieldError(field)
    return check.value
  }

  function selectedEnvironment() {
    const selected = {}
    for (const entry of environmentEntries(state.environment)) {
      if (state.envChoices[entry.key] !== false) selected[entry.key] = entry.value
    }
    return sanitizeEnvironment(selected)
  }

  function buildOutput() {
    clearNotice()
    const fields = validateForm()
    if (!fields) return null
    try {
      const built = buildGitHubIssueUrl({ fields, environment: selectedEnvironment() }).value
      const changed = built.redacted.title !== fields.title || built.redacted.description !== fields.description
      dom.output.hidden = false
      dom.linkInput.value = built.url
      dom.markdown.value = built.markdown
      return { built, changed }
    } catch (error) {
      setNotice(sanitizeErrorMessage(error))
      return null
    }
  }

  async function copyText(text) {
    try {
      if (nav.clipboard && typeof nav.clipboard.writeText === 'function') {
        await nav.clipboard.writeText(text)
        return true
      }
    } catch {
      /* fall through to read-only selection */
    }
    return false
  }

  function generateLink() {
    const result = buildOutput()
    if (!result) return
    if (result.changed) setNotice('已生成预填 Issue 链接，敏感内容已自动脱敏。')
    else setNotice('已生成预填 Issue 链接。')
  }

  async function copyLink() {
    let value = dom.output.hidden ? '' : dom.linkInput.value
    if (!value) {
      const result = buildOutput()
      if (!result) return
      value = result.built.url
    }
    if (await copyText(value)) {
      setNotice('已复制预填 Issue 链接。')
    } else {
      dom.linkInput.focus()
      dom.linkInput.select()
      setNotice('自动复制不可用，已选中链接，请手动复制。')
    }
  }

  async function copyMarkdown() {
    const result = buildOutput()
    if (!result) return
    if (await copyText(result.built.markdown)) {
      setNotice(result.changed ? '已复制 Markdown，敏感内容已自动脱敏。' : '已复制 Markdown。')
    } else {
      dom.markdown.focus()
      dom.markdown.select()
      setNotice(
        (result.changed ? '敏感内容已自动脱敏。' : '') +
        '自动复制不可用，已选中文本框，请手动复制。'
      )
    }
  }

  function renderRecords() {
    if (!dom) return
    dom.recordList.replaceChildren()
    const records = state.records
    dom.recordsEmpty.hidden = records.length > 0
    dom.recordsCount.textContent = records.length ? `最近 ${records.length} 条` : ''
    for (const record of records) {
      const meta = [feedbackTypeLabel(record.type)]
      const when = formatTime(record.submittedAt)
      if (when) meta.push(when)
      dom.recordList.append(
        h('li', { class: 'fb-record' },
          h('div', { class: 'fb-record-head' },
            h('span', { class: 'fb-record-title', text: record.title }),
            h('span', { class: 'fb-record-badge', text: record.issueUrl ? '已回填链接' : '已提交' })
          ),
          h('p', { class: 'fb-record-meta', text: meta.join(' · ') }),
          record.issueUrl
            ? h('p', { class: 'fb-record-link', text: record.issueUrl })
            : null
        )
      )
    }
  }

  function renderEnvironment() {
    if (!dom) return
    const entries = environmentEntries(state.environment)
    dom.envSection.hidden = entries.length === 0
    dom.envList.replaceChildren()
    for (const entry of entries) {
      const checkbox = h('input', {
        type: 'checkbox',
        id: `fb-env-${entry.key}`,
        checked: state.envChoices[entry.key] !== false,
      })
      checkbox.addEventListener('change', () => {
        state.envChoices[entry.key] = checkbox.checked
        clearNotice()
        queueAutosave()
      })
      dom.envList.append(
        h('label', { class: 'fb-env-item', for: `fb-env-${entry.key}` },
          checkbox,
          h('span', { class: 'fb-env-label', text: entry.label }),
          h('span', { class: 'fb-env-value', text: entry.value })
        )
      )
    }
  }

  async function collectEnvironment() {
    let host = {}
    if (typeof window !== 'undefined' && window.parent !== window && typeof request === 'function') {
      try {
        host = extractHostEnvironment(await request('readScopedContext'))
      } catch {
        host = {}
      }
    }
    if (!loaded) return
    const browser = browserEnvironment(nav)
    state.environment = sanitizeEnvironment({ ...state.environment, ...browser, ...host })
    renderEnvironment()
  }

  async function addSubmission(record, message) {
    if (!loaded) return
    const previous = state.records
    state.records = [record, ...state.records]
    trimState(state)
    try {
      await scheduleSave()
      renderRecords()
      setNotice(message)
    } catch {
      state.records = previous
    }
  }

  function showIssueError(message) {
    dom.issueError.textContent = message
    dom.issueError.hidden = false
    dom.issueInput.setAttribute('aria-invalid', 'true')
  }

  function clearIssueError() {
    dom.issueError.textContent = ''
    dom.issueError.hidden = true
    dom.issueInput.removeAttribute('aria-invalid')
  }

  async function markSubmitted() {
    const fields = validateForm()
    if (!fields) return
    clearFieldError('type')
    try {
      const record = createRecord({ fields, environment: selectedEnvironment() })
      await addSubmission(record, '已标记为已提交，并写入最近记录。')
    } catch (error) {
      setNotice(sanitizeErrorMessage(error))
    }
  }

  async function saveIssueUrl() {
    const fields = validateForm()
    if (!fields) return
    const urlCheck = validateIssueUrl(dom.issueInput.value, DEFAULT_TARGET)
    if (!urlCheck.ok) {
      showIssueError(urlCheck.error)
      dom.issueInput.focus()
      return
    }
    clearIssueError()
    try {
      const record = createRecord({
        fields,
        environment: selectedEnvironment(),
        issueUrl: urlCheck.value.url,
      })
      await addSubmission(record, '已保存 Issue 链接到最近记录。')
      dom.issueInput.value = ''
    } catch (error) {
      setNotice(sanitizeErrorMessage(error))
    }
  }

  function renderApp() {
    const draft = state.draft
    const typeSelect = h('select', { id: 'fb-type', 'data-focus-key': 'field-type' },
      ...FEEDBACK_TYPES.map(item => h('option', { value: item.value, selected: item.value === draft.type, text: item.label }))
    )
    typeSelect.value = draft.type
    const titleInput = h('input', {
      id: 'fb-title',
      type: 'text',
      maxlength: String(FIELD_LIMITS.title),
      autocomplete: 'off',
      value: draft.title,
      'data-focus-key': 'field-title',
    })
    const descriptionInput = h('textarea', {
      id: 'fb-description',
      rows: '6',
      maxlength: String(FIELD_LIMITS.description),
      value: draft.description,
      'data-focus-key': 'field-description',
    })

    const errorFor = (field, id) => h('p', { class: 'fb-field-error', id, role: 'alert', hidden: true })
    const typeError = errorFor('type', 'fb-type-error')
    const titleError = errorFor('title', 'fb-title-error')
    const descriptionError = errorFor('description', 'fb-description-error')
    typeSelect.setAttribute('aria-describedby', 'fb-type-error')
    titleInput.setAttribute('aria-describedby', 'fb-title-error')
    descriptionInput.setAttribute('aria-describedby', 'fb-description-error')

    const fields = {
      type: { control: typeSelect, error: typeError },
      title: { control: titleInput, error: titleError },
      description: { control: descriptionInput, error: descriptionError },
    }

    const saveStatus = h('p', { class: 'fb-status', id: 'fb-save-status', role: 'status', 'aria-live': 'polite' })
    const retrySave = h('button', {
      class: 'btn ghost btn-sm',
      type: 'button',
      'data-focus-key': 'retry-save',
      text: '重试保存',
      hidden: true,
      on: { click: () => queueAutosave() },
    })
    const storageHint = h('p', {
      class: 'fb-hint',
      hidden: true,
      text: '关闭后草稿将丢失，请先复制 Markdown。',
    })
    const legacyHint = legacyPreserved
      ? h('p', {
          class: 'fb-hint',
          text: '检测到旧版独立页记录，已原样保留；新版使用独立草稿存储，不会覆盖旧数据。',
        })
      : null
    const notice = h('p', { class: 'fb-notice', id: 'fb-notice', role: 'status', hidden: true })

    const envList = h('div', { class: 'fb-env-list', id: 'fb-env-list' })
    const envSection = h('section', { class: 'fb-env', id: 'fb-env-section', 'aria-labelledby': 'fb-env-title' },
      h('div', { class: 'fb-section-head' },
        h('h2', { id: 'fb-env-title', class: 'fb-section-title', text: '环境摘要' }),
        h('span', { class: 'fb-section-note', text: '取消勾选即可移除' })
      ),
      envList
    )

    const generateButton = h('button', {
      class: 'btn primary',
      type: 'button',
      'data-focus-key': 'generate-link',
      text: '生成 Issue 链接',
      on: { click: () => generateLink() },
    })
    const copyMarkdownButton = h('button', {
      class: 'btn subtle',
      type: 'button',
      'data-focus-key': 'copy-markdown',
      text: '复制 Markdown',
      on: { click: () => { void copyMarkdown() } },
    })

    const form = h('form', { class: 'fb-form', id: 'fb-form', novalidate: true },
      h('div', { class: 'fb-row' },
        h('div', { class: 'field fb-field-type' },
          h('label', { for: 'fb-type', text: '类型' }),
          typeSelect,
          typeError
        ),
        h('div', { class: 'field fb-field-title' },
          h('label', { for: 'fb-title', text: '标题' }),
          titleInput,
          titleError
        )
      ),
      h('div', { class: 'field' },
        h('label', { for: 'fb-description', text: '描述' }),
        descriptionInput,
        descriptionError
      ),
      envSection,
      h('div', { class: 'fb-actions' }, generateButton, copyMarkdownButton)
    )
    form.addEventListener('submit', event => {
      event.preventDefault()
      generateLink()
    })

    const linkInput = h('input', {
      id: 'fb-github-link',
      type: 'text',
      readonly: true,
      'data-focus-key': 'github-link',
      spellcheck: 'false',
    })
    linkInput.addEventListener('focus', () => linkInput.select())
    linkInput.addEventListener('click', () => linkInput.select())
    const markdown = h('textarea', {
      id: 'fb-markdown',
      readonly: true,
      rows: '7',
      'data-focus-key': 'markdown-output',
    })
    markdown.addEventListener('focus', () => markdown.select())
    const copyLinkButton = h('button', {
      class: 'btn ghost btn-sm',
      type: 'button',
      'data-focus-key': 'copy-github-link',
      text: '复制链接',
      on: { click: () => { void copyLink() } },
    })
    const output = h('section', { class: 'fb-output', id: 'fb-output', hidden: true, 'aria-label': '生成的提交内容' },
      h('div', { class: 'field' },
        h('div', { class: 'fb-output-head' },
          h('label', { for: 'fb-github-link', text: '预填 Issue 链接' }),
          copyLinkButton
        ),
        linkInput
      ),
      h('div', { class: 'field' },
        h('label', { for: 'fb-markdown', text: 'Markdown' }),
        markdown
      ),
      h('p', { class: 'fb-section-note', text: `目标仓库：${DEFAULT_TARGET.owner}/${DEFAULT_TARGET.repo} · 仅生成或复制不会记为已提交` })
    )

    const issueInput = h('input', {
      id: 'fb-issue-url',
      class: 'fb-issue-input',
      type: 'text',
      autocomplete: 'off',
      placeholder: `https://github.com/${DEFAULT_TARGET.owner}/${DEFAULT_TARGET.repo}/issues/123`,
      'aria-label': 'Issue 链接',
      'data-focus-key': 'field-issue-url',
    })
    issueInput.addEventListener('input', clearIssueError)
    const issueError = h('p', { class: 'fb-field-error', id: 'fb-issue-error', role: 'alert', hidden: true })
    issueInput.setAttribute('aria-describedby', 'fb-issue-error')
    const submitSection = h('section', { class: 'fb-submit', 'aria-labelledby': 'fb-submit-title' },
      h('div', { class: 'fb-section-head' },
        h('h2', { id: 'fb-submit-title', class: 'fb-section-title', text: '提交留存' })
      ),
      h('p', { class: 'fb-section-note', text: '在浏览器中提交后，标记已提交或回填真实 Issue 链接。' }),
      h('div', { class: 'fb-submit-row' },
        h('button', {
          class: 'btn',
          type: 'button',
          'data-focus-key': 'mark-submitted',
          text: '标记已提交',
          on: { click: () => { void markSubmitted() } },
        }),
        h('div', { class: 'fb-issue-row' },
          issueInput,
          h('button', {
            class: 'btn subtle',
            type: 'button',
            'data-focus-key': 'backfill-issue',
            text: '保存链接',
            on: { click: () => { void saveIssueUrl() } },
          })
        )
      ),
      issueError
    )

    const recordList = h('ul', { class: 'fb-record-list', id: 'fb-record-list' })
    const recordsEmpty = h('p', { class: 'fb-empty', id: 'fb-records-empty', text: '暂无提交记录。' })
    const recordsCount = h('span', { class: 'fb-section-note' })
    const recordsSection = h('section', { class: 'fb-records', 'aria-labelledby': 'fb-records-title' },
      h('div', { class: 'fb-section-head' },
        h('h2', { id: 'fb-records-title', class: 'fb-section-title', text: '最近提交' }),
        recordsCount
      ),
      recordList,
      recordsEmpty
    )

    const app = h('div', { class: 'fb-app' },
      h('main', { class: 'fb-shell' },
        h('div', { class: 'fb-bar' }, saveStatus, retrySave),
        storageHint,
        legacyHint,
        notice,
        form,
        output,
        submitSection,
        recordsSection
      )
    )
    root.replaceChildren(app)
    dom = {
      status: saveStatus,
      retrySave,
      storageHint,
      notice,
      fields,
      envSection,
      envList,
      output,
      linkInput,
      markdown,
      issueInput,
      issueError,
      recordList,
      recordsEmpty,
      recordsCount,
    }

    for (const field of FIELD_ORDER) {
      const control = fields[field].control
      const eventName = control.tagName === 'SELECT' ? 'change' : 'input'
      control.addEventListener(eventName, () => {
        state.draft[field] = control.value
        clearFieldError(field)
        clearNotice()
        queueAutosave()
      })
    }

    updatePersistentHint()
    if (persistent) setStatus('idle', '草稿自动保存')
    else setStatus('session', '')
    renderEnvironment()
    renderRecords()
  }

  showLoading()
  await loadState()
}
