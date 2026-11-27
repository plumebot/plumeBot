<template>
  <template v-if="enabled">
    <canvas ref="cvRef" class="aura-trail" aria-hidden="true"></canvas>
    <div ref="ringRef" class="aura" :class="{ hover, press, text }" aria-hidden="true"><i></i><b></b></div>
  </template>
</template>

<script setup>
// 光标圣辉：跟随指针的双层金环（悬停可交互元素时展开、按下时收束）+ 星屑拖尾。
// 仅在精确指针设备、特效“全开”时启用；不隐藏系统光标，保证可用性。
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useCelestial } from '../composables/useCelestial.js'

const { fx, isNight } = useCelestial()
const fine = typeof window !== 'undefined' && window.matchMedia && window.matchMedia('(pointer: fine)').matches
const enabled = computed(() => fine && fx.value === 'full')

const cvRef = ref(null)
const ringRef = ref(null)
const hover = ref(false)
const press = ref(false)
const text = ref(false)

const INTERACTIVE = 'button, a, .nv, .op, .lv-chip, .log-row, .orrery, .clock, [data-magnet], select, .oracle-item'
const TEXTISH = 'input, textarea'

let ctx = null
let raf = 0
let dots = []
let pos = { x: -100, y: -100 }
let ring = { x: -100, y: -100 }
let lastSpawn = { x: 0, y: 0 }
let dpr = 1
let lastT = 0

function resize() {
  const cv = cvRef.value
  if (!cv) return
  dpr = Math.min(window.devicePixelRatio || 1, 2)
  cv.width = window.innerWidth * dpr
  cv.height = window.innerHeight * dpr
}

function loop(t) {
  const dt = Math.min(0.05, (t - (lastT || t)) / 1000)
  lastT = t
  const k = 1 - Math.exp(-dt * 18)
  ring.x += (pos.x - ring.x) * k
  ring.y += (pos.y - ring.y) * k
  if (ringRef.value) ringRef.value.style.transform = `translate3d(${ring.x}px, ${ring.y}px, 0)`

  const cv = cvRef.value
  if (ctx && cv) {
    ctx.setTransform(1, 0, 0, 1, 0, 0)
    ctx.clearRect(0, 0, cv.width, cv.height)
    ctx.globalCompositeOperation = isNight.value ? 'lighter' : 'source-over'
    for (let i = dots.length - 1; i >= 0; i--) {
      const d = dots[i]
      d.life -= dt * 1.8
      if (d.life <= 0) { dots.splice(i, 1); continue }
      d.x += d.vx * dt
      d.y += d.vy * dt
      d.vy += 30 * dt
      const r = d.r * d.life * dpr
      ctx.globalAlpha = d.life * 0.9
      ctx.fillStyle = d.c
      ctx.beginPath()
      ctx.arc(d.x * dpr, d.y * dpr, r, 0, 6.283)
      ctx.fill()
    }
  }
  const settled = Math.abs(pos.x - ring.x) < 0.3 && Math.abs(pos.y - ring.y) < 0.3
  if (dots.length || !settled) raf = requestAnimationFrame(loop)
  else { raf = 0; lastT = 0 }
}

function kick() {
  if (!raf) raf = requestAnimationFrame(loop)
}

function onMove(e) {
  pos.x = e.clientX
  pos.y = e.clientY
  const dx = pos.x - lastSpawn.x
  const dy = pos.y - lastSpawn.y
  if (dx * dx + dy * dy > 180) {
    lastSpawn = { x: pos.x, y: pos.y }
    const cols = isNight.value ? ['#ffe3a3', '#cfc4ff', '#fff6dc'] : ['#e9b955', '#f6d98f', '#9aa6ff']
    dots.push({ x: pos.x, y: pos.y, vx: (Math.random() - 0.5) * 30, vy: (Math.random() - 0.5) * 30 - 10,
      r: 1 + Math.random() * 2.2, life: 1, c: cols[(Math.random() * cols.length) | 0] })
    if (dots.length > 80) dots.shift()
  }
  const tg = e.target
  if (tg && tg.closest) {
    text.value = !!tg.closest(TEXTISH)
    hover.value = !text.value && !!tg.closest(INTERACTIVE)
  }
  kick()
}
function onDown() { press.value = true }
function onUp() { press.value = false }
function onLeave() { pos = { x: -100, y: -100 }; kick() }

async function mount() {
  await nextTick()
  if (!enabled.value) return
  ctx = cvRef.value ? cvRef.value.getContext('2d') : null
  resize()
  document.documentElement.classList.add('has-aura')
}

onMounted(() => {
  window.addEventListener('pointermove', onMove, { passive: true })
  window.addEventListener('pointerdown', onDown, { passive: true })
  window.addEventListener('pointerup', onUp, { passive: true })
  document.addEventListener('pointerleave', onLeave)
  window.addEventListener('resize', resize, { passive: true })
  mount()
})

watch(enabled, (v) => {
  if (v) mount()
  else document.documentElement.classList.remove('has-aura')
})

onUnmounted(() => {
  if (raf) cancelAnimationFrame(raf)
  window.removeEventListener('pointermove', onMove)
  window.removeEventListener('pointerdown', onDown)
  window.removeEventListener('pointerup', onUp)
  document.removeEventListener('pointerleave', onLeave)
  window.removeEventListener('resize', resize)
})
</script>
