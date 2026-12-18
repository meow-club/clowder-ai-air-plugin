import Ajv from 'ajv'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'

// The least-privilege subset of Contract A needed by these extension surfaces.
// Reject sidecars, hooks, additional entry points and unrelated capabilities.
export function checkPlugin(url, id, slot) {
  const read = (path) => readFileSync(new URL('../' + path, url), 'utf8')
  const m = JSON.parse(read('clowder-plugin.json'))
  const type = slot ? 'uiSlots' : 'contentProviders'
  const capability = slot ? 'ui-slot' : 'content-provider'
  const names = { type: 'string', minLength: 1, maxLength: 100 }
  const surface = {
    title: names,
    entry: { const: 'dist/index.html' },
    ...(slot
      ? { slot: { const: slot } }
      : {
          extensions: {
            type: 'array',
            minItems: 3,
            maxItems: 3,
            uniqueItems: true,
            items: { enum: ['.docx', '.pptx', '.xlsx'] },
          },
        }),
  }
  const object = (properties) => ({
    type: 'object',
    additionalProperties: false,
    properties,
    required: Object.keys(properties),
  })
  const properties = {
    schemaVersion: { const: 2 },
    id: { const: id },
    kind: { const: 'extension' },
    version: { type: 'string', pattern: '^\\d+\\.\\d+\\.\\d+$' },
    name: names,
    description: names,
    capabilities: { const: [capability] },
    [type]: { type: 'array', minItems: 1, maxItems: 1, items: object(surface) },
  }
  const validate = new Ajv({ strict: true }).compile(object(properties))
  assert.ok(validate(m), JSON.stringify(validate.errors))
  for (const patch of [
    { schemaVersion: 1 },
    { hooks: ['turn.after'] },
    { capabilities: ['mcp-server'] },
    { [type]: [{ ...m[type][0], entry: '../other/index.html' }] },
  ]) {
    assert.equal(validate({ ...m, ...patch }), false)
  }
  const entries = JSON.parse(read('../../clowder-plugins.json')).plugins.filter((p) => p.id === id)
  assert.deepEqual(entries, [{ id, path: 'plugins/' + id, name: m.name, description: m.description }])
  const html = read(m[type][0].entry).replace(/\r\n/g, '\n')
  assert.doesNotMatch(html, /<script[^>]+src=|<link\b|<iframe\b/i)
  const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)]
  assert.equal(scripts.length, 1)
  assert.ok(
    html.includes("script-src 'sha256-" + createHash('sha256').update(scripts[0][1]).digest('base64') + "'"),
  )
  assert.ok(html.includes("default-src 'none'"))
}
