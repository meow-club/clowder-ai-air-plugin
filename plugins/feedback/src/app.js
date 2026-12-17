// Feedback plugin UI: native DOM, token-based styles, explicit previews and recoverable states.

import { h } from './dom.js'
import { downloadBackup } from '../../../scripts/tier1/storage.js'
import { redactFeedbackFields, redactionChanged } from './redact.js'
import {
  collectEnvironment,
  environmentEntries,
  extractHostEnvironment,
  removeEnvironmentField,
  sanitizeEnvironment,
} from './environment.js'
import {
  FEEDBACK_TYPES,
  FIELD_LIMITS,
  feedbackTypeLabel,
  sanitizeErrorMessage,
  validateFeedbackFields,
  validateGitHubTarget,
  validateWebhookUrl,
} from './validation.js'
import {
  STATUSES,
  backfillIssueUrlInLedger,
  createEmptyLedger,
  createFeedbackId,
  generateGitHubLinkInLedger,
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
} from './ledger.js'

const IMPORT_MAX_BYTES = 1024 * 1024
const FIELD_ORDER = ['title', 'type', 'description', 'steps', 'expected']

let rootEl = null
let deps = null
let state = null
let timeFormatter = null

function emptyForm() {
  return {
    id: '',
    type: 'bug',
    title: '',
    description: '',
    steps: '',
    expected: '',
    environment: {},
  }
}

function formFromRecord(record) {
  if (!record) return emptyForm()
  return {
    id: record.id,
    type: record.type,
    title: record.title,
    description: record.description,
    steps: record.steps || '',
    expected: record.expected || '',
    environment: sanitizeEnvironment(record.environment),
  }
}

function initialState(ledger) {
  const restored = ledger.editorId ? ledger.records.find(record => record.id === ledger.editorId) : null
  const issueInputs = {}
  if (restored) issueInputs[restored.id] = restored.github?.issueUrl || ''
  return {
    ledger,
    persistent: Boolean(deps.persistent),
    loadError: '',
    tab: 'new',
    dataPanel: null,
    exportedAt: '',
    importText: '',
    notice: null,
    form: formFromRecord(restored),
    target: {
      owner: ledger.settings.githubTarget?.owner || '',
      repo: ledger.settings.githubTarget?.repo || '',
    },
    webhookUrl: '',
    webhookOpen: false,
    collecting: false,
    envMessage: null,
    fieldErrors: {},
    targetError: '',
    targetErrorField: '',
    webhookError: '',
    preview: null,
    previewBusy: false,
    issueInputs,
    issueErrors: {},
    expanded: {},
    confirmDeleteId: '',
    focusTarget: '',
    selectTargetKey: '',
    saving: false,
  }
}

function nowIso() {
  return new Date().toISOString()
}

function formatTime(iso) {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  if (!timeFormatter) {
    timeFormatter = new Intl.DateTimeFormat('zh-CN', {
      year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', hour12: false,
    })
  }
  return timeFormatter.format(date)
}

function getRecord(id) {
  return state.ledger.records.find(record => record.id === id) || null
}

function getCurrentLedgerRecord() {
  return state.form.id ? getRecord(state.form.id) : null
}

function ensureFormId() {
  if (!state.form.id) state.form.id = createFeedbackId(Date.now(), undefined)
  return state.form.id
}

export async function mountApp(options) {
  rootEl = options.root
  if (!rootEl) throw new Error('缺少 #app 挂载点。')
  deps = {
    request: options.request,
    sendWebhook: options.sendWebhook,
    load: options.load,
    save: options.save,
    persistent: options.persistent,
    navigatorRef: options.navigatorRef || globalThis.navigator,
  }
  rootEl.replaceChildren(h('div', { class: 'fb-app' },
    h('div', { class: 'fb-shell' },
      h('p', { class: 'fb-loading', role: 'status', text: '正在读取本地记录…' })
    )
  ))
  try {
    const loaded = await deps.load()
    state = initialState(normalizeStoredLedger(loaded))
  } catch (error) {
    state = initialState(createEmptyLedger())
    state.loadError = error instanceof Error ? error.message : String(error)
  }
  render()
}

function render() {
  if (!state) return
  const active = document.activeElement
  const previousFocus = active && typeof active.getAttribute === 'function'
    ? active.getAttribute('data-focus-key') || ''
    : ''
  const selection = active && typeof active.selectionStart === 'number'
    ? { start: active.selectionStart, end: active.selectionEnd }
    : null
  const app = h('div', { class: 'fb-app' },
    h('div', { class: 'fb-shell' },
      window.parent === window ? renderHeader() : null,
      renderLoadError(),
      renderToolbar(),
      renderStorageWarning(),
      renderDataPanel(),
      renderNotice(),
      renderNewPanel(),
      renderHistoryPanel()
    )
  )
  rootEl.replaceChildren(app)
  const wantedKey = state.focusTarget || previousFocus
  state.focusTarget = ''
  const selectKey = state.selectTargetKey
  state.selectTargetKey = ''
  if (wantedKey) {
    const target = Array.from(rootEl.querySelectorAll('[data-focus-key]'))
      .find(el => el.getAttribute('data-focus-key') === wantedKey)
    if (target && !target.disabled) {
      try { target.focus({ preventScroll: false }) } catch { target.focus() }
      if (selectKey === wantedKey && typeof target.select === 'function') {
        try { target.select() } catch { /* selection unavailable */ }
      } else if (selection && wantedKey === previousFocus && typeof target.setSelectionRange === 'function') {
        try { target.setSelectionRange(selection.start, selection.end) } catch { /* selection unavailable */ }
      }
    }
  }
}

function renderHeader() {
  return h('header', { class: 'fb-header' },
    h('div', { class: 'fb-header-copy' },
      h('h1', { class: 'fb-title', text: '问题反馈' })
    )
  )
}

function renderStorageWarning() {
  if (state.persistent) return null
  return h('div', { class: 'fb-warning', role: 'status' },
    h('p', { class: 'fb-warning-text', text: '记录仅在本次打开期间暂存。关闭前请导出 JSON 备份。' })
  )
}

function renderLoadError() {
  if (!state.loadError) return null
  return h('div', { class: 'fb-load-error', role: 'alert' },
    h('p', { class: 'fb-load-error-text', text: `无法读取本地记录：${sanitizeErrorMessage(state.loadError)}` }),
    h('button', {
      class: 'btn subtle', type: 'button', 'data-focus-key': 'retry-load',
      on: { click: () => { void retryLoad() } },
    }, '重试读取')
  )
}

function tabButton(value, label, count) {
  const selected = state.tab === value
  const props = {
    class: `fb-tab${selected ? ' is-active' : ''}`,
    type: 'button',
    role: 'tab',
    id: `fb-tab-${value}`,
    'aria-selected': selected ? 'true' : 'false',
    'aria-controls': `fb-panel-${value}`,
    tabindex: selected ? '0' : '-1',
    'data-focus-key': `tab-${value}`,
    on: {
      click: () => selectTab(value),
      keydown: event => onTabKeydown(event, value),
    },
  }
  if (count == null) props['aria-label'] = label
  else props['aria-label'] = `${label} ${count} 条`
  return h('button', props,
    label,
    count == null ? null : h('span', { class: 'fb-tab-count', text: String(count), 'aria-hidden': 'true' })
  )
}

function renderToolbar() {
  return h('div', { class: 'fb-toolbar' },
    h('div', { class: 'fb-tabs', role: 'tablist', 'aria-label': '问题反馈视图' },
      tabButton('new', '新反馈', null),
      tabButton('history', '历史记录', state.ledger.records.length)
    ),
    h('div', { class: 'fb-data-actions' },
      h('button', {
        class: 'btn ghost', type: 'button',
        'aria-expanded': state.dataPanel === 'export' ? 'true' : 'false',
        'aria-controls': state.dataPanel === 'export' ? 'fb-data-export' : null,
        'data-focus-key': 'open-export',
        on: { click: () => toggleDataPanel('export') },
      }, '导出 JSON'),
      h('button', {
        class: 'btn ghost', type: 'button',
        'aria-expanded': state.dataPanel === 'import' ? 'true' : 'false',
        'aria-controls': state.dataPanel === 'import' ? 'fb-data-import' : null,
        'data-focus-key': 'open-import',
        on: { click: () => toggleDataPanel('import') },
      }, '导入 JSON')
    )
  )
}

function renderNotice() {
  if (!state.notice) return null
  const kind = state.notice.kind === 'error' ? 'error' : state.notice.kind === 'success' ? 'success' : 'info'
  return h('div', {
    class: `fb-notice is-${kind}`,
    role: kind === 'error' ? 'alert' : 'status',
    text: state.notice.text,
  })
}

function toggleDataPanel(kind) {
  if (state.dataPanel === kind) {
    state.dataPanel = null
    state.focusTarget = `open-${kind}`
    render()
    return
  }
  if (kind === 'export') openExport()
  else openImport()
}

function openExport() {
  state.dataPanel = 'export'
  state.exportedAt = nowIso()
  state.notice = null
  state.focusTarget = 'export-text'
  render()
}

function openImport() {
  state.dataPanel = 'import'
  state.notice = null
  state.focusTarget = 'import-text'
  render()
}

function closeDataPanel(kind) {
  state.dataPanel = null
  state.focusTarget = `open-${kind}`
  render()
}

function renderDataPanel() {
  if (!state.dataPanel) return null
  return state.dataPanel === 'export' ? renderExportPanel() : renderImportPanel()
}

function renderExportPanel() {
  const text = serializeLedger(state.ledger, state.exportedAt || nowIso())
  const area = h('textarea', {
    class: 'fb-code-area fb-export-area',
    id: 'fb-export-json',
    readOnly: true,
    rows: 8,
    spellcheck: 'false',
    'aria-label': '导出的 JSON 数据',
    'data-focus-key': 'export-text',
    value: text,
  })
  return h('section', {
    class: 'fb-data-panel', id: 'fb-data-export', role: 'region',
    'aria-labelledby': 'fb-data-export-title',
  },
    h('div', { class: 'fb-card-head' },
      h('h2', { id: 'fb-data-export-title', class: 'fb-data-title', text: '导出 JSON' }),
      h('button', {
        class: 'btn ghost btn-sm', type: 'button', 'data-focus-key': 'close-export',
        on: { click: () => closeDataPanel('export') },
      }, '关闭')
    ),
    h('p', { class: 'fb-hint', text: '请复制 JSON 保存到本地。备份含未脱敏的原始记录，请妥善保管。' }),
    area,
    h('div', { class: 'fb-panel-actions' },
      h('button', {
        class: 'btn primary', type: 'button', 'data-focus-key': 'copy-export',
        on: { click: () => { void copyFromElement(area, 'JSON') } },
      }, '复制 JSON'),
      h('button', {
        class: 'btn subtle', type: 'button',
        on: { click: () => selectTextArea(area) },
      }, '全选'),
      window.parent === window ? h('button', {
        class: 'btn subtle', type: 'button',
        on: { click: () => downloadBackup('feedback', area.value) },
      }, '下载 JSON') : null
    )
  )
}

function renderImportPanel() {
  const area = h('textarea', {
    class: 'fb-code-area',
    id: 'fb-import-json',
    rows: 8,
    spellcheck: 'false',
    placeholder: '粘贴导出的 JSON…',
    'aria-label': '待导入 JSON 文本',
    'data-focus-key': 'import-text',
    value: state.importText,
    on: { input: event => { state.importText = event.target.value } },
  })
  const fileInput = h('input', {
    class: 'fb-file-input',
    id: 'fb-import-file',
    type: 'file',
    accept: '.json,application/json',
    'aria-label': '选择 JSON 文件',
    'data-focus-key': 'import-file',
    on: { change: event => { void onImportFile(event) } },
  })
  return h('section', {
    class: 'fb-data-panel', id: 'fb-data-import', role: 'region',
    'aria-labelledby': 'fb-data-import-title',
  },
    h('div', { class: 'fb-card-head' },
      h('h2', { id: 'fb-data-import-title', class: 'fb-data-title', text: '导入 JSON' }),
      h('button', {
        class: 'btn ghost btn-sm', type: 'button', 'data-focus-key': 'close-import',
        on: { click: () => closeDataPanel('import') },
      }, '关闭')
    ),
    h('p', { class: 'fb-hint', text: '选择 JSON 文件，或粘贴导出的 JSON 文本。导入会按编号合并记录：同编号保留更新时间较新的版本，不会重复创建。' }),
    h('div', { class: 'fb-file-row' },
      h('label', { class: 'fb-file-label', for: 'fb-import-file', text: '选择 JSON 文件（不超过 1 MB）' }),
      fileInput
    ),
    area,
    h('div', { class: 'fb-panel-actions' },
      h('button', {
        class: 'btn primary', type: 'button', 'data-focus-key': 'import-submit',
        on: { click: () => { void onImportSubmit() } },
      }, '导入 JSON'),
      h('button', {
        class: 'btn subtle', type: 'button',
        on: {
          click: () => {
            state.importText = ''
            state.focusTarget = 'import-text'
            render()
          },
        },
      }, '清空')
    )
  )
}

function renderNewPanel() {
  return h('section', {
    class: 'fb-panel',
    id: 'fb-panel-new',
    role: 'tabpanel',
    'aria-labelledby': 'fb-tab-new',
    hidden: state.tab !== 'new',
  },
    renderFormCard(),
    renderSubmitCard()
  )
}

function formHasContent() {
  return Boolean(state.form.id) ||
    ['title', 'description', 'steps', 'expected'].some(field => state.form[field].trim()) ||
    environmentEntries(state.form.environment).length > 0
}

function clearFieldError(field, control) {
  if (Object.prototype.hasOwnProperty.call(state.fieldErrors, field)) delete state.fieldErrors[field]
  const errorEl = rootEl.querySelector(`#fb-error-${field}`)
  if (errorEl) errorEl.remove()
  if (control) {
    control.removeAttribute('aria-invalid')
    const ids = (control.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter(id => id && id !== `fb-error-${field}`)
    if (ids.length) control.setAttribute('aria-describedby', ids.join(' '))
    else control.removeAttribute('aria-describedby')
  }
  const summary = rootEl.querySelector('.fb-form-error')
  if (summary) {
    const count = Object.keys(state.fieldErrors).length
    if (count) summary.textContent = `有 ${count} 项内容需要修改，请查看字段提示。`
    else summary.remove()
  }
}

function fieldErrorProps(field) {
  return {
    'aria-invalid': state.fieldErrors[field] ? 'true' : null,
    'aria-describedby': state.fieldErrors[field] ? `fb-error-${field}` : null,
  }
}

function fieldWrap(field, label, control, options = {}) {
  const error = state.fieldErrors[field]
  return h('div', { class: `field fb-field fb-field-${field}` },
    h('label', { for: `fb-${field}` },
      label,
      options.required ? h('span', { class: 'fb-req', text: '必填' }) : null,
      options.optional ? h('span', { class: 'fb-opt', text: '可选' }) : null
    ),
    control,
    error ? h('p', { class: 'fb-field-error', id: `fb-error-${field}`, role: 'alert', text: error }) : null
  )
}

function renderFormCard() {
  const errorCount = Object.keys(state.fieldErrors).length
  const titleInput = h('input', {
    id: 'fb-title', name: 'title', type: 'text',
    autocomplete: 'off', maxlength: FIELD_LIMITS.title, required: true,
    value: state.form.title, placeholder: '一句话概括问题',
    'aria-required': 'true', 'data-focus-key': 'field-title',
    ...fieldErrorProps('title'),
    on: {
      input: event => {
        state.form.title = event.target.value
        clearFieldError('title', event.target)
      },
    },
  })
  const typeSelect = h('select', {
    id: 'fb-type', name: 'type',
    value: state.form.type,
    'data-focus-key': 'field-type',
    ...fieldErrorProps('type'),
    on: {
      change: event => {
        state.form.type = event.target.value
        clearFieldError('type', event.target)
      },
    },
  }, FEEDBACK_TYPES.map(item => h('option', { value: item.value }, item.label)))
  const descriptionInput = h('textarea', {
    id: 'fb-description', name: 'description', rows: 5,
    maxlength: FIELD_LIMITS.description, required: true,
    value: state.form.description, placeholder: '描述发生了什么、看到了什么现象。',
    'aria-required': 'true', 'data-focus-key': 'field-description',
    ...fieldErrorProps('description'),
    on: {
      input: event => {
        state.form.description = event.target.value
        clearFieldError('description', event.target)
      },
    },
  })
  const stepsInput = h('textarea', {
    id: 'fb-steps', name: 'steps', rows: 4,
    maxlength: FIELD_LIMITS.steps,
    value: state.form.steps, placeholder: '1. 打开…\n2. 点击…\n3. 看到…',
    'data-focus-key': 'field-steps',
    ...fieldErrorProps('steps'),
    on: {
      input: event => {
        state.form.steps = event.target.value
        clearFieldError('steps', event.target)
      },
    },
  })
  const expectedInput = h('textarea', {
    id: 'fb-expected', name: 'expected', rows: 3,
    maxlength: FIELD_LIMITS.expected,
    value: state.form.expected, placeholder: '你原本期待发生什么？',
    'data-focus-key': 'field-expected',
    ...fieldErrorProps('expected'),
    on: {
      input: event => {
        state.form.expected = event.target.value
        clearFieldError('expected', event.target)
      },
    },
  })

  return h('section', { class: 'fb-card', 'aria-labelledby': 'fb-form-heading' },
    h('div', { class: 'fb-card-head' },
      h('div', { class: 'fb-card-head-copy' },
        h('h2', { id: 'fb-form-heading', class: 'fb-card-title', text: '反馈内容' })
      ),
      formHasContent() ? h('button', {
        class: 'btn ghost btn-sm', type: 'button', 'data-focus-key': 'new-feedback',
        on: { click: () => { void startNewFeedback() } },
      }, '新建反馈') : null
    ),
    errorCount ? h('p', { class: 'fb-form-error', role: 'alert', text: `有 ${errorCount} 项内容需要修改，请查看字段提示。` }) : null,
    h('form', {
      class: 'fb-form',
      novalidate: true,
      on: {
        submit: event => {
          event.preventDefault()
          void onSaveDraft()
        },
      },
    },
      h('div', { class: 'fb-title-row' },
        fieldWrap('title', '标题', titleInput, { required: true }),
        fieldWrap('type', '类型', typeSelect)
      ),
      fieldWrap('description', '问题描述', descriptionInput, { required: true }),
      h('details', {class: 'fb-extra', open: !!(state.form.steps || state.form.expected || state.extraOpen),
        on: {toggle: event=>{if (event.target.isConnected) state.extraOpen = event.target.open}},
      }, h('summary', {text:'补充复现步骤和期望结果'}),
        fieldWrap('steps', '复现步骤', stepsInput, { optional: true }),
        fieldWrap('expected', '期望结果', expectedInput, { optional: true })
      ),
      renderEnvironmentSection(),
      h('div', { class: 'fb-form-actions' },
        h('button', {
          class: 'btn primary', type: 'submit', disabled: state.saving,
          'data-focus-key': 'save-draft',
        }, state.saving ? '正在保存…' : '保存草稿')
      )
    )
  )
}

function renderEnvironmentSection() {
  const entries = environmentEntries(state.form.environment)
  const message = state.envMessage
  return h('div', { class: 'fb-env' },
    h('div', { class: 'fb-section-head' },
      h('div', { class: 'fb-section-head-copy' },
        h('h3', { class: 'fb-section-title', id: 'fb-env-title', text: '环境摘要' }),
        h('p', { class: 'fb-hint', text: '可选。仅收集系统、版本和语言等信息，可逐项移除。' })
      ),
      h('button', {
        class: 'btn subtle', type: 'button',
        disabled: state.collecting,
        'aria-busy': state.collecting ? 'true' : 'false',
        'data-focus-key': 'collect-env',
        on: { click: () => { void onCollectEnvironment() } },
      }, state.collecting ? '正在收集…' : '收集环境摘要')
    ),
    message ? h('p', {
      class: `fb-env-message is-${message.kind}`,
      role: message.kind === 'error' ? 'alert' : 'status',
      text: message.text,
    }) : null,
    entries.length
      ? h('ul', { class: 'fb-env-list' }, entries.map(entry => h('li', { class: 'fb-env-item' },
        h('span', { class: 'fb-env-label', text: entry.label }),
        h('span', { class: 'fb-env-value', text: entry.value }),
        h('button', {
          class: 'btn ghost btn-sm', type: 'button',
          'aria-label': `移除环境项：${entry.label}`,
          'data-focus-key': `env-remove-${entry.key}`,
          on: { click: () => onRemoveEnvironment(entry.key) },
        }, '移除')
      )))
      : h('p', { class: 'fb-empty-inline', text: '尚未收集环境摘要。' })
  )
}

function renderSubmitCard() {
  const standalone = window.parent === window
  return h('section', { class: 'fb-card', 'aria-labelledby': 'fb-submit-heading' },
    h('div', { class: 'fb-card-head' },
      h('div', { class: 'fb-card-head-copy' },
        h('h2', { id: 'fb-submit-heading', class: 'fb-card-title', text: '提交与跟踪' })
      )
    ),
    h('div', { class: 'fb-submit-section' }, renderGithubSection()),
    standalone || state.webhookOpen
      ? h('div', { class: 'fb-submit-section' }, renderWebhookSection())
      : h('div', { class: 'fb-submit-section fb-webhook-entry' },
        h('button', {
          class: 'btn subtle', type: 'button',
          'data-focus-key': 'toggle-webhook',
          on: {
            click: () => {
              state.webhookOpen = true
              state.focusTarget = 'field-webhook'
              render()
            },
          },
        }, '配置 HTTPS Webhook 提交（可选）')
      )
  )
}

function renderGithubSection() {
  const current = getCurrentLedgerRecord()
  const generatedUrl = current?.github?.generatedUrl || ''
  const issueUrl = current?.github?.issueUrl || ''
  const targetSnapshot = current?.github?.target || null
  const locked = Boolean(issueUrl)
  const preview = state.preview?.kind === 'github' ? state.preview : null
  const ownerAttrs = {
    'aria-invalid': state.targetError && state.targetErrorField === 'owner' ? 'true' : null,
    'aria-describedby': state.targetError && state.targetErrorField === 'owner' ? 'fb-target-error' : null,
  }
  const repoAttrs = {
    'aria-invalid': state.targetError && state.targetErrorField === 'repo' ? 'true' : null,
    'aria-describedby': state.targetError && state.targetErrorField === 'repo' ? 'fb-target-error' : null,
  }
  const ownerInput = h('input', {
    id: 'fb-owner', type: 'text', autocomplete: 'off', spellcheck: 'false',
    value: state.target.owner, placeholder: 'owner',
    'data-focus-key': 'field-owner',
    ...ownerAttrs,
    on: {
      input: event => onTargetInput('owner', event.target.value),
      change: () => { void persistTargetQuietly() },
    },
  })
  const repoInput = h('input', {
    id: 'fb-repo', type: 'text', autocomplete: 'off', spellcheck: 'false',
    value: state.target.repo, placeholder: 'repo',
    'data-focus-key': 'field-repo',
    ...repoAttrs,
    on: {
      input: event => onTargetInput('repo', event.target.value),
      change: () => { void persistTargetQuietly() },
    },
  })
  const targetBlock = h('div', { class: 'fb-target-block' },
    h('div', { class: 'fb-target-row' },
      h('div', { class: 'field fb-field' },
        h('label', { for: 'fb-owner', text: '所有者（owner）' }),
        ownerInput
      ),
      h('div', { class: 'field fb-field' },
        h('label', { for: 'fb-repo', text: '仓库（repo）' }),
        repoInput
      )
    ),
    state.targetError ? h('p', { class: 'fb-field-error', id: 'fb-target-error', role: 'alert', text: state.targetError }) : null
  )

  let linkBlock = null
  if (generatedUrl && current) {
    const linkArea = h('textarea', {
      class: 'fb-code-area fb-code-area-sm',
      id: 'fb-github-link',
      readOnly: true,
      rows: 3,
      spellcheck: 'false',
      'aria-label': 'GitHub 预填提交链接',
      'data-focus-key': 'github-link',
      value: generatedUrl,
    })
    const issueValue = Object.prototype.hasOwnProperty.call(state.issueInputs, current.id)
      ? state.issueInputs[current.id]
      : issueUrl
    const issueErr = state.issueErrors[current.id] || ''
    const issueInput = h('input', {
      id: 'fb-issue-url', type: 'text', autocomplete: 'off', spellcheck: 'false', inputmode: 'url',
      value: issueValue,
      placeholder: `https://github.com/${targetSnapshot?.owner || 'owner'}/${targetSnapshot?.repo || 'repo'}/issues/123`,
      'data-focus-key': 'issue-input',
      'aria-invalid': issueErr ? 'true' : null,
      'aria-describedby': issueErr ? `fb-issue-error-${current.id}` : null,
      on: { input: event => onIssueInput(current.id, event.target.value, event.target) },
    })
    linkBlock = h('div', { class: 'fb-link-block' },
      h('h4', { class: 'fb-subheading', text: '预填提交链接' }),
      linkArea,
      h('div', { class: 'fb-actions-row' },
        h('button', {
          class: 'btn subtle btn-sm', type: 'button', 'data-focus-key': 'copy-github-link',
          on: { click: () => { void copyFromElement(linkArea, '预填链接', 'copy-github-link') } },
        }, '复制预填链接'),
        issueUrl ? h('button', {
          class: 'btn ghost btn-sm', type: 'button', 'data-focus-key': 'copy-issue-url',
          on: { click: () => { void copyText(issueUrl, 'Issue 链接', issueInput, 'copy-issue-url') } },
        }, '复制 Issue 链接') : null
      ),
      h('p', { class: 'fb-hint', text: '浏览器沙箱禁止跳转，请复制到浏览器中打开并手动创建 Issue。' }),
      h('div', { class: 'field fb-field' },
        h('label', { for: 'fb-issue-url', text: issueUrl ? '更新 Issue 链接' : '回填 Issue 链接' }),
        issueInput,
        issueErr ? h('p', { class: 'fb-field-error', id: `fb-issue-error-${current.id}`, role: 'alert', text: issueErr }) : null
      ),
      h('div', { class: 'fb-actions-row' },
        h('button', {
          class: 'btn', type: 'button', 'data-focus-key': 'backfill-issue',
          on: { click: () => { void onBackfillIssue(current.id) } },
        }, issueUrl ? '更新 Issue 链接' : '回填并标记已提交')
      ),
      h('p', { class: 'fb-hint', text: issueUrl ? '已回填 Issue 链接，状态按跟踪记录显示。' : '生成链接不会标记为已提交；回填对应 Issue 链接后才标记为已提交。' })
    )
  }

  return h('div', { class: 'fb-submit-block', 'aria-labelledby': 'fb-github-heading' },
    h('h3', { class: 'fb-submit-title', id: 'fb-github-heading', text: 'GitHub Issue' }),
    h('p', { class: 'fb-hint', text: '核对脱敏预览后生成链接。在浏览器提交 Issue 后，回填地址以跟踪进度。' }),
    targetBlock,
    h('div', { class: 'fb-actions-row' },
      h('button', {
        class: 'btn subtle', type: 'button',
        disabled: locked || state.previewBusy,
        'data-focus-key': 'preview-github',
        on: { click: onPreviewGithub },
      }, '预览 GitHub 内容'),
      locked ? h('p', { class: 'fb-hint', text: '已回填 Issue 链接，不能重复生成提交链接。' }) : null
    ),
    preview ? renderPreviewPanel('github') : null,
    linkBlock
  )
}

function renderWebhookSection() {
  const current = getCurrentLedgerRecord()
  const sentAt = current?.webhook?.sentAt || ''
  const locked = Boolean(sentAt)
  const preview = state.preview?.kind === 'webhook' ? state.preview : null
  const webhookInput = h('input', {
    id: 'fb-webhook-url', type: 'text', autocomplete: 'off', spellcheck: 'false', inputmode: 'url',
    value: state.webhookUrl,
    placeholder: 'https://hooks.example.com/…',
    'data-focus-key': 'field-webhook',
    'aria-invalid': state.webhookError ? 'true' : null,
    'aria-describedby': state.webhookError ? 'fb-webhook-error' : null,
    on: {
      input: event => {
        state.webhookUrl = event.target.value
        if (state.webhookError) {
          state.webhookError = ''
          clearWebhookErrorDom(event.target)
        }
      },
    },
  })
  return h('div', { class: 'fb-submit-block', id: 'fb-webhook-section', 'aria-labelledby': 'fb-webhook-heading' },
    h('h3', { class: 'fb-submit-title', id: 'fb-webhook-heading', text: 'HTTPS Webhook（可选）' }),
    h('p', { class: 'fb-hint', text: '地址只保存在当前页面内存，不会写入记录或导出；预览只显示域名。每次发送前都需预览确认，失败不会自动重试。' }),
    h('div', { class: 'field fb-field' },
      h('label', { for: 'fb-webhook-url', text: 'Webhook 地址' }),
      webhookInput,
      state.webhookError ? h('p', { class: 'fb-field-error', id: 'fb-webhook-error', role: 'alert', text: state.webhookError }) : null
    ),
    h('div', { class: 'fb-actions-row' },
      h('button', {
        class: 'btn subtle', type: 'button',
        disabled: locked || state.previewBusy,
        'data-focus-key': 'preview-webhook',
        on: { click: onPreviewWebhook },
      }, '预览并发送 Webhook'),
      state.webhookUrl ? h('button', {
        class: 'btn ghost btn-sm', type: 'button',
        on: { click: clearWebhookUrl },
      }, '清除地址') : null
    ),
    locked ? h('p', {
      class: 'fb-sent-note', role: 'status',
      text: `已通过 Webhook 提交于 ${formatTime(sentAt)}，不能重复发送。`,
    }) : null,
    preview ? renderPreviewPanel('webhook') : null
  )
}

function renderPreviewPanel(kind) {
  const preview = state.preview
  if (!preview || preview.kind !== kind) return null
  const isGithub = kind === 'github'
  const title = isGithub ? 'GitHub 发送前脱敏预览' : 'Webhook 发送前脱敏预览'
  const targetNote = isGithub
    ? `目标：${preview.target.owner}/${preview.target.repo}`
    : `将发送至：${preview.host}（仅显示域名）`
  const confirmText = state.previewBusy
    ? (isGithub ? '正在生成…' : '正在发送…')
    : (isGithub ? '确认并生成链接' : '确认发送 Webhook')
  return h('section', {
    class: 'fb-preview',
    role: 'region',
    'aria-label': title,
    'aria-busy': state.previewBusy ? 'true' : 'false',
  },
    h('h4', { class: 'fb-preview-title', text: title }),
    h('p', {
      class: 'fb-hint',
      text: isGithub
        ? `${targetNote}。确认后只生成可复制的预填链接，不会自动创建或打开 Issue。`
        : `${targetNote}。确认后仅发送一次；失败不会自动重试，地址不会存入记录。`,
    }),
    renderPreviewContent(preview),
    h('p', {
      class: `fb-redact-note${preview.changed ? ' is-changed' : ''}`,
      text: preview.changed
        ? '已自动脱敏：邮箱、电话、凭证、链接参数、本机路径、IP 等敏感内容已隐藏。'
        : '本次内容未发现需要脱敏的敏感项；仅包含以上白名单字段。',
    }),
    h('div', { class: 'fb-preview-actions' },
      h('button', {
        class: 'btn primary', type: 'button', disabled: state.previewBusy,
        'data-focus-key': isGithub ? 'confirm-github' : 'confirm-webhook',
        on: { click: isGithub ? onConfirmGithub : onConfirmWebhook },
      }, confirmText),
      h('button', {
        class: 'btn ghost', type: 'button', disabled: state.previewBusy,
        'data-focus-key': 'cancel-preview',
        on: { click: onCancelPreview },
      }, '取消')
    ),
    h('p', { class: 'fb-hint fb-preview-foot', text: '修改内容、目标或地址后，需要重新预览并确认。' })
  )
}

function renderPreviewContent(preview) {
  const entries = environmentEntries(preview.environment)
  const row = (label, value, multiline) => h('div', { class: 'fb-preview-row' },
    h('dt', { class: 'fb-preview-label', text: label }),
    h('dd', { class: `fb-preview-value${multiline ? ' fb-preline' : ''}`, text: value || '（未填写）' })
  )
  return h('dl', { class: 'fb-preview-fields' },
    row('反馈编号', preview.id, false),
    row('类型', feedbackTypeLabel(preview.redacted.type), false),
    row('标题', preview.redacted.title, false),
    row('问题描述', preview.redacted.description, true),
    preview.redacted.steps ? row('复现步骤', preview.redacted.steps, true) : null,
    preview.redacted.expected ? row('期望结果', preview.redacted.expected, true) : null,
    row('环境摘要', entries.length ? entries.map(entry => `${entry.label}：${entry.value}`).join('\n') : '未收集', true)
  )
}

function renderHistoryPanel() {
  const records = state.ledger.records
    .slice()
    .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
  return h('section', {
    class: 'fb-panel',
    id: 'fb-panel-history',
    role: 'tabpanel',
    'aria-labelledby': 'fb-tab-history',
    hidden: state.tab !== 'history',
  },
    h('section', { class: 'fb-card', 'aria-labelledby': 'fb-history-heading' },
      h('div', { class: 'fb-card-head' },
        h('div', { class: 'fb-card-head-copy' },
          h('h2', { id: 'fb-history-heading', class: 'fb-card-title', text: '历史记录' }),
          h('p', {
            class: 'fb-hint',
            text: records.length
              ? `共 ${records.length} 条记录。状态可手动更新，回填 Issue 链接或 Webhook 提交后会写入跟踪历史。`
              : '保存草稿或导入备份后，记录会出现在这里。',
          })
        )
      ),
      records.length
        ? h('ul', { class: 'fb-record-list' }, records.map(renderRecordItem))
        : renderHistoryEmpty()
    )
  )
}

function renderHistoryEmpty() {
  return h('div', { class: 'fb-empty' },
    h('p', { class: 'fb-empty-title', text: '还没有反馈记录。' }),
    h('p', { class: 'fb-hint', text: '先写一条反馈，或导入之前导出的 JSON 备份。' }),
    h('div', { class: 'fb-empty-actions' },
      h('button', {
        class: 'btn primary', type: 'button', 'data-focus-key': 'empty-new',
        on: {
          click: () => {
            state.tab = 'new'
            state.focusTarget = 'field-title'
            render()
          },
        },
      }, '写第一条反馈'),
      h('button', {
        class: 'btn subtle', type: 'button',
        on: { click: openImport },
      }, '导入 JSON')
    )
  )
}

function renderStatusTag(status) {
  return h('span', {
    class: `fb-status is-${status}`,
    'aria-label': `状态：${statusLabel(status)}`,
  },
    h('span', { class: 'fb-status-dot', 'aria-hidden': 'true' }),
    h('span', { text: statusLabel(status) })
  )
}

function renderRecordItem(record) {
  const expanded = Boolean(state.expanded[record.id])
  const titleId = `fb-record-title-${record.id}`
  const detailId = `fb-record-detail-${record.id}`
  return h('li', { class: 'fb-record' },
    h('div', { class: 'fb-record-row' },
      h('div', { class: 'fb-record-main' },
        h('h3', { class: 'fb-record-title', id: titleId, text: record.title }),
        h('div', { class: 'fb-record-meta' },
          renderStatusTag(record.status),
          h('span', { class: 'fb-record-type', text: feedbackTypeLabel(record.type) }),
          h('time', {
            class: 'fb-record-time',
            datetime: record.updatedAt,
            text: `更新于 ${formatTime(record.updatedAt)}`,
          })
        ),
        h('div', { class: 'fb-record-id-row' },
          h('span', { class: 'fb-id-label', text: '编号' }),
          h('code', { class: 'fb-record-id', text: record.id })
        )
      ),
      h('div', { class: 'fb-record-actions' },
        h('button', {
          class: 'btn subtle btn-sm', type: 'button',
          'data-focus-key': `edit-${record.id}`,
          'aria-describedby': titleId,
          on: { click: () => { void loadRecordIntoForm(record.id) } },
        }, '继续编辑'),
        h('button', {
          class: 'btn ghost btn-sm', type: 'button',
          'aria-expanded': expanded ? 'true' : 'false',
          'aria-controls': detailId,
          'data-focus-key': `expand-${record.id}`,
          on: { click: () => toggleExpanded(record.id) },
        }, expanded ? '收起详情' : '展开详情')
      )
    ),
    expanded ? renderRecordDetail(record) : null
  )
}

function renderRecordDetail(record) {
  const detailFields = [['问题描述', record.description]]
  if (record.steps) detailFields.push(['复现步骤', record.steps])
  if (record.expected) detailFields.push(['期望结果', record.expected])
  const envEntries = environmentEntries(record.environment)
  const statusSelect = h('select', {
    id: `fb-status-${record.id}`,
    value: record.status,
    'data-focus-key': `status-${record.id}`,
    on: { change: event => { void onStatusChange(record.id, event.target.value) } },
  }, STATUSES.map(item => h('option', { value: item.value }, item.label)))
  return h('div', {
    class: 'fb-record-detail',
    id: `fb-record-detail-${record.id}`,
    role: 'region',
    'aria-labelledby': `fb-record-title-${record.id}`,
  },
    h('div', { class: 'fb-detail-fields' },
      detailFields.map(([label, value]) => h('div', { class: 'fb-detail-field' },
        h('h4', { class: 'fb-detail-heading', text: label }),
        h('p', { class: 'fb-detail-text fb-preline', text: value })
      ))
    ),
    h('div', { class: 'fb-detail-field' },
      h('h4', { class: 'fb-detail-heading', text: '环境摘要' }),
      envEntries.length
        ? h('ul', { class: 'fb-env-list' }, envEntries.map(entry => h('li', { class: 'fb-env-item' },
          h('span', { class: 'fb-env-label', text: entry.label }),
          h('span', { class: 'fb-env-value', text: entry.value })
        )))
        : h('p', { class: 'fb-hint', text: '未收集环境摘要。' })
    ),
    h('div', { class: 'fb-detail-manage' },
      h('div', { class: 'field fb-field fb-status-field' },
        h('label', { for: `fb-status-${record.id}`, text: '状态' }),
        statusSelect
      ),
      renderDetailGithub(record),
      record.webhook?.sentAt
        ? h('p', { class: 'fb-detail-line', text: `已通过 Webhook 提交于 ${formatTime(record.webhook.sentAt)}。` })
        : null,
      renderDeleteControl(record)
    ),
    h('div', { class: 'fb-timeline-wrap' },
      h('h4', { class: 'fb-detail-heading', text: '跟踪记录' }),
      h('ol', { class: 'fb-timeline' }, (record.history || []).slice().reverse().map(entry => h('li', {
        class: 'fb-timeline-item',
      },
        h('time', { class: 'fb-timeline-time', datetime: entry.at, text: formatTime(entry.at) }),
        h('div', { class: 'fb-timeline-body' },
          h('span', { class: 'fb-timeline-status', text: statusLabel(entry.status) }),
          h('span', { class: 'fb-timeline-note', text: entry.note || '状态更新' })
        )
      )))
    )
  )
}

function renderDetailGithub(record) {
  if (!record.github?.generatedUrl) {
    return h('div', { class: 'fb-detail-github' },
      h('h4', { class: 'fb-detail-heading', text: 'GitHub 提交' }),
      h('p', { class: 'fb-hint', text: '尚未生成提交链接。可在“新反馈”中继续编辑并预览生成。' })
    )
  }
  const generatedArea = h('textarea', {
    class: 'fb-code-area fb-code-area-sm',
    id: `fb-detail-link-${record.id}`,
    readOnly: true,
    rows: 2,
    spellcheck: 'false',
    'aria-label': `反馈 ${record.id} 的 GitHub 预填链接`,
    'data-focus-key': `detail-link-${record.id}`,
    value: record.github.generatedUrl,
  })
  const issueValue = Object.prototype.hasOwnProperty.call(state.issueInputs, record.id)
    ? state.issueInputs[record.id]
    : (record.github.issueUrl || '')
  const issueErr = state.issueErrors[record.id] || ''
  const issueInput = h('input', {
    id: `fb-issue-${record.id}`,
    type: 'text',
    autocomplete: 'off',
    spellcheck: 'false',
    inputmode: 'url',
    value: issueValue,
    placeholder: `https://github.com/${record.github.target?.owner}/${record.github.target?.repo}/issues/123`,
    'data-focus-key': `issue-input-${record.id}`,
    'aria-invalid': issueErr ? 'true' : null,
    'aria-describedby': issueErr ? `fb-issue-error-${record.id}` : null,
    on: { input: event => onIssueInput(record.id, event.target.value, event.target) },
  })
  return h('div', { class: 'fb-detail-github' },
    h('h4', { class: 'fb-detail-heading', text: 'GitHub 提交' }),
    h('div', { class: 'fb-field-block' },
      h('label', { class: 'fb-sublabel', for: `fb-detail-link-${record.id}`, text: '预填提交链接' }),
      generatedArea,
      h('div', { class: 'fb-actions-row' },
        h('button', {
          class: 'btn subtle btn-sm', type: 'button',
          on: { click: () => { void copyFromElement(generatedArea, '预填链接') } },
        }, '复制预填链接')
      )
    ),
    h('div', { class: 'field fb-field' },
      h('label', { for: `fb-issue-${record.id}`, text: record.github.issueUrl ? '更新 Issue 链接' : '回填 Issue 链接' }),
      issueInput,
      issueErr ? h('p', { class: 'fb-field-error', id: `fb-issue-error-${record.id}`, role: 'alert', text: issueErr }) : null
    ),
    h('div', { class: 'fb-actions-row' },
      h('button', {
        class: 'btn', type: 'button', 'data-focus-key': `backfill-${record.id}`,
        on: { click: () => { void onBackfillIssue(record.id) } },
      }, record.github.issueUrl ? '更新 Issue 链接' : '回填并标记已提交'),
      record.github.issueUrl ? h('button', {
        class: 'btn ghost btn-sm', type: 'button',
        on: { click: () => { void copyText(record.github.issueUrl, 'Issue 链接', issueInput, `backfill-${record.id}`) } },
      }, '复制 Issue 链接') : null
    ),
    h('p', {
      class: 'fb-hint',
      text: record.github.issueUrl
        ? `已回填 Issue 链接：${record.github.issueUrl}`
        : '生成链接不会标记为已提交；回填对应 Issue 链接后才标记为已提交。',
    })
  )
}

function renderDeleteControl(record) {
  if (state.confirmDeleteId === record.id) {
    return h('div', { class: 'fb-confirm-delete', role: 'group', 'aria-label': '确认删除记录' },
      h('p', { class: 'fb-confirm-text', text: '删除后无法恢复，确定删除这条记录？' }),
      h('div', { class: 'fb-actions-row' },
        h('button', {
          class: 'btn danger btn-sm', type: 'button',
          'data-focus-key': `confirm-delete-${record.id}`,
          on: { click: () => { void onConfirmDelete(record.id) } },
        }, '确认删除'),
        h('button', {
          class: 'btn ghost btn-sm', type: 'button',
          'data-focus-key': `cancel-delete-${record.id}`,
          on: {
            click: () => {
              state.confirmDeleteId = ''
              state.focusTarget = `delete-${record.id}`
              render()
            },
          },
        }, '取消')
      )
    )
  }
  return h('button', {
    class: 'btn danger btn-sm', type: 'button',
    'data-focus-key': `delete-${record.id}`,
    on: {
      click: () => {
        state.confirmDeleteId = record.id
        state.focusTarget = `confirm-delete-${record.id}`
        render()
      },
    },
  }, '删除记录')
}

function selectTab(tab) {
  state.tab = tab
  state.focusTarget = `tab-${tab}`
  render()
}

function onTabKeydown(event, value) {
  const keys = ['ArrowRight', 'ArrowLeft', 'Home', 'End']
  if (!keys.includes(event.key)) return
  event.preventDefault()
  const order = ['new', 'history']
  let index = order.indexOf(value)
  if (event.key === 'ArrowRight') index = (index + 1) % order.length
  else if (event.key === 'ArrowLeft') index = (index - 1 + order.length) % order.length
  else if (event.key === 'Home') index = 0
  else index = order.length - 1
  state.tab = order[index]
  state.focusTarget = `tab-${state.tab}`
  render()
}

function focusFirstError(errors) {
  const field = FIELD_ORDER.find(item => errors[item])
  if (field) state.focusTarget = `field-${field}`
}

function clearTargetErrorDom() {
  const errorEl = rootEl.querySelector('#fb-target-error')
  if (errorEl) errorEl.remove()
  for (const id of ['fb-owner', 'fb-repo']) {
    const el = rootEl.querySelector(`#${id}`)
    if (!el) continue
    el.removeAttribute('aria-invalid')
    el.removeAttribute('aria-describedby')
  }
}

function onTargetInput(field, value) {
  state.target[field] = value
  if (state.targetError) {
    state.targetError = ''
    state.targetErrorField = ''
    clearTargetErrorDom()
  }
}

async function persistTargetQuietly() {
  const owner = state.target.owner.trim()
  const repo = state.target.repo.trim()
  if (!owner && !repo) {
    const existing = state.ledger.settings.githubTarget
    if (!existing.owner && !existing.repo) return
    try {
      const next = updateGithubTargetSetting(state.ledger, { owner: '', repo: '' })
      await deps.save(next)
      state.ledger = next
    } catch (error) {
      state.notice = { kind: 'error', text: `保存 GitHub 目标失败：${sanitizeErrorMessage(error)}` }
    }
    return
  }
  const check = validateGitHubTarget(owner, repo)
  if (!check.ok) return
  const existing = state.ledger.settings.githubTarget
  if (existing.owner === check.value.owner && existing.repo === check.value.repo) return
  try {
    const next = updateGithubTargetSetting(state.ledger, check.value)
    await deps.save(next)
    state.ledger = next
  } catch (error) {
    state.notice = { kind: 'error', text: `保存 GitHub 目标失败：${sanitizeErrorMessage(error)}` }
  }
}

function clearWebhookErrorDom(control) {
  const errorEl = rootEl.querySelector('#fb-webhook-error')
  if (errorEl) errorEl.remove()
  if (control) {
    control.removeAttribute('aria-invalid')
    control.removeAttribute('aria-describedby')
  }
}

function clearWebhookUrl() {
  state.webhookUrl = ''
  state.webhookError = ''
  if (state.preview?.kind === 'webhook' && !state.previewBusy) state.preview = null
  state.focusTarget = 'field-webhook'
  render()
}

function previewFingerprint(fields, environment, extra) {
  return JSON.stringify({ fields, environment, ...extra })
}

async function onCollectEnvironment() {
  if (state.collecting) return
  state.collecting = true
  state.envMessage = null
  state.focusTarget = 'collect-env'
  render()
  let hostContext = null
  let hostError = ''
  try {
    hostContext = await deps.request('readScopedContext')
  } catch (error) {
    hostError = sanitizeErrorMessage(error)
  }
  const nav = deps.navigatorRef || {}
  const browserInput = {
    platform: typeof nav.platform === 'string' ? nav.platform : '',
    language: typeof nav.language === 'string' ? nav.language : '',
    userAgent: typeof nav.userAgent === 'string' ? nav.userAgent : '',
  }
  const hostFields = extractHostEnvironment(hostContext)
  const environment = collectEnvironment(hostContext, browserInput)
  state.form.environment = environment
  state.collecting = false
  state.focusTarget = 'collect-env'
  if (hostError) {
    state.envMessage = {
      kind: 'error',
      text: environmentEntries(environment).length
        ? `未能读取宿主环境信息（${hostError}），已补充浏览器可公开字段。`
        : `未能读取宿主环境信息：${hostError}`,
    }
  } else if (!Object.keys(hostFields).length) {
    state.envMessage = {
      kind: 'info',
      text: environmentEntries(environment).length
        ? '宿主未提供可公开的环境字段，已用浏览器与语言字段补足。'
        : '未收集到可公开的环境字段。',
    }
  } else {
    state.envMessage = { kind: 'info', text: '已收集并过滤环境摘要；提交前可逐项移除。' }
  }
  render()
}

function onRemoveEnvironment(key) {
  state.form.environment = removeEnvironmentField(state.form.environment, key)
  state.envMessage = null
  state.focusTarget = 'collect-env'
  render()
}

async function onSaveDraft() {
  if (state.saving) return
  const check = validateFeedbackFields(state.form)
  if (!check.ok) {
    state.fieldErrors = check.errors
    focusFirstError(check.errors)
    render()
    return
  }
  state.fieldErrors = {}
  state.saving = true
  state.focusTarget = 'save-draft'
  render()
  let result
  try {
    result = saveDraft(state.ledger, {
      id: state.form.id || undefined,
      fields: check.value,
      environment: state.form.environment,
    }, nowIso())
  } catch (error) {
    state.saving = false
    if (error.fieldErrors) {
      state.fieldErrors = error.fieldErrors
      focusFirstError(error.fieldErrors)
    } else {
      state.notice = { kind: 'error', text: `保存失败：${sanitizeErrorMessage(error)}` }
    }
    render()
    return
  }
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.saving = false
    state.notice = { kind: 'error', text: `保存失败：${sanitizeErrorMessage(error)}。输入已保留，可重试保存。` }
    state.focusTarget = 'save-draft'
    render()
    return
  }
  state.saving = false
  state.ledger = result.ledger
  state.form = formFromRecord(result.record)
  state.fieldErrors = {}
  if (!Object.prototype.hasOwnProperty.call(state.issueInputs, result.record.id)) {
    state.issueInputs[result.record.id] = result.record.github?.issueUrl || ''
  }
  state.notice = {
    kind: 'success',
    text: result.created
      ? state.persistent ? '草稿已保存在本机。' : '草稿已暂存，关闭前请导出备份。'
      : result.changed
        ? '已更新当前记录，编号保持不变。'
        : '内容没有变化，记录未改动。',
  }
  state.focusTarget = 'save-draft'
  render()
}

function onPreviewGithub() {
  if (state.previewBusy) return
  const fieldsCheck = validateFeedbackFields(state.form)
  if (!fieldsCheck.ok) {
    state.fieldErrors = fieldsCheck.errors
    focusFirstError(fieldsCheck.errors)
    render()
    return
  }
  state.fieldErrors = {}
  const targetCheck = validateGitHubTarget(state.target)
  if (!targetCheck.ok) {
    state.targetError = targetCheck.error
    state.targetErrorField = targetCheck.field
    state.notice = null
    state.focusTarget = `field-${targetCheck.field}`
    render()
    return
  }
  state.targetError = ''
  state.targetErrorField = ''
  const current = getCurrentLedgerRecord()
  if (current?.github?.issueUrl) {
    state.notice = { kind: 'error', text: '该反馈已回填 Issue 链接，不能重复生成提交链接。' }
    render()
    return
  }
  const id = ensureFormId()
  const fields = fieldsCheck.value
  const environment = sanitizeEnvironment(state.form.environment)
  const target = targetCheck.value
  state.preview = {
    kind: 'github',
    id,
    fields,
    environment,
    target,
    redacted: redactFeedbackFields(fields),
    changed: redactionChanged(fields),
    fingerprint: previewFingerprint(fields, environment, { target }),
    host: '',
  }
  state.previewBusy = false
  state.notice = null
  state.focusTarget = 'confirm-github'
  render()
}

async function onConfirmGithub() {
  if (state.previewBusy) return
  const preview = state.preview
  if (!preview || preview.kind !== 'github') return
  const fieldsCheck = validateFeedbackFields(state.form)
  const targetCheck = validateGitHubTarget(state.target)
  const fingerprint = fieldsCheck.ok && targetCheck.ok
    ? previewFingerprint(fieldsCheck.value, sanitizeEnvironment(state.form.environment), { target: targetCheck.value })
    : ''
  if (!fieldsCheck.ok || !targetCheck.ok || fingerprint !== preview.fingerprint) {
    state.preview = null
    state.notice = { kind: 'error', text: '内容或目标已变更，请重新预览确认。' }
    state.focusTarget = 'preview-github'
    render()
    return
  }
  state.previewBusy = true
  render()
  let result
  try {
    result = generateGitHubLinkInLedger(state.ledger, {
      id: preview.id,
      fields: preview.fields,
      environment: preview.environment,
      target: preview.target,
    }, nowIso())
  } catch (error) {
    state.previewBusy = false
    if (error.fieldErrors) {
      state.fieldErrors = error.fieldErrors
      focusFirstError(error.fieldErrors)
    } else if (error.field) {
      state.targetError = error.message
      state.targetErrorField = error.field
      state.focusTarget = `field-${error.field}`
    } else {
      state.notice = { kind: 'error', text: sanitizeErrorMessage(error) }
    }
    render()
    return
  }
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.previewBusy = false
    state.notice = { kind: 'error', text: `链接已生成，但保存失败：${sanitizeErrorMessage(error)}。内容已保留，请重试确认。` }
    state.focusTarget = 'confirm-github'
    render()
    return
  }
  state.previewBusy = false
  state.preview = null
  state.ledger = result.ledger
  state.form = formFromRecord(result.record)
  state.issueInputs[result.record.id] = result.record.github?.issueUrl || ''
  state.fieldErrors = {}
  state.notice = { kind: 'success', text: '已生成预填链接。请复制到浏览器创建 Issue；回填对应 Issue 链接后才标记为已提交。' }
  state.focusTarget = 'github-link'
  render()
}

function onPreviewWebhook() {
  if (state.previewBusy) return
  const fieldsCheck = validateFeedbackFields(state.form)
  if (!fieldsCheck.ok) {
    state.fieldErrors = fieldsCheck.errors
    focusFirstError(fieldsCheck.errors)
    render()
    return
  }
  state.fieldErrors = {}
  const urlCheck = validateWebhookUrl(state.webhookUrl)
  if (!urlCheck.ok) {
    state.webhookError = urlCheck.error
    state.notice = null
    state.focusTarget = 'field-webhook'
    render()
    return
  }
  state.webhookError = ''
  const current = getCurrentLedgerRecord()
  if (current?.webhook?.sentAt) {
    state.notice = { kind: 'error', text: '该反馈已通过 Webhook 提交，不能重复发送。' }
    render()
    return
  }
  const id = ensureFormId()
  const fields = fieldsCheck.value
  const environment = sanitizeEnvironment(state.form.environment)
  state.preview = {
    kind: 'webhook',
    id,
    fields,
    environment,
    redacted: redactFeedbackFields(fields),
    changed: redactionChanged(fields),
    url: urlCheck.value,
    host: urlCheck.host,
    fingerprint: previewFingerprint(fields, environment, { url: urlCheck.value }),
  }
  state.previewBusy = false
  state.notice = null
  state.focusTarget = 'confirm-webhook'
  render()
}

async function onConfirmWebhook() {
  if (state.previewBusy) return
  const preview = state.preview
  if (!preview || preview.kind !== 'webhook') return
  const fieldsCheck = validateFeedbackFields(state.form)
  const urlCheck = validateWebhookUrl(state.webhookUrl)
  const fingerprint = fieldsCheck.ok && urlCheck.ok
    ? previewFingerprint(fieldsCheck.value, sanitizeEnvironment(state.form.environment), { url: urlCheck.value })
    : ''
  if (!fieldsCheck.ok || !urlCheck.ok || fingerprint !== preview.fingerprint) {
    state.preview = null
    state.notice = { kind: 'error', text: '内容或 Webhook 地址已变更，请重新预览确认。' }
    state.focusTarget = 'preview-webhook'
    render()
    return
  }
  const current = getCurrentLedgerRecord()
  if (current?.webhook?.sentAt) {
    state.preview = null
    state.notice = { kind: 'error', text: '该反馈已通过 Webhook 提交，不能重复发送。' }
    state.focusTarget = 'field-webhook'
    render()
    return
  }
  state.previewBusy = true
  render()
  let attempt
  try {
    attempt = prepareWebhookAttempt(state.ledger, {
      id: preview.id,
      fields: preview.fields,
      environment: preview.environment,
    }, nowIso())
  } catch (error) {
    state.previewBusy = false
    state.preview = null
    state.notice = { kind: 'error', text: sanitizeErrorMessage(error) }
    state.focusTarget = 'preview-webhook'
    render()
    return
  }
  try {
    await deps.save(attempt.ledger)
  } catch (error) {
    state.previewBusy = false
    state.notice = { kind: 'error', text: `无法保存提交前记录，已取消发送：${sanitizeErrorMessage(error)}。输入已保留，请重试。` }
    state.focusTarget = 'confirm-webhook'
    render()
    return
  }
  state.ledger = attempt.ledger
  state.form.id = preview.id
  let result
  try {
    result = await sendWebhookOnce({
      ledger: attempt.ledger,
      recordId: preview.id,
      url: preview.url,
      send: deps.sendWebhook,
      now: nowIso(),
    })
  } catch (error) {
    try {
      const failed = markWebhookFailed(attempt.ledger, preview.id, nowIso())
      await deps.save(failed.ledger)
      state.ledger = failed.ledger
    } catch {
      state.ledger = attempt.ledger
    }
    state.previewBusy = false
    state.preview = null
    state.notice = {
      kind: 'error',
      text: `Webhook 提交失败：${sanitizeErrorMessage(error, [preview.url])}。记录已保留，未自动重试；请检查后重新预览并手动发送。`,
    }
    state.focusTarget = 'preview-webhook'
    render()
    return
  }
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.ledger = result.ledger
    state.previewBusy = false
    state.preview = null
    state.notice = {
      kind: 'error',
      text: `Webhook 已提交成功，但本地记录保存失败：${sanitizeErrorMessage(error)}。请勿重复提交，建议导出 JSON 备份。`,
    }
    state.focusTarget = 'field-webhook'
    render()
    return
  }
  state.ledger = result.ledger
  state.previewBusy = false
  state.preview = null
  state.form = formFromRecord(result.record)
  state.notice = { kind: 'success', text: '已通过 Webhook 提交一次。该反馈已禁止重复发送，并记录在跟踪历史中。' }
  state.focusTarget = 'field-webhook'
  render()
}

function onCancelPreview() {
  if (state.previewBusy) return
  const kind = state.preview?.kind
  state.preview = null
  state.focusTarget = kind === 'webhook' ? 'preview-webhook' : 'preview-github'
  render()
}

function clearIssueErrorDom(id, control) {
  const errorEl = rootEl.querySelector(`#fb-issue-error-${id}`)
  if (errorEl) errorEl.remove()
  if (control) {
    control.removeAttribute('aria-invalid')
    control.removeAttribute('aria-describedby')
  }
}

function onIssueInput(id, value, control) {
  state.issueInputs[id] = value
  if (state.issueErrors[id]) {
    delete state.issueErrors[id]
    clearIssueErrorDom(id, control)
  }
}

async function onBackfillIssue(id) {
  const record = getRecord(id)
  if (!record) {
    state.notice = { kind: 'error', text: '未找到对应的反馈记录。' }
    render()
    return
  }
  const value = Object.prototype.hasOwnProperty.call(state.issueInputs, id)
    ? state.issueInputs[id]
    : (record.github?.issueUrl || '')
  let result
  try {
    result = backfillIssueUrlInLedger(state.ledger, { id, issueUrl: value }, nowIso())
  } catch (error) {
    state.issueErrors = { ...state.issueErrors, [id]: sanitizeErrorMessage(error) }
    state.focusTarget = state.tab === 'history' ? `issue-input-${id}` : 'issue-input'
    render()
    return
  }
  if (!result.changed) {
    delete state.issueErrors[id]
    state.notice = { kind: 'info', text: 'Issue 链接没有变化，状态保持不变。' }
    state.focusTarget = state.tab === 'history' ? `backfill-${id}` : 'issue-input'
    render()
    return
  }
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.notice = {
      kind: 'error',
      text: `链接校验通过，但保存失败：${sanitizeErrorMessage(error)}。输入已保留，请重试。`,
    }
    state.focusTarget = state.tab === 'history' ? `backfill-${id}` : 'issue-input'
    render()
    return
  }
  state.ledger = result.ledger
  state.issueInputs[id] = result.record.github.issueUrl
  delete state.issueErrors[id]
  state.notice = {
    kind: 'success',
    text: result.record.status === 'submitted' && result.statusChanged
      ? '已回填 Issue 链接，状态更新为「已提交」。'
      : `已回填 Issue 链接，状态为「${statusLabel(result.record.status)}」。`,
  }
  state.focusTarget = state.tab === 'history' ? `backfill-${id}` : 'issue-input'
  render()
}

async function onStatusChange(id, status) {
  let result
  try {
    result = setStatusInLedger(state.ledger, id, status, nowIso())
  } catch (error) {
    state.notice = { kind: 'error', text: sanitizeErrorMessage(error) }
    state.focusTarget = `status-${id}`
    render()
    return
  }
  if (!result.changed) {
    state.focusTarget = `status-${id}`
    render()
    return
  }
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.notice = {
      kind: 'error',
      text: `状态更新保存失败：${sanitizeErrorMessage(error)}。已恢复原状态，请重试。`,
    }
    state.focusTarget = `status-${id}`
    render()
    return
  }
  state.ledger = result.ledger
  state.notice = { kind: 'success', text: `状态已更新为「${statusLabel(status)}」。` }
  state.focusTarget = `status-${id}`
  render()
}

function toggleExpanded(id) {
  state.expanded = { ...state.expanded, [id]: !state.expanded[id] }
  state.focusTarget = `expand-${id}`
  render()
}

async function onConfirmDelete(id) {
  const result = removeRecordFromLedger(state.ledger, id)
  try {
    await deps.save(result.ledger)
  } catch (error) {
    state.notice = { kind: 'error', text: `删除失败：${sanitizeErrorMessage(error)}。记录仍保留，请重试。` }
    state.focusTarget = `confirm-delete-${id}`
    render()
    return
  }
  state.ledger = result.ledger
  delete state.issueInputs[id]
  delete state.issueErrors[id]
  if (state.form.id === id) {
    state.form = emptyForm()
    state.fieldErrors = {}
    state.preview = null
    state.previewBusy = false
    state.envMessage = null
  }
  if (state.confirmDeleteId === id) state.confirmDeleteId = ''
  state.notice = { kind: 'success', text: '已删除记录。' }
  state.focusTarget = 'tab-history'
  render()
}

async function startNewFeedback() {
  state.form = emptyForm()
  state.fieldErrors = {}
  state.targetError = ''
  state.targetErrorField = ''
  state.webhookError = ''
  state.preview = null
  state.previewBusy = false
  state.issueErrors = {}
  state.envMessage = null
  if (state.ledger.editorId) {
    const next = { ...state.ledger, editorId: '' }
    try {
      await deps.save(next)
    } catch (error) {
      state.ledger = next
      state.notice = { kind: 'error', text: `已清空当前表单，但本地状态保存失败：${sanitizeErrorMessage(error)}` }
      state.focusTarget = 'field-title'
      render()
      return
    }
    state.ledger = next
  }
  state.notice = { kind: 'info', text: '已新建空白反馈。之前的记录仍保留在历史记录中。' }
  state.focusTarget = 'field-title'
  render()
}

async function loadRecordIntoForm(id) {
  const record = getRecord(id)
  if (!record) {
    state.notice = { kind: 'error', text: '未找到对应的反馈记录。' }
    render()
    return
  }
  state.form = formFromRecord(record)
  state.fieldErrors = {}
  state.targetError = ''
  state.targetErrorField = ''
  state.webhookError = ''
  state.preview = null
  state.previewBusy = false
  state.issueErrors = {}
  state.issueInputs[id] = record.github?.issueUrl || ''
  state.envMessage = null
  state.tab = 'new'
  state.notice = null
  state.focusTarget = 'field-title'
  if (state.ledger.editorId !== id) {
    const next = { ...state.ledger, editorId: id }
    try {
      await deps.save(next)
    } catch (error) {
      state.ledger = next
      state.notice = { kind: 'error', text: `已载入内容，但保存当前编辑状态失败：${sanitizeErrorMessage(error)}` }
    }
  }
  render()
}

async function retryLoad() {
  try {
    const loaded = await deps.load()
    const ledger = normalizeStoredLedger(loaded)
    const notice = { kind: 'success', text: '已重新读取本地记录。' }
    state = initialState(ledger)
    state.notice = notice
    state.focusTarget = 'tab-new'
    render()
  } catch (error) {
    state.loadError = error instanceof Error ? error.message : String(error)
    state.notice = { kind: 'error', text: '仍无法读取本地记录，请检查存储环境后重试。' }
    state.focusTarget = 'retry-load'
    render()
  }
}

async function onImportFile(event) {
  const input = event.target
  const file = input.files && input.files[0]
  if (!file) return
  if (file.size > IMPORT_MAX_BYTES) {
    state.notice = { kind: 'error', text: '所选文件超过 1 MB，无法导入。' }
    state.focusTarget = 'import-file'
    render()
    return
  }
  try {
    const text = await file.text()
    state.importText = text
    state.notice = { kind: 'info', text: '已读取文件，请确认内容后点击「导入 JSON」。' }
    state.focusTarget = 'import-text'
    render()
  } catch (error) {
    state.notice = { kind: 'error', text: `无法读取文件：${sanitizeErrorMessage(error)}` }
    state.focusTarget = 'import-file'
    render()
  }
}

async function onImportSubmit() {
  const parsed = parseImport(state.importText)
  if (!parsed.ok) {
    state.notice = { kind: 'error', text: `导入失败：${parsed.error}` }
    state.focusTarget = 'import-text'
    render()
    return
  }
  const merged = mergeImportedLedger(state.ledger, parsed)
  try {
    await deps.save(merged.ledger)
  } catch (error) {
    state.notice = { kind: 'error', text: `导入校验通过，但保存失败：${sanitizeErrorMessage(error)}。内容已保留，请重试。` }
    state.focusTarget = 'import-text'
    render()
    return
  }
  state.ledger = merged.ledger
  if (parsed.settings?.githubTarget?.owner && parsed.settings?.githubTarget?.repo) {
    state.target = {
      owner: merged.ledger.settings.githubTarget.owner,
      repo: merged.ledger.settings.githubTarget.repo,
    }
  }
  state.tab = 'history'
  state.dataPanel = null
  state.importText = ''
  state.exportedAt = ''
  state.notice = {
    kind: 'success',
    text: `已导入：新增 ${merged.added} 条，更新 ${merged.updated} 条，未变化 ${merged.skipped} 条。`,
  }
  state.focusTarget = 'tab-history'
  render()
}

function selectTextArea(area) {
  if (!area) return
  area.focus()
  area.select()
}

async function copyFromElement(area, label, fallbackFocusKey) {
  if (!area) return
  await copyText(area.value, label, area, fallbackFocusKey || area.getAttribute('data-focus-key') || '')
}

async function copyText(text, label, element, successFocusKey) {
  let copied = false
  try {
    const clip = deps.navigatorRef?.clipboard
    if (clip && typeof clip.writeText === 'function') {
      await clip.writeText(text)
      copied = true
    }
  } catch { /* clipboard unavailable in opaque sandbox */ }
  if (!copied && element) {
    try {
      element.focus()
      if (typeof element.select === 'function') element.select()
      copied = document.execCommand('copy')
    } catch { /* manual copy fallback */ }
  }
  if (copied) {
    state.notice = { kind: 'success', text: `已复制${label}。` }
    state.focusTarget = successFocusKey || ''
    render()
    return
  }
  if (element && typeof element.select === 'function') {
    const key = element.getAttribute('data-focus-key') || ''
    state.notice = { kind: 'info', text: `无法自动复制，已选中${label}，请按 Ctrl+C 复制。` }
    state.selectTargetKey = key
    state.focusTarget = key
    render()
    return
  }
  state.notice = { kind: 'info', text: `无法自动复制，请手动复制${label}。` }
  state.focusTarget = successFocusKey || ''
  render()
}
