import { request, sendWebhook } from './bridge.js'
import { load, save, persistent } from './storage.js'
import { mountApp } from './app.js'

const root = document.querySelector('#app')
const navigation = globalThis.navigator

mountApp({
  root,
  request,
  sendWebhook,
  load,
  save,
  persistent,
  navigatorRef: navigation,
}).catch(error => {
  if (!root) return
  const message = document.createElement('p')
  message.className = 'fb-loading fb-loading-error'
  message.setAttribute('role', 'alert')
  message.textContent = `无法启动问题反馈页面：${error instanceof Error ? error.message : '未知错误'}`
  root.replaceChildren(message)
})
