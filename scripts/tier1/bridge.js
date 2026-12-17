// W5 serves the isolated HTML through the host. Never inspect parent DOM or
// credentials. The child has an opaque origin; the parent does not.
export function bridge(...allowed) {
  return function request(intent, fields = {}) {
    if (!allowed.includes(intent) || window.parent === window)
      return Promise.reject(new Error('请在 Clowder 中打开插件。'))
    const host =
      location.origin !== 'null'
        ? location.origin
        : document.referrer
          ? new URL(document.referrer).origin
          : null
    if (!host || host === 'null') return Promise.reject(new Error('无法确认宿主来源。'))
    const requestId = Array.from(crypto.getRandomValues(new Uint32Array(4)), (n) => n.toString(16)).join('-')
    return new Promise((resolve, reject) => {
      const finish = (ok, result) => {
        clearTimeout(timer)
        window.removeEventListener('message', receive)
        if (ok) resolve(result)
        else reject(new Error(result))
      }
      function receive(event) {
        const data = event.data
        if (
          event.source !== window.parent ||
          event.origin !== host ||
          data?.requestId !== requestId ||
          typeof data.ok !== 'boolean'
        )
          return
        finish(data.ok, data.ok ? data.result : '宿主未批准操作，请检查权限后重试。')
      }
      const timer = setTimeout(
        () => finish(false, '宿主响应超时，请稍后再试。'),
        intent === 'openWork' ? 120000 : 12000,
      )
      window.addEventListener('message', receive)
      try {
        window.parent.postMessage({ ...fields, intent, requestId }, host)
      } catch {
        finish(false, '宿主通信失败，请重新打开插件。')
      }
    })
  }
}

const preference = matchMedia('(prefers-color-scheme: dark)')
function applyTheme() {
  const params = new URLSearchParams(location.search)
  const theme = params.get('theme')
  document.documentElement.dataset.theme = ['light', 'dark'].includes(theme)
    ? theme
    : preference.matches
      ? 'dark'
      : 'light'
  if (params.get('uiStyle') === 'catcafe') document.documentElement.dataset.uiStyle = 'catcafe'
}
applyTheme()
preference.addEventListener('change', applyTheme)
