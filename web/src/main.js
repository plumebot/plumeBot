import { createApp } from 'vue'
import '@fontsource/cinzel/500.css'
import '@fontsource/cinzel/700.css'
import '@fontsource/cormorant-garamond/500-italic.css'
import './styles/main.css'
import App from './App.vue'
import { installInteractions } from './effects/interactions.js'

createApp(App).mount('#app')
installInteractions()

// 启动幕：圣环描金完成后淡出
const splash = document.getElementById('splash')
if (splash) {
  const born = Number(splash.dataset.born || 0)
  const wait = Math.max(0, 900 - (performance.now() - born))
  setTimeout(() => {
    splash.classList.add('done')
    setTimeout(() => splash.remove(), 900)
  }, wait)
}
