import { jsonStore } from '../../../scripts/tier1/storage.js'

// Keep a separate store id so an old standalone v1 ledger under
// clowder.plugin.feedback.v1 is preserved untouched.
export const store = jsonStore('feedback-v2')

export const LEGACY_KEY = 'clowder.plugin.feedback.v1'

export function hasLegacyStore() {
  if (typeof window === 'undefined' || window.parent !== window) return false
  try {
    return window.localStorage.getItem(LEGACY_KEY) !== null
  } catch {
    return false
  }
}
