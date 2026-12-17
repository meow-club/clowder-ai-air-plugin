import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { mount } from '../tier1/browser.mjs'

const read = (name) => readFile(new URL('../tier1/' + name + '.js', import.meta.url), 'utf8')
const source =
  '<div id="app"><output>pending</output></div><script>' +
  ((await read('bridge')) + (await read('storage'))).replaceAll('export function', 'function') +
  'window.api = { request:bridge("readScopedContext"), store:jsonStore("mock") }</script>'

test('opaque iframe validates origin, source, request ID and allowlisted intent', async (t) => {
  const { frame, page, errors, requests } = await mount(t, 'mock', { source, respond: () => null })
  assert.equal(await frame.evaluate(() => window.origin), 'null')
  assert.equal(await frame.evaluate(() => window.api.request('openWork').catch(() => true)), true)
  await frame.evaluate(() => {
    window.api.request('readScopedContext').then((data) => (document.querySelector('output').value = data))
  })
  await page.waitForFunction(() => window.calls.length === 1)
  const id = await page.evaluate(() => window.calls[0].requestId)
  await frame.evaluate((id) => {
    const data = { requestId: id, ok: true, result: 'forged' }
    dispatchEvent(new MessageEvent('message', { source: parent, origin: 'https://foreign.test', data }))
    dispatchEvent(new MessageEvent('message', { source: window, origin: location.origin, data }))
    dispatchEvent(
      new MessageEvent('message', {
        source: parent,
        origin: location.origin,
        data: { ...data, requestId: id + '-old' },
      }),
    )
  }, id)
  await page.evaluate(
    (id) =>
      document
        .querySelector('iframe')
        .contentWindow.postMessage({ requestId: id, ok: true, result: 'accepted' }, '*'),
    id,
  )
  await frame.waitForFunction(() => document.querySelector('output').value !== 'pending')
  assert.equal(await frame.locator('output').innerText(), 'accepted')
  assert.deepEqual(errors, [])
  assert.deepEqual(requests, [])
})

test('storage supports JSON round-trip and distinguishes opaque session from durable origin', async (t) => {
  for (const standalone of [true, false]) {
    const { frame } = await mount(t, 'mock', { source, standalone })
    assert.equal(await frame.evaluate(() => window.api.store.persistent), standalone)
    await frame.evaluate(() => window.api.store.save({ text: '保留\n换行' }))
    if (standalone) await frame.page().reload()
    assert.deepEqual(await frame.evaluate(() => window.api.store.load()), { text: '保留\n换行' })
  }
})
