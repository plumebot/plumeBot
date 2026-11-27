<template>
  <canvas id="feather-sky" ref="canvasRef" :style="{ opacity: mode === 'auth' ? 1 : 0.8 }" aria-hidden="true"></canvas>
</template>

<script setup>
// 羽落：使用 Blender 渲染的 3D 羽毛 16 帧翻转序列（/static/3d/feather-sprite.webp），
// 每根羽毛按自身相位播放帧 → 真实的“翻滚飘落”。
// 交互：鼠标划过掀起气流；任意处 plume:burst 事件炸开一簇羽毛；plume:rapture 触发羽落风暴。
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useCelestial } from '../composables/useCelestial.js'

const props = defineProps({ mode: { type: String, default: 'auth' } })
const canvasRef = ref(null)
const { fx, isNight } = useCelestial()

const SHEET = { src: '/static/3d/feather-sprite.webp', cols: 8, rows: 2, fw: 128, fh: 256, frames: 16 }
const MAX = 160

let parts = []
let sparks = []
let w = 0
let h = 0
let dpr = 1
let raf = 0
let last = 0
let gap = 0
let ctx = null
let sheet = null
let fallback = null
let pointer = { x: -999, y: -999, vx: 0, vy: 0, t: 0 }
let storm = 0
let baseCount = 0
let resizeTimer = 0

function createFallback() {
  const sp = document.createElement('canvas')
  sp.width = 120
  sp.height = 240
  const g = sp.getContext('2d')
  g.scale(2, 2)
  const vane = new Path2D('M30 3C44 13 52 30 52 50L45 55L51 60C49 78 41 92 31 101H29C19 93 11 80 9 66L15 61L9 57C8 34 16 15 30 3Z')
  const grad = g.createLinearGradient(8, 0, 52, 0)
  grad.addColorStop(0, '#ffffff')
  grad.addColorStop(1, '#d9dff5')
  g.fillStyle = grad
  g.fill(vane)
  g.beginPath()
  g.moveTo(30, 8)
  g.quadraticCurveTo(31, 70, 30, 117)
  g.strokeStyle = 'rgba(220,180,98,.95)'
  g.lineWidth = 1.6
  g.stroke()
  return sp
}

function makePart(anywhere, x, y) {
  return {
    x: x ?? Math.random() * w,
    y: y ?? (anywhere ? Math.random() * h : -80 - Math.random() * 140),
    s: 0.16 + Math.random() * 0.32,
    vy: 14 + Math.random() * 18,
    vx: (Math.random() - 0.5) * 14,
    ex: 0,
    ey: 0,
    ph: Math.random() * 16,
    spin: (0.6 + Math.random() * 1.4) * (Math.random() < 0.5 ? -1 : 1),
    rot: (Math.random() - 0.5) * 1.2,
    sway: Math.random() * 6.283,
    a: 0.45 + Math.random() * 0.5,
    life: -1,
    gold: Math.random() < 0.12,
  }
}

function resize() {
  const cv = canvasRef.value
  if (!cv) return
  dpr = Math.min(window.devicePixelRatio || 1, 1.75)
  w = window.innerWidth
  h = window.innerHeight
  cv.width = Math.round(w * dpr)
  cv.height = Math.round(h * dpr)
}

function drawFeather(p, ts) {
  const r = p.rot + Math.sin(ts * 0.9 + p.sway) * 0.45
  const k = p.s * dpr
  const c = Math.cos(r) * k
  const s = Math.sin(r) * k
  ctx.globalAlpha = p.a * (p.burst ? Math.max(0, Math.min(1, p.life * 1.5)) : 1)
  ctx.setTransform(c, s, -s, c, p.x * dpr, p.y * dpr)
  if (sheet) {
    const f = ((Math.floor(p.ph) % SHEET.frames) + SHEET.frames) % SHEET.frames
    const sx = (f % SHEET.cols) * SHEET.fw
    const sy = Math.floor(f / SHEET.cols) * SHEET.fh
    ctx.drawImage(sheet, sx, sy, SHEET.fw, SHEET.fh, -SHEET.fw / 2, -SHEET.fh / 2, SHEET.fw, SHEET.fh)
  } else {
    const flip = Math.cos(p.ph / 16 * 6.283)
    ctx.transform(flip, 0, 0, 1, 0, 0)
    ctx.drawImage(fallback, -fallback.width / 2, -fallback.height / 2)
  }
}

function drawSpark(sp) {
  const a = Math.max(0, sp.life)
  const r = sp.r * dpr * (0.6 + a * 0.6)
  ctx.globalAlpha = a
  ctx.setTransform(1, 0, 0, 1, sp.x * dpr, sp.y * dpr)
  ctx.rotate(sp.rot)
  ctx.beginPath()
  ctx.moveTo(0, -r * 2.2)
  ctx.quadraticCurveTo(r * 0.25, -r * 0.25, r * 2.2, 0)
  ctx.quadraticCurveTo(r * 0.25, r * 0.25, 0, r * 2.2)
  ctx.quadraticCurveTo(-r * 0.25, r * 0.25, -r * 2.2, 0)
  ctx.quadraticCurveTo(-r * 0.25, -r * 0.25, 0, -r * 2.2)
  ctx.fillStyle = sp.c
  ctx.fill()
}

function step(ts, dt) {
  const cv = canvasRef.value
  if (!cv || !ctx) return
  ctx.setTransform(1, 0, 0, 1, 0, 0)
  ctx.clearRect(0, 0, cv.width, cv.height)

  if (storm > 0) {
    storm -= dt
    const want = Math.min(MAX, parts.length + Math.ceil(dt * 70))
    while (parts.length < want) parts.push(makePart(false))
  }
  pointer.vx *= Math.exp(-dt * 5)
  pointer.vy *= Math.exp(-dt * 5)

  for (let i = parts.length - 1; i >= 0; i--) {
    const p = parts[i]
    // 指针气流：靠近时被推开，并顺着划动方向带走
    const dx = p.x - pointer.x
    const dy = p.y - pointer.y
    const d2 = dx * dx + dy * dy
    if (d2 < 22000) {
      const d = Math.sqrt(d2) + 1
      const f = (1 - d / 148) * 420
      p.ex += (dx / d) * f * dt + pointer.vx * 0.9 * dt
      p.ey += (dy / d) * f * dt + pointer.vy * 0.9 * dt
      p.spin += (Math.random() - 0.5) * dt * 6
    }
    p.ex *= Math.exp(-dt * 1.6)
    p.ey *= Math.exp(-dt * 1.6)
    p.y += (p.vy * (0.55 + p.s) + p.ey) * dt
    p.x += (p.vx + Math.sin(ts * 0.7 + p.sway) * 18 + p.ex) * dt
    p.ph += p.spin * dt * 9
    if (p.burst) p.life -= dt * 0.12

    const out = p.y > h + 90 || p.x < -120 || p.x > w + 120 || p.y < -400
    if (out || (p.burst && p.life <= 0)) {
      if (parts.length > baseCount || p.burst) parts.splice(i, 1)
      else Object.assign(p, makePart(false))
      continue
    }
    drawFeather(p, ts)
  }

  if (sparks.length) {
    ctx.globalCompositeOperation = 'lighter'
    for (let i = sparks.length - 1; i >= 0; i--) {
      const sp = sparks[i]
      sp.vx *= Math.exp(-dt * 2.4)
      sp.vy = sp.vy * Math.exp(-dt * 2.4) + 40 * dt
      sp.x += sp.vx * dt
      sp.y += sp.vy * dt
      sp.rot += sp.vr * dt
      sp.life -= dt * sp.decay
      if (sp.life <= 0) { sparks.splice(i, 1); continue }
      drawSpark(sp)
    }
    ctx.globalCompositeOperation = 'source-over'
  }
  ctx.globalAlpha = 1
}

function frame(t) {
  raf = requestAnimationFrame(frame)
  if (t - last < gap) return
  const dt = Math.min(0.05, (t - last) / 1000)
  last = t
  step(t / 1000, dt)
}

function start() {
  if (raf || document.hidden || !ctx) return
  if (fx.value === 'off') {
    step(0, 0)
    return
  }
  last = performance.now()
  raf = requestAnimationFrame(frame)
}

function stop() {
  if (raf) cancelAnimationFrame(raf)
  raf = 0
}

function applyMode() {
  const small = w < 700
  const soft = fx.value !== 'full'
  gap = props.mode === 'auth' ? 0 : (soft ? 40 : 16)
  baseCount = props.mode === 'auth' ? (small ? 10 : soft ? 12 : 22) : (small ? 4 : soft ? 6 : 11)
  parts = Array.from({ length: baseCount }, () => makePart(true))
  stop()
  start()
}

function onBurst(e) {
  if (fx.value === 'off' || !ctx) return
  const { x, y, n = 10, kind = 'feather' } = e.detail || {}
  const gold = isNight.value ? ['#ffe1a0', '#fff3d6', '#c9b6ff'] : ['#f3c96a', '#ffe7a6', '#a9b4ff']
  for (let i = 0; i < n * 2; i++) {
    const a = Math.random() * 6.283
    const v = 80 + Math.random() * 240
    sparks.push({ x, y, vx: Math.cos(a) * v, vy: Math.sin(a) * v - 60, r: 1.2 + Math.random() * 2.2,
      rot: Math.random() * 3, vr: (Math.random() - 0.5) * 8, life: 1, decay: 0.9 + Math.random() * 0.8,
      c: gold[i % gold.length] })
  }
  if (kind === 'feather') {
    for (let i = 0; i < n && parts.length < MAX; i++) {
      const p = makePart(false, x, y)
      const a = -Math.PI / 2 + (Math.random() - 0.5) * 2.6
      const v = 160 + Math.random() * 260
      p.ex = Math.cos(a) * v
      p.ey = Math.sin(a) * v
      p.s *= 0.9
      p.life = 1
      p.burst = true
      p.spin *= 2.5
      parts.push(p)
    }
  }
  if (!raf) start()
}

function onRapture() {
  if (fx.value === 'off') return
  storm = 6
  for (let i = 0; i < 6; i++) {
    setTimeout(() => onBurst({ detail: { x: Math.random() * w, y: Math.random() * h * 0.6, n: 8 } }), i * 260)
  }
}

function onMove(e) {
  const now = performance.now()
  const dt = Math.max(8, now - pointer.t) / 1000
  if (pointer.x > -900) {
    pointer.vx = (e.clientX - pointer.x) / dt
    pointer.vy = (e.clientY - pointer.y) / dt
  }
  pointer.x = e.clientX
  pointer.y = e.clientY
  pointer.t = now
}
function onLeave() { pointer.x = pointer.y = -999 }

function onResize() {
  clearTimeout(resizeTimer)
  resizeTimer = setTimeout(() => { resize(); if (!raf) start() }, 120)
}
function onVis() { document.hidden ? stop() : start() }

onMounted(() => {
  const cv = canvasRef.value
  ctx = cv && cv.getContext('2d')
  if (!ctx) return
  fallback = createFallback()
  const img = new Image()
  img.decoding = 'async'
  img.onload = () => { sheet = img; if (fx.value === 'off') step(0, 0) }
  img.src = SHEET.src
  resize()
  applyMode()
  window.addEventListener('resize', onResize, { passive: true })
  window.addEventListener('pointermove', onMove, { passive: true })
  document.addEventListener('pointerleave', onLeave)
  document.addEventListener('visibilitychange', onVis)
  window.addEventListener('plume:burst', onBurst)
  window.addEventListener('plume:rapture', onRapture)
})

watch(() => props.mode, applyMode)
watch(fx, applyMode)

onUnmounted(() => {
  stop()
  clearTimeout(resizeTimer)
  window.removeEventListener('resize', onResize)
  window.removeEventListener('pointermove', onMove)
  document.removeEventListener('pointerleave', onLeave)
  document.removeEventListener('visibilitychange', onVis)
  window.removeEventListener('plume:burst', onBurst)
  window.removeEventListener('plume:rapture', onRapture)
})
</script>
