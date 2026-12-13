import { mount } from 'svelte'
import { installCSRFHeaderInterceptor } from './lib/api'
import { initTheme } from './lib/theme'
import App from './App.svelte'

initTheme()
installCSRFHeaderInterceptor()
mount(App, { target: document.getElementById('app')! })

if (typeof window !== 'undefined' && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {})
  })
}
