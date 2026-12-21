import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { validateManifest } from '../discover.mjs'

test('v2 discovery never invents an ACP capability or accepts unsafe entry paths', () => {
  for (const id of ['quick-phrases', 'genoffice']) {
    const url = new URL('../../plugins/' + id + '/clowder-plugin.json', import.meta.url)
    const m = JSON.parse(readFileSync(url, 'utf8'))
    const parsed = validateManifest(m)
    assert.equal(parsed.kind, 'extension')
    assert.equal(parsed.version, '1.0.1')
    assert.equal(parsed.icon, 'assets/icon.png')
    assert.equal(parsed.color, id === 'genoffice' ? '#2563EB' : '#0F766E')
    assert.deepEqual(parsed.capabilities, m.capabilities)
    assert.equal(validateManifest({ ...m, capabilities: [] }), null)
    assert.equal(validateManifest({ ...m, permissions: {} }), null)
    assert.equal(validateManifest({ ...m, mcpServers: [{}] }), null)
    if (m.contentProviders) {
      const bad = structuredClone(m)
      bad.contentProviders[0].extensions.push('.docx')
      assert.equal(validateManifest(bad), null)
    }
    for (const entry of ['../evil.html', 'https://invalid/', '/a.html', 'a.js', '%2e%2e/evil.html']) {
      const bad = structuredClone(m)
      ;(bad.uiSlots ?? bad.contentProviders)[0].entry = entry
      assert.equal(validateManifest(bad), null)
    }
  }
  assert.equal(validateManifest({ id: 'test', name: 'Test', schemaVersion: 2 }), null)
  const hcloud = JSON.parse(readFileSync(new URL('../../plugins/hcloud/clowder-plugin.json', import.meta.url), 'utf8'))
  const parsedHcloud = validateManifest(hcloud)
  assert.equal(parsedHcloud.kind, 'extension')
  assert.equal(parsedHcloud.hasHook, true)
  assert.deepEqual(parsedHcloud.capabilities, ['技能包', '工具生命周期'])
  assert.equal(validateManifest({ ...hcloud, skills: ['../escape'] }), null)
  assert.equal(validateManifest({ ...hcloud, hook: { command: ['node', 'x.mjs'], actions: ['unknown_action'] } }), null)
  const cli = { id: 'test', name: 'Test', binary: { name: 'cli' } }
  assert.equal(validateManifest(cli).kind, 'cli-harness')
  assert.equal(validateManifest({ ...cli, schemaVersion: 3 }), null)
})
