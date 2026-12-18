import assert from 'node:assert/strict'
import test from 'node:test'
import { mount } from '../../../scripts/tier1/browser.mjs'

const waitReady = (frame) => frame.locator('#fb-title').waitFor({ state: 'visible' })

async function fill(frame, title, description) {
  await frame.locator('#fb-title').fill(title)
  await frame.locator('#fb-description').fill(description)
}

async function contrastRatio(locator) {
  return locator.evaluate((el) => {
    const parse = (value) => {
      const match = value.match(/rgba?\(([^)]+)\)/)
      if (!match) return null
      const parts = match[1].split(',').map(Number)
      return [parts[0], parts[1], parts[2], parts.length > 3 ? parts[3] : 1]
    }
    const channel = (value) => {
      const v = value / 255
      return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
    }
    const luminance = ([r, g, b]) => 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
    const background = (start) => {
      let node = start
      while (node) {
        const color = parse(getComputedStyle(node).backgroundColor)
        if (color && color[3] > 0) return color
        node = node.parentElement
      }
      return [255, 255, 255, 1]
    }
    const fg = parse(getComputedStyle(el).color)
    const bg = background(el)
    const light = Math.max(luminance(fg), luminance(bg))
    const dark = Math.min(luminance(fg), luminance(bg))
    return (light + 0.05) / (dark + 0.05)
  })
}

test('auto host summary keeps only allowed fields, respects checkbox removal and remembers it', async (t) => {
  const context = {
    hostVersion: '1.2.3',
    os: 'win32',
    topicId: 'private-topic',
    token: 'private-token',
    appVersion: '9.9.9',
    project: 'C:\\Users\\alice',
  }
  const { frame, page, errors, requests } = await mount(t, 'feedback', { width: 430, context })
  await waitReady(frame)
  await frame.locator('#fb-env-hostVersion').waitFor({ state: 'attached' })
  assert.equal(await frame.locator('#fb-env-hostVersion').isChecked(), true)
  assert.equal(await frame.locator('.fb-hint:visible').count(), 0)
  assert.match(await frame.locator('#fb-env-list').innerText(), /1\.2\.3/)
  assert.match(await frame.locator('#fb-env-list').innerText(), /Windows/)

  const bodyText = await frame.locator('body').innerText()
  assert.doesNotMatch(bodyText, /private-topic|private-token|9\.9\.9|Users\\alice/)
  const intents = await page.evaluate(() => window.calls.map(call => call.intent))
  assert.ok(intents.includes('readScopedContext'))

  await frame.locator('#fb-env-hostVersion').uncheck()
  await fill(frame, '摘要测试', '验证摘要勾选。')
  await frame.locator('[data-focus-key="generate-link"]').click()
  const link = new URL(await frame.locator('#fb-github-link').inputValue())
  assert.equal(link.pathname, '/meow-club/clowder-ai-air/issues/new')
  assert.doesNotMatch(link.searchParams.get('body'), /1\.2\.3/)
  assert.match(link.searchParams.get('body'), /- 系统：Windows/)

  await page.waitForFunction(() => typeof window.pluginState === 'string' && window.pluginState.includes('envChoices'))
  const saved = await page.evaluate(() => JSON.parse(window.pluginState))
  assert.equal(saved.envChoices.hostVersion, false)

  await page.reload()
  const reloaded = page.frames().find(f => f.parentFrame())
  await waitReady(reloaded)
  await reloaded.locator('#fb-env-hostVersion').waitFor({ state: 'attached' })
  assert.equal(await reloaded.locator('#fb-env-hostVersion').isChecked(), false)
  await fill(reloaded, '摘要测试', '验证摘要勾选。')
  await reloaded.locator('[data-focus-key="generate-link"]').click()
  const second = new URL(await reloaded.locator('#fb-github-link').inputValue())
  assert.doesNotMatch(second.searchParams.get('body'), /1\.2\.3/)
  assert.deepEqual(errors, [])
  assert.deepEqual(requests, [])
})

test('link and Markdown are encoded from redacted content; copy fallback selects readonly output', async (t) => {
  const { frame, page, errors, requests } = await mount(t, 'feedback', { width: 320 })
  await waitReady(frame)
  await frame.locator('#fb-type').selectOption('suggestion')
  await fill(
    frame,
    '登录失败 foo@example.com',
    'Authorization: Bearer fake-secret-0123456789\n路径 C:\\Users\\alice\\secret.txt'
  )

  await frame.locator('[data-focus-key="generate-link"]').click()
  const urlText = await frame.locator('#fb-github-link').inputValue()
  const link = new URL(urlText)
  assert.equal(link.origin + link.pathname, 'https://github.com/meow-club/clowder-ai-air/issues/new')
  assert.match(link.searchParams.get('title'), /^\[体验建议\]/)
  assert.doesNotMatch(link.searchParams.get('title'), /foo@example\.com/)
  assert.doesNotMatch(link.searchParams.get('body'), /fake-secret|alice|foo@example\.com/)
  assert.match(link.searchParams.get('body'), /环境摘要/)
  assert.notEqual(await frame.locator('#fb-markdown').getAttribute('readonly'), null)
  assert.notEqual(await frame.locator('#fb-github-link').getAttribute('readonly'), null)
  const markdown = await frame.locator('#fb-markdown').inputValue()
  assert.doesNotMatch(markdown, /fake-secret|alice|foo@example\.com/)
  assert.match(markdown, /### 环境摘要/)

  const pageUrl = page.url()
  assert.equal(await frame.locator('#fb-record-list li').count(), 0)
  const saved = await page.waitForFunction(() => typeof window.pluginState === 'string')
  assert.equal((await page.evaluate(() => JSON.parse(window.pluginState))).records.length, 0)
  void saved
  assert.equal(page.url(), pageUrl)
  assert.deepEqual(requests, [])

  await frame.evaluate(() => {
    try {
      Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })
    } catch {
      /* ignore */
    }
  })
  await frame.locator('[data-focus-key="copy-markdown"]').click()
  await frame.locator('#fb-markdown').waitFor({ state: 'visible' })
  const selection = await frame.locator('#fb-markdown').evaluate(el => ({
    start: el.selectionStart,
    end: el.selectionEnd,
    length: el.value.length,
  }))
  assert.equal(selection.start, 0)
  assert.equal(selection.end, selection.length)
  assert.ok(selection.length > 0)
  assert.match(await frame.locator('#fb-notice').innerText(), /手动复制|选中/)

  const overflow = await frame.locator('html').evaluate(el => el.scrollWidth <= el.clientWidth + 1)
  assert.equal(overflow, true)
  assert.deepEqual(errors, [])
})

test('submission records require explicit marking or a valid issue link', async (t) => {
  const { frame, page, errors, requests } = await mount(t, 'feedback', { width: 640 })
  await waitReady(frame)
  await fill(frame, '导入失败', '点击导入后没有反应。')
  await frame.locator('[data-focus-key="generate-link"]').click()
  await frame.locator('[data-focus-key="copy-markdown"]').click()
  assert.equal(await frame.locator('#fb-record-list li').count(), 0)

  await frame.locator('[data-focus-key="mark-submitted"]').click()
  await frame.locator('#fb-record-list li').first().waitFor()
  assert.equal(await frame.locator('#fb-record-list li').count(), 1)
  assert.equal(await frame.locator('#fb-title').inputValue(), '导入失败')
  assert.match(await frame.locator('#fb-record-list').innerText(), /导入失败/)

  await frame.locator('#fb-issue-url').fill('https://github.com/other/repo/issues/3')
  await frame.locator('[data-focus-key="backfill-issue"]').click()
  await frame.locator('#fb-issue-error').waitFor({ state: 'visible' })
  assert.equal(await frame.locator('#fb-record-list li').count(), 1)
  assert.equal(
    await frame.locator('#fb-issue-url').inputValue(),
    'https://github.com/other/repo/issues/3'
  )

  await frame.locator('#fb-issue-url').fill('https://github.com/meow-club/clowder-ai-air/issues/42/')
  await frame.locator('[data-focus-key="backfill-issue"]').click()
  await frame.waitForFunction(() => document.querySelectorAll('#fb-record-list li').length === 2)
  assert.match(
    await frame.locator('#fb-record-list li').first().innerText(),
    /https:\/\/github\.com\/meow-club\/clowder-ai-air\/issues\/42/
  )
  assert.equal(await frame.locator('#fb-issue-url').inputValue(), '')
  await page.waitForFunction(() => {
    try {
      return JSON.parse(window.pluginState).records.length === 2
    } catch {
      return false
    }
  })
  const state = await page.evaluate(() => JSON.parse(window.pluginState))
  assert.equal(state.records[0].issueUrl, 'https://github.com/meow-club/clowder-ai-air/issues/42')
  assert.deepEqual(errors, [])
  assert.deepEqual(requests, [])
})

test('draft restores after reload in host and standalone preserves a legacy v1 store', async (t) => {
  const host = await mount(t, 'feedback', { width: 600 })
  await waitReady(host.frame)
  await host.frame.locator('#fb-type').selectOption('performance')
  await fill(host.frame, '切换页面变慢', '长列表切换明显卡顿。')
  await host.page.waitForFunction(() => typeof window.pluginState === 'string' && window.pluginState.includes('切换页面变慢'))
  await host.page.reload()
  const restored = host.page.frames().find(f => f.parentFrame())
  await waitReady(restored)
  assert.equal(await restored.locator('#fb-type').inputValue(), 'performance')
  assert.equal(await restored.locator('#fb-title').inputValue(), '切换页面变慢')
  assert.equal(await restored.locator('#fb-description').inputValue(), '长列表切换明显卡顿。')
  assert.deepEqual(host.errors, [])

  const standalone = await mount(t, 'feedback', { standalone: true, width: 360 })
  await waitReady(standalone.frame)
  const legacy = JSON.stringify({ schemaVersion: 1, editorId: 'old', records: [{ id: 'old', title: '旧版记录' }] })
  await standalone.page.evaluate(value => localStorage.setItem('clowder.plugin.feedback.v1', value), legacy)
  await standalone.page.reload()
  await waitReady(standalone.page.mainFrame())
  assert.match(await standalone.page.locator('body').innerText(), /旧版/)
  await fill(standalone.page.mainFrame(), '独立页草稿', '关闭后可以恢复。')
  await standalone.page.waitForFunction(() => {
    try {
      return localStorage.getItem('clowder.plugin.feedback-v2.v1')?.includes('独立页草稿')
    } catch {
      return false
    }
  })
  assert.equal(
    await standalone.page.evaluate(() => localStorage.getItem('clowder.plugin.feedback.v1')),
    legacy
  )
  await standalone.page.reload()
  await waitReady(standalone.page.mainFrame())
  assert.equal(await standalone.page.locator('#fb-title').inputValue(), '独立页草稿')
  assert.equal(await standalone.page.locator('#fb-description').inputValue(), '关闭后可以恢复。')
  assert.deepEqual(standalone.errors, [])
  assert.deepEqual(standalone.requests, [])
})

test('write failure keeps input and shows an error until retry succeeds', async (t) => {
  let failWrites = true
  const respond = (message) => {
    if (message.intent === 'writePluginState' && failWrites) return { ok: false, result: '磁盘已满' }
    return undefined
  }
  const { frame, page, errors, requests } = await mount(t, 'feedback', { respond })
  await waitReady(frame)
  await frame.locator('#fb-title').fill('不会丢失')
  await frame.locator('#fb-description').fill('保留这段输入')
  await frame.waitForFunction(() => document.querySelector('#fb-save-status')?.dataset.state === 'error')
  assert.notEqual(await frame.locator('#fb-save-status').innerText(), '已保存')
  assert.equal(await frame.locator('#fb-title').inputValue(), '不会丢失')
  assert.equal(await frame.locator('#fb-description').inputValue(), '保留这段输入')
  assert.equal(await page.evaluate(() => window.pluginState), null)

  failWrites = false
  await frame.locator('[data-focus-key="retry-save"]').click()
  await frame.waitForFunction(() => document.querySelector('#fb-save-status')?.dataset.state === 'saved')
  assert.equal(await frame.locator('#fb-title').inputValue(), '不会丢失')
  const saved = await page.evaluate(() => JSON.parse(window.pluginState))
  assert.equal(saved.draft.title, '不会丢失')
  assert.equal(saved.draft.description, '保留这段输入')
  assert.deepEqual(errors, [])
  assert.deepEqual(requests, [])
})

test('load failure blocks overwrite and only the explicit unsupported reply falls back to memory', async (t) => {
  const denied = await mount(t, 'feedback', {
    respond: message => message.intent === 'readPluginState'
      ? { ok: false, result: '读取被拒绝' }
      : undefined,
  })
  await denied.frame.locator('.fb-load-error').waitFor({ state: 'visible' })
  assert.equal(await denied.frame.locator('#fb-title').count(), 0)
  const deniedCalls = await denied.page.evaluate(() => window.calls.map(call => call.intent))
  assert.equal(deniedCalls.includes('writePluginState'), false)
  assert.equal(await denied.page.evaluate(() => window.pluginState), null)
  assert.deepEqual(denied.errors, [])

  const legacyHost = await mount(t, 'feedback', {
    respond: message => message.intent === 'readPluginState' || message.intent === 'writePluginState'
      ? { ok: false, result: '不支持的操作' }
      : undefined,
  })
  await waitReady(legacyHost.frame)
  await legacyHost.frame.locator('.fb-hint').filter({ hasText: '草稿' }).waitFor({ state: 'visible' })
  await legacyHost.frame.locator('#fb-title').fill('旧宿主输入')
  await legacyHost.frame.waitForFunction(() => document.querySelector('#fb-save-status')?.dataset.state === 'session')
  assert.equal(await legacyHost.frame.locator('#fb-title').inputValue(), '旧宿主输入')
  assert.equal((await legacyHost.frame.locator('#fb-save-status').innerText()).trim(), '')
  assert.equal(await legacyHost.page.evaluate(() => window.pluginState), null)
  assert.deepEqual(legacyHost.errors, [])
})

test('empty and legacy-hint text keep at least 4.5:1 contrast in light and dark themes', async (t) => {
  for (const theme of ['light', 'dark']) {
    const { frame, errors } = await mount(t, 'feedback', {
      theme,
      respond: message => message.intent === 'readPluginState' || message.intent === 'writePluginState'
        ? { ok: false, result: '不支持的操作' }
        : undefined,
    })
    await waitReady(frame)
    await frame.locator('.fb-hint').filter({ hasText: '草稿' }).waitFor({ state: 'visible' })
    assert.ok((await contrastRatio(frame.locator('.fb-hint'))) >= 4.5, `${theme} .fb-hint contrast`)
    assert.ok((await contrastRatio(frame.locator('#fb-records-empty'))) >= 4.5, `${theme} .fb-empty contrast`)
    assert.deepEqual(errors, [])
  }
})
