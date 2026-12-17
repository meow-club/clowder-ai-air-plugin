import assert from 'node:assert/strict'
import test from 'node:test'
import { mount } from '../../../scripts/tier1/browser.mjs'

const control = (frame, key) => frame.locator('[data-focus-key="' + key + '"]')
async function fill(frame) {
  await frame.locator('#fb-title').fill('工作表切换失败')
  await frame
    .locator('#fb-description')
    .fill('切到明细页后返回时无数据。\nAuthorization: Bearer fake-secret-0123456789')
}

test('sandbox collects on demand and records a GitHub receipt only after user confirmation', async (t) => {
  const { frame, page, errors, requests } = await mount(t, 'feedback', {
    width: 430,
    context: { topicId: 'private-topic', token: 'private-token', appVersion: '2.1.5' },
  })
  assert.equal(await frame.locator('#fb-webhook-url').count(), 0)
  assert.deepEqual(await page.evaluate(() => window.calls), [])
  await fill(frame)
  await control(frame, 'collect-env').click()
  await frame.getByText('2.1.5', { exact: false }).first().waitFor()
  assert.deepEqual(await page.evaluate(() => window.calls.map((x) => x.intent)), ['readScopedContext'])
  await control(frame, 'save-draft').click()
  await frame.locator('#fb-owner').fill('example')
  await frame.locator('#fb-repo').fill('issues')
  await control(frame, 'preview-github').click()
  await control(frame, 'confirm-github').click()
  const link = new URL(await frame.locator('#fb-github-link').inputValue())
  assert.equal(link.origin + link.pathname, 'https://github.com/example/issues/issues/new')
  assert.doesNotMatch(link.searchParams.get('body'), /private-topic|private-token|fake-secret/)
  await frame.locator('#fb-issue-url').fill('https://github.com/example/issues/issues/18')
  await control(frame, 'backfill-issue').click()
  await frame.locator('#fb-tab-history').click()
  assert.match(await frame.locator('#fb-panel-history').innerText(), /已提交/)
  await control(frame, 'open-export').click()
  const data = JSON.parse(await frame.locator('#fb-export-json').inputValue())
  assert.equal(data.records.length, 1)
  assert.equal(data.records[0].github.issueUrl, 'https://github.com/example/issues/issues/18')
  assert.doesNotMatch(JSON.stringify(data), /private-topic|private-token/)
  assert.deepEqual(errors, [])
  assert.deepEqual(requests, [])
})

test('standalone stores a local draft across reload and never automatically contacts a target', async (t) => {
  const { frame, page, errors, requests } = await mount(t, 'feedback', { standalone: true, theme: 'dark' })
  await fill(frame)
  await control(frame, 'save-draft').click()
  await page.reload()
  await frame.locator('#fb-tab-history').click()
  assert.match(await frame.locator('#fb-panel-history').innerText(), /工作表切换失败/)
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
})

test('standalone webhook requires a fresh preview and explicit click, sends once without credentials', async (t) => {
  const { frame, page, requests, errors } = await mount(t, 'feedback', { standalone: true })
  const sent = []
  await page.route('https://feedback.example.com/report', async (route) => {
    const req = route.request()
    if (req.method() === 'POST') sent.push({ headers: await req.allHeaders(), body: req.postDataJSON() })
    return route.fulfill({
      status: 204,
      headers: {
        'Access-Control-Allow-Origin': '*',
        'Access-Control-Allow-Headers': 'Idempotency-Key, Content-Type',
        'Access-Control-Allow-Methods': 'POST',
      },
    })
  })
  await fill(frame)
  await frame.locator('#fb-webhook-url').fill('https://feedback.example.com/report')
  await control(frame, 'preview-webhook').click()
  assert.equal(sent.length, 0)
  await frame.locator('#fb-title').fill('变更后的问题')
  await control(frame, 'confirm-webhook').click()
  assert.equal(sent.length, 0)
  await control(frame, 'preview-webhook').click()
  await control(frame, 'confirm-webhook').click()
  await frame.locator('.fb-notice.is-success').waitFor()
  assert.equal(sent.length, 1)
  assert.equal(sent[0].headers['idempotency-key'], sent[0].body.id)
  assert.equal(sent[0].headers.cookie, undefined)
  assert.equal(sent[0].headers.referer, undefined)
  assert.doesNotMatch(JSON.stringify(sent[0].body), /fake-secret|feedback\.example\.com/)
  assert.equal(await control(frame, 'preview-webhook').isDisabled(), true)
  await page.reload()
  assert.equal(sent.length, 1)
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
})
