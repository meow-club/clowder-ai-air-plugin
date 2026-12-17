import assert from 'node:assert/strict'
import test from 'node:test'
import { mount } from '../../../scripts/tier1/browser.mjs'
import { addPhrase, createDefaultLibrary } from '../src/model.js'

const control = (frame, name) => frame.locator('[data-' + name + ']').first()
const text = '终审前请核对。\n<svg onload=alert(1)>'

test('opaque toolbar: category, edit, IME, keyboard, click and denied insertion', async (t) => {
  let allow = false
  const { frame, page, requests, errors } = await mount(t, 'quick-phrases', {
    width: 320,
    respond: () => ({ ok: allow }),
  })
  const find = (name) => control(frame, name)
  await find('manage-categories').click()
  await find('cat-add-input').fill('送审')
  await find('cat-add').click()
  await find('categories-back').click()
  await find('new-phrase').click()
  await find('phrase-category').selectOption({ label: '送审' })
  await find('phrase-text').fill('草案')
  await find('save-phrase').click()
  const search = find('search')
  await search.fill('送审')
  await find('phrase-edit').click()
  await find('phrase-text').fill(text)
  await find('save-phrase').click()
  await search.fill('没有这条短语')
  assert.equal(await frame.locator('[data-phrase-insert]').count(), 0)
  assert.equal(await frame.locator('#qp-list').count(), 1)
  await search.fill('终审')
  await search.dispatchEvent('keydown', { key: 'Enter', isComposing: true })
  await search.press('ArrowDown')
  assert.ok(await find('phrase-insert').evaluate((el) => el === document.activeElement))
  assert.deepEqual(await page.evaluate(() => window.calls), [])
  await page.keyboard.press('Enter')
  await frame.getByText(/未确认插入/).waitFor()
  allow = true
  await find('phrase-insert').click()
  await frame.getByText(/已插入到当前草稿/).waitFor()
  const calls = await page.evaluate(() => window.calls)
  assert.deepEqual(
    calls.map((m) => [m.intent, m.text]),
    Array(2).fill(['insertComposerText', text]),
  )
  assert.notEqual(calls[0].requestId, calls[1].requestId)
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
})

test('independent JSON backup, invalid import rollback, local reload and file import', async (t) => {
  const { frame, page, requests, errors } = await mount(t, 'quick-phrases', { standalone: true })
  const find = (name) => control(frame, name)
  await find('open-backup').click()
  const before = await find('export-text').inputValue()
  await find('import-text').fill('{')
  await find('import-action').click()
  assert.equal(await find('export-text').inputValue(), before)
  const config = JSON.parse(before)
  config.categories = [{ name: '核对', phrases: [text] }]
  await find('import-file').setInputFiles({
    name: 'example.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(config)),
  })
  await frame.getByText(/已读取「example/).waitFor()
  await find('import-action').click()
  await frame.getByText(/导入完成/).waitFor()
  const downloaded = page.waitForEvent('download')
  await frame.getByText('下载 JSON').click()
  const file = await downloaded
  assert.equal(file.suggestedFilename(), 'quick-phrases.json')
  const chunks = []
  for await (const chunk of await file.createReadStream()) chunks.push(chunk)
  assert.deepEqual(JSON.parse(Buffer.concat(chunks)), JSON.parse(await find('export-text').inputValue()))
  await page.reload()
  await find('search').fill('终审')
  assert.equal(await frame.locator('.qp-phrase-text').textContent(), text)
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
})

test('toolbar rejects text longer than the host UTF-16 limit', () => {
  const lib = createDefaultLibrary()
  assert.throws(() => addPhrase(lib, lib.categories[0].id, '😀'.repeat(4001)), /8000/)
})
