import { chromium } from 'playwright-core'
import { readFile } from 'node:fs/promises'

const base = 'https://air.test'
const csp =
  "sandbox allow-scripts allow-forms; default-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:"

// No listener or external connection. Use the production build under W5's
// opaque-origin sandbox and route every request, including failed attempts.
export async function mount(
  t,
  id,
  {
    context = {},
    file,
    theme = 'light',
    width = 840,
    height = 640,
    standalone = false,
    respond,
    source,
  } = {},
) {
  const browser = await chromium.launch({
    executablePath:
      process.env.CHROME_PATH ||
      (process.platform === 'win32' ? 'C:/Program Files/Google/Chrome/Application/chrome.exe' : undefined),
    headless: true,
    args: ['--force-device-scale-factor=2'],
  })
  t.after(() => browser.close())
  const page = await browser.newPage({
    viewport: { width, height },
    colorScheme: theme,
    deviceScaleFactor: 2,
  })
  const html =
    source ?? (await readFile(new URL('../../plugins/' + id + '/dist/index.html', import.meta.url), 'utf8'))
  const requests = [],
    errors = []
  page.on('pageerror', (err) => errors.push(err.message))
  page.setDefaultTimeout(10000)
  const url = base + '/api/v1/plugins/' + id + '/surface/dist/index.html'
  await page.route('**/*', async (route) => {
    const target = route.request().url()
    if (target === base + '/')
      return route.fulfill({
        contentType: 'text/html',
        body: '<!doctype html><style>*{margin:0;border:0}html,body{height:100%}iframe{display:block;width:100%;height:100%}</style><iframe sandbox="allow-scripts allow-forms"></iframe>',
      })
    if (target === url)
      return route.fulfill({
        contentType: 'text/html',
        body: html,
        headers: standalone ? {} : { 'content-security-policy': csp, 'referrer-policy': 'no-referrer' },
      })
    requests.push(target)
    await route.abort()
  })
  if (standalone) {
    await page.goto(url)
    return { page, frame: page.mainFrame(), requests, errors }
  }
  await page.goto(base)
  if (respond) await page.exposeFunction('testReply', respond)
  await page.evaluate(
    ({ context, file, url }) => {
      const frame = document.querySelector('iframe')
      window.calls = []
      window.exportedBase64 = null
      window.context = context
      window.sourceFile = file
      window.addEventListener('message', async (e) => {
        if (e.source !== frame.contentWindow || e.origin !== 'null') return
        const m = e.data
        window.calls.push(m)
        const input = window.sourceFile
        if (input)
          window.context.file = {
            ...input,
            bytes: Uint8Array.from(atob(input.bytes), (c) => c.charCodeAt(0)).buffer,
          }
        if (m.intent === 'openWork') {
          let text = ''
          const bytes = new Uint8Array(m.bytes)
          for (let i = 0; i < bytes.length; i += 8192)
            text += String.fromCharCode(...bytes.subarray(i, i + 8192))
          window.exportedBase64 = btoa(text)
        }
        const data =
          m.intent === 'openWork' && window.workReply
            ? window.workReply
            : window.testReply
              ? await window.testReply(m)
              : {
                  ok: true,
                  result: m.intent === 'readScopedContext' ? window.context : { workId: 'new-version' },
                }
        if (data) e.source.postMessage({ requestId: m.requestId, ...data }, '*')
      })
      frame.src = url
    },
    { context, file, url },
  )
  const frame = page.frames().find((f) => f.parentFrame())
  await frame.waitForURL(url)
  await frame.locator('#app > *').first().waitFor({ state: 'attached' })
  return { page, frame, requests, errors }
}
