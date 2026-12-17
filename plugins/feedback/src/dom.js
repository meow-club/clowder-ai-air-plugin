// Tiny DOM builder with text-only children and no innerHTML / inline handlers.

export function h(tag, props = {}, ...children) {
  const el = document.createElement(tag)
  let value
  let hasValue = false
  for (const [key, raw] of Object.entries(props || {})) {
    if (raw == null || raw === false) continue
    if (key === 'class') {
      el.className = String(raw)
    } else if (key === 'text') {
      el.textContent = String(raw)
    } else if (key === 'on') {
      for (const [type, handler] of Object.entries(raw)) {
        if (typeof handler === 'function') el.addEventListener(type, handler)
      }
    } else if (key === 'value') {
      value = raw
      hasValue = true
    } else if (key === 'dataset') {
      for (const [dataKey, dataValue] of Object.entries(raw)) el.dataset[dataKey] = String(dataValue)
    } else if (key === 'disabled' || key === 'readOnly' || key === 'required' ||
               key === 'checked' || key === 'selected' || key === 'hidden' || key === 'multiple') {
      el[key] = Boolean(raw)
    } else {
      el.setAttribute(key, raw === true ? '' : String(raw))
    }
  }
  appendChildren(el, children)
  if (hasValue) el.value = value == null ? '' : String(value)
  return el
}

function appendChildren(el, children) {
  for (const child of children) {
    if (child == null || child === false || child === true) continue
    if (Array.isArray(child)) {
      appendChildren(el, child)
    } else if (child instanceof Node) {
      el.append(child)
    } else {
      el.append(document.createTextNode(String(child)))
    }
  }
}
