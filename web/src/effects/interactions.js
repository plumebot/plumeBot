// 全局委托式交互：无需改动各 tab 模板，所有新旧元素自动获得动效。
//  - 卡片聚光：指针位置写入 --mx/--my，CSS 画出跟随指针的鎏金边光
//  - 轻量 3D 倾斜：.tilt / .sys-box / .sum-card / .auth-card 写入 --rx/--ry
//  - 按钮涟漪 + 主按钮迸发星屑
//  - 空白处双击：炸开一簇羽毛
//  - 彩蛋：Konami 秘籍 或 直接键入 “seraph” → 羽落风暴
import { burst, rapture } from '../composables/useCelestial.js'

const SPOT = '.card, .sys-box, .sum-card, .topbar, .auth-card, .side-user, .oracle'
const TILT = '.tilt, .sys-box, .sum-card, .auth-card'
const KONAMI = ['arrowup', 'arrowup', 'arrowdown', 'arrowdown', 'arrowleft', 'arrowright', 'arrowleft', 'arrowright', 'b', 'a']

export function installInteractions() {
  let pending = null
  let raf = 0
  let tilted = null

  function flush() {
    raf = 0
    const e = pending
    if (!e || !e.target || !e.target.closest) return
    const spot = e.target.closest(SPOT)
    if (spot) {
      const r = spot.getBoundingClientRect()
      spot.style.setProperty('--mx', (e.clientX - r.left).toFixed(0) + 'px')
      spot.style.setProperty('--my', (e.clientY - r.top).toFixed(0) + 'px')
    }
    const t = e.target.closest(TILT)
    if (tilted && tilted !== t) {
      tilted.style.setProperty('--rx', '0deg')
      tilted.style.setProperty('--ry', '0deg')
      tilted.classList.remove('is-tilting')
    }
    tilted = t
    if (t && document.documentElement.dataset.fx === 'full') {
      const r = t.getBoundingClientRect()
      const k = t.classList.contains('auth-card') ? 3 : 7
      const px = (e.clientX - r.left) / r.width - 0.5
      const py = (e.clientY - r.top) / r.height - 0.5
      t.style.setProperty('--rx', (-py * k).toFixed(2) + 'deg')
      t.style.setProperty('--ry', (px * k).toFixed(2) + 'deg')
      t.classList.add('is-tilting')
    }
  }

  document.addEventListener('pointermove', (e) => {
    if (e.pointerType && e.pointerType !== 'mouse') return
    pending = e
    if (!raf) raf = requestAnimationFrame(flush)
  }, { passive: true })

  document.addEventListener('pointerdown', (e) => {
    const b = e.target.closest && e.target.closest('button')
    if (!b || b.disabled) return
    const r = b.getBoundingClientRect()
    const wrap = document.createElement('span')
    wrap.className = 'ripple'
    const dot = document.createElement('i')
    const d = Math.max(r.width, r.height) * 2.4
    dot.style.left = (e.clientX - r.left) + 'px'
    dot.style.top = (e.clientY - r.top) + 'px'
    dot.style.width = dot.style.height = d + 'px'
    wrap.appendChild(dot)
    b.appendChild(wrap)
    dot.addEventListener('animationend', () => wrap.remove(), { once: true })
    setTimeout(() => wrap.remove(), 1200)
    if (!b.classList.contains('gray') && !b.classList.contains('nav-toggle') && !b.classList.contains('danger')) {
      burst(e.clientX, e.clientY, 4, 'spark')
    }
  }, { passive: true })

  document.addEventListener('dblclick', (e) => {
    if (e.target.closest && e.target.closest('input, textarea, select, button, a, table, .chat, #app-bar, .log-row, pre, .oracle')) return
    burst(e.clientX, e.clientY, 12)
  })

  let ki = 0
  let typed = ''
  document.addEventListener('keydown', (e) => {
    const k = (e.key || '').toLowerCase()
    ki = k === KONAMI[ki] ? ki + 1 : (k === KONAMI[0] ? 1 : 0)
    if (ki === KONAMI.length) {
      ki = 0
      rapture()
    }
    const tag = (e.target && e.target.tagName) || ''
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return
    if (k.length === 1) {
      typed = (typed + k).slice(-6)
      if (typed === 'seraph') {
        typed = ''
        rapture()
      }
    }
  })
}
