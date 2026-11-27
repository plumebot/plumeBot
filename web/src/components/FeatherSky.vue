<template>
  <canvas id="feather-sky" ref="canvasRef" :style="{ opacity: mode === 'auth' ? 1 : 0.65 }" aria-hidden="true"></canvas>
</template>

<script setup>
import { onMounted, onUnmounted, ref, watch } from 'vue'

const props = defineProps({
  mode: {
    type: String,
    default: 'auth',
  },
})

const canvasRef = ref(null)

let parts = []
let w = 0
let h = 0
let dpr = 1
let raf = 0
let last = 0
let gap = 0
let ctx = null
let sprite = null
let reduceQuery = null
let resizeTimer = 0

function createSprite() {
  const sp = document.createElement('canvas')
  sp.width = 120
  sp.height = 240
  const g = sp.getContext('2d')
  if (!g) return sp
  g.scale(2, 2)
  const vane = new Path2D('M30 3C44 13 52 30 52 50L45 55L51 60C49 78 41 92 31 101H29C19 93 11 80 9 66L15 61L9 57C8 34 16 15 30 3Z')
  const grad = g.createLinearGradient(8, 0, 52, 0)
  grad.addColorStop(0, '#ffffff')
  grad.addColorStop(0.6, '#eef1fb')
  grad.addColorStop(1, '#d9dff5')
  g.fillStyle = grad
  g.fill(vane)
  g.strokeStyle = 'rgba(160,172,215,.55)'
  g.lineWidth = 1
  g.stroke(vane)
  g.beginPath()
  g.moveTo(30, 8)
  g.quadraticCurveTo(31, 70, 30, 117)
  g.strokeStyle = 'rgba(220,180,98,.95)'
  g.lineWidth = 1.6
  g.lineCap = 'round'
  g.stroke()
  return sp
}

function makePart(anywhere) {
  return {
    x: Math.random() * w,
    y: anywhere ? Math.random() * h : -70 - Math.random() * 120,
    s: 0.22 + Math.random() * 0.4,
    vy: 12 + Math.random() * 18,
    vx: (Math.random() - 0.5) * 12,
    ph: Math.random() * 6.283,
    rot: (Math.random() - 0.5) * 1.4,
    a: 0.35 + Math.random() * 0.5,
  }
}

function resize() {
  const cv = canvasRef.value
  if (!cv) return
  dpr = Math.min(window.devicePixelRatio || 1, 1.5)
  w = window.innerWidth
  h = window.innerHeight
  cv.width = Math.round(w * dpr)
  cv.height = Math.round(h * dpr)
}

function draw(ts, dt) {
  const cv = canvasRef.value
  if (!cv || !ctx || !sprite) return
  ctx.setTransform(1, 0, 0, 1, 0, 0)
  ctx.clearRect(0, 0, cv.width, cv.height)
  const sw = sprite.width / 2
  const sh = sprite.height / 2
  for (const p of parts) {
    p.y += p.vy * (0.6 + p.s) * dt
    p.x += (p.vx + Math.sin(ts * 0.8 + p.ph) * 16) * dt
    if (p.y > h + 80 || p.x < -80 || p.x > w + 80) {
      Object.assign(p, makePart(false))
    }
    const r = p.rot + Math.sin(ts * 1.1 + p.ph) * 0.5
    const k = p.s * dpr * 0.5
    const c = Math.cos(r) * k
    const s = Math.sin(r) * k
    ctx.globalAlpha = p.a
    ctx.setTransform(c, s, -s, c, p.x * dpr, p.y * dpr)
    ctx.drawImage(sprite, -sw, -sh)
  }
  ctx.globalAlpha = 1
}

function frame(t) {
  raf = requestAnimationFrame(frame)
  if (t - last < gap) return
  const dt = Math.min(0.05, (t - last) / 1000)
  last = t
  draw(t / 1000, dt)
}

function start() {
  if (raf || document.hidden || !parts.length || !ctx) return
  if (reduceQuery && reduceQuery.matches) {
    draw(0, 0)
    return
  }
  last = performance.now()
  raf = requestAnimationFrame(frame)
}

function stop() {
  if (raf) {
    cancelAnimationFrame(raf)
    raf = 0
  }
}

function applyMode(m) {
  const small = w < 700
  gap = m === 'auth' ? 0 : 30
  parts = Array.from({ length: m === 'auth' ? (small ? 10 : 18) : (small ? 4 : 9) }, () => makePart(true))
  stop()
  start()
}

function onResize() {
  clearTimeout(resizeTimer)
  resizeTimer = setTimeout(() => {
    resize()
    if (!raf) start()
  }, 120)
}

function onVisibilityChange() {
  if (document.hidden) stop()
  else start()
}

function onReduceChange() {
  stop()
  start()
}

onMounted(() => {
  const cv = canvasRef.value
  if (!cv) return
  ctx = cv.getContext('2d')
  if (!ctx) return
  sprite = createSprite()
  reduceQuery = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : { matches: false }
  resize()
  applyMode(props.mode)
  window.addEventListener('resize', onResize, { passive: true })
  document.addEventListener('visibilitychange', onVisibilityChange)
  if (reduceQuery.addEventListener) {
    reduceQuery.addEventListener('change', onReduceChange)
  }
})

watch(() => props.mode, (m) => {
  if (ctx) applyMode(m)
})

onUnmounted(() => {
  stop()
  clearTimeout(resizeTimer)
  window.removeEventListener('resize', onResize)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (reduceQuery && reduceQuery.removeEventListener) {
    reduceQuery.removeEventListener('change', onReduceChange)
  }
})
</script>
