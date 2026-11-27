// 天穹状态：昼夜相位（随本地时间自动流转，可手动覆盖）+ 特效强度。
// 相位与强度挂到 <html data-phase / data-theme / data-fx>，CSS 与各特效引擎共同读取。
import { computed, ref, watch } from 'vue'

const PHASE_KEY = 'plumebot_phase'
const FX_KEY = 'plumebot_fx'

export const PHASES = ['dawn', 'day', 'dusk', 'night']
export const PHASE_META = {
  dawn: { name: '晨曦', latin: 'AURORA', glyph: '☼' },
  day: { name: '白昼', latin: 'LUX', glyph: '☀' },
  dusk: { name: '黄昏', latin: 'VESPER', glyph: '☾' },
  night: { name: '夜幕', latin: 'NOCTURNE', glyph: '✦' },
}
export const FX_LEVELS = ['full', 'soft', 'off']
export const FX_META = {
  full: '圣光 · 全开',
  soft: '圣光 · 柔和',
  off: '圣光 · 静谧',
}

// 着色器调色板：[天顶, 地平线, 云, 光]（线性近似 sRGB 0-1）
export const PALETTES = {
  dawn: [[0.99, 0.90, 0.86], [0.96, 0.86, 0.93], [1.0, 0.96, 0.92], [1.0, 0.80, 0.62]],
  day: [[0.96, 0.96, 1.0], [0.93, 0.92, 0.99], [1.0, 1.0, 1.0], [1.0, 0.88, 0.62]],
  dusk: [[0.98, 0.84, 0.74], [0.80, 0.74, 0.94], [1.0, 0.90, 0.84], [1.0, 0.66, 0.40]],
  night: [[0.07, 0.08, 0.17], [0.03, 0.035, 0.09], [0.20, 0.20, 0.38], [0.95, 0.80, 0.52]],
}

function phaseByClock(d = new Date()) {
  const h = d.getHours() + d.getMinutes() / 60
  if (h >= 5 && h < 8) return 'dawn'
  if (h >= 8 && h < 17) return 'day'
  if (h >= 17 && h < 19.5) return 'dusk'
  return 'night'
}

const reduceMotion = typeof window !== 'undefined' && window.matchMedia
  ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
  : false

const override = ref(localStorage.getItem(PHASE_KEY) || 'auto')
const fx = ref(localStorage.getItem(FX_KEY) || (reduceMotion ? 'off' : 'full'))
const now = ref(new Date())

const phase = computed(() => (override.value === 'auto' ? phaseByClock(now.value) : override.value))
const isNight = computed(() => phase.value === 'night')

function apply() {
  const el = document.documentElement
  el.dataset.phase = phase.value
  el.dataset.theme = isNight.value ? 'dark' : 'light'
  el.dataset.fx = fx.value
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute('content', isNight.value ? '#0c0f22' : '#f7f8fc')
}

let ticking = false
function startClock() {
  if (ticking) return
  ticking = true
  setInterval(() => { now.value = new Date() }, 20000)
}

watch([phase, fx], apply, { immediate: true })
watch(override, v => localStorage.setItem(PHASE_KEY, v))
watch(fx, v => localStorage.setItem(FX_KEY, v))

export function cyclePhase() {
  const order = ['auto', ...PHASES]
  override.value = order[(order.indexOf(override.value) + 1) % order.length]
}

export function cycleFx() {
  fx.value = FX_LEVELS[(FX_LEVELS.indexOf(fx.value) + 1) % FX_LEVELS.length]
}

export function useCelestial() {
  startClock()
  return { phase, isNight, override, fx, now, cyclePhase, cycleFx }
}

// 全局特效事件总线（基于 window CustomEvent，任何组件都可以“召唤”羽毛）
export function burst(x, y, n = 10, kind = 'feather') {
  window.dispatchEvent(new CustomEvent('plume:burst', { detail: { x, y, n, kind } }))
}
export function rapture() {
  window.dispatchEvent(new CustomEvent('plume:rapture'))
}
