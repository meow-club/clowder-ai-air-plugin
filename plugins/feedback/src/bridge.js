import { bridge } from '../../../scripts/tier1/bridge.js'
export const request = bridge('readScopedContext')

// Only an explicit, reviewed submission may reach this boundary. No cookies,
// URL credentials, private address literals, redirects or background retries.
export async function sendWebhook(url, payload, id) {
  if (window.parent !== window) throw new Error('请在独立页面使用 Webhook。')
  const dest = new URL(url)
  if (dest.protocol !== 'https:' || dest.username || dest.password || dest.port ||
      dest.search || dest.hash || /[\\\s]/.test(url) ||
      !/^(?:[a-z0-9-]+\.)+[a-z]{2,}$/i.test(dest.hostname) ||
      /\.(local|internal|lan|localhost|home|arpa)$/i.test(dest.hostname))
    throw new Error('请使用不含凭据和参数的 HTTPS 公网地址。')
  const result = await fetch(dest, {
    method:'POST', credentials:'omit', redirect:'error', referrerPolicy:'no-referrer',
    cache:'no-store', signal:AbortSignal.timeout(15000),
    headers:{'Content-Type':'application/json','Idempotency-Key':id},
    body:JSON.stringify(payload),
  })
  if (!result.ok) throw new Error('提交失败，HTTP '+result.status)
}
