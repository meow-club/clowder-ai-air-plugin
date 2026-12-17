// No requests for extra host privileges. A sandbox without allow-same-origin
// cannot use Web Storage. Preserve this frame's session history when available
// and let the user transfer the JSON explicitly.
export function jsonStore(id) {
  const key = 'clowder.plugin.' + id + '.v1'
  let persistent = false
  try {
    localStorage.getItem(key)
    persistent = true
  } catch {
    /* opaque sandbox */
  }
  let session = history.state?.[key] ?? null
  async function load() {
    const value = persistent ? localStorage.getItem(key) : session
    return value == null ? null : JSON.parse(value)
  }
  async function save(value) {
    const json = JSON.stringify(value)
    if (persistent) localStorage.setItem(key, json)
    else {
      session = json
      try {
        history.replaceState({ [key]: json }, '')
      } catch {
        /* in-memory session */
      }
    }
  }
  return { persistent, load, save }
}

// W5 omits allow-downloads. Only the standalone library/ledger can create a
// local file. The frame always has a selectable, read-only JSON alternative.
export function downloadBackup(name, json) {
  if (window.parent !== window) return
  const url = URL.createObjectURL(new Blob([json], { type: 'application/json' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name + '.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
}
