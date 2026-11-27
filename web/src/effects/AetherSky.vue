<template>
  <canvas
    id="aether-sky"
    ref="canvasRef"
    :class="mode === 'auth' ? 'is-overlay' : 'is-base'"
    aria-hidden="true"
  ></canvas>
</template>

<script setup>
// Aether：全屏片元着色器天穹。
// - 域扭曲 fbm 云海 + 体积感“圣光”放射线 + 鼠标追光 + 夜晚星野（闪烁 / 流星）
// - auth 模式：黑底只输出“光”，以 screen 混合叠在主视觉图上（给照片加上流动的光）
// - app 模式：完整天空作为底色；降分辨率、限帧，页面隐藏即暂停
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { PALETTES, useCelestial } from '../composables/useCelestial.js'

const props = defineProps({ mode: { type: String, default: 'auth' } })
const canvasRef = ref(null)
const { phase, fx } = useCelestial()

const VERT = `
attribute vec2 aPos;
void main(){ gl_Position = vec4(aPos, 0.0, 1.0); }`

const FRAG = `
precision mediump float;
uniform vec2 uRes;
uniform float uTime;
uniform vec2 uMouse;
uniform vec3 uC0, uC1, uC2, uC3;
uniform float uNight;
uniform float uOverlay;
uniform float uAmp;
uniform vec2 uSun;
uniform float uPulse;

float hash(vec2 p){ p = fract(p * vec2(123.34, 456.21)); p += dot(p, p + 45.32); return fract(p.x * p.y); }
float noise(vec2 p){
  vec2 i = floor(p), f = fract(p);
  vec2 u = f * f * (3.0 - 2.0 * f);
  return mix(mix(hash(i), hash(i + vec2(1.0, 0.0)), u.x), mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), u.x), u.y);
}
float fbm(vec2 p){
  float v = 0.0, a = 0.5;
  mat2 m = mat2(1.6, 1.2, -1.2, 1.6);
  for (int i = 0; i < 5; i++) { v += a * noise(p); p = m * p; a *= 0.5; }
  return v;
}
void main(){
  vec2 uv = gl_FragCoord.xy / uRes;
  vec2 p = (gl_FragCoord.xy - 0.5 * uRes) / uRes.y;
  float t = uTime * 0.035;

  // 域扭曲云海
  vec2 q = vec2(fbm(p * 1.4 + vec2(t, 0.0)), fbm(p * 1.4 + vec2(5.2, 1.3) - t));
  vec2 r = vec2(fbm(p * 1.9 + 2.0 * q + vec2(1.7, 9.2) + 1.3 * t), fbm(p * 1.9 + 2.0 * q + vec2(8.3, 2.8) - t));
  float f = fbm(p * 1.7 + 2.3 * r);

  vec3 sky = mix(uC1, uC0, smoothstep(0.0, 1.0, uv.y));
  sky = mix(sky, uC2, smoothstep(0.38, 0.95, f) * 0.6);
  sky = mix(sky, uC3, smoothstep(0.62, 1.15, length(q)) * 0.18);

  // 圣光：自“太阳”位置放射的体积光束，随云层湍动
  vec2 sp = uSun;
  vec2 d = p - sp;
  float ang = atan(d.y, d.x);
  float dist = length(d);
  float beams = pow(0.5 + 0.5 * sin(ang * 13.0 + t * 6.0 + fbm(vec2(ang * 2.5, t * 2.0)) * 5.0), 5.0);
  beams += 0.6 * pow(0.5 + 0.5 * sin(ang * 31.0 - t * 9.0), 9.0);
  beams *= smoothstep(1.9, 0.05, dist) * (0.55 + 0.45 * f);
  vec3 light = uC3 * beams * 0.22 * uAmp;
  light += uC3 * 0.42 * exp(-dist * dist * 7.0);
  light += vec3(1.0, 0.97, 0.9) * 0.25 * exp(-dist * dist * 40.0);

  // 鼠标追光
  vec2 m = (uMouse - 0.5 * uRes) / uRes.y;
  float md = dot(p - m, p - m);
  light += uC3 * (0.10 + 0.25 * uPulse) * exp(-md * 9.0) * uAmp;

  // 漂浮光尘
  vec2 g = p * 26.0 + vec2(0.0, -uTime * 0.25);
  vec2 id = floor(g);
  float h = hash(id);
  vec2 o = fract(g) - 0.5 - (vec2(hash(id + 3.1), hash(id + 7.7)) - 0.5) * 0.7;
  float mote = smoothstep(0.09, 0.0, length(o)) * step(0.93, h) * (0.5 + 0.5 * sin(uTime * 1.7 + h * 50.0));
  light += uC3 * mote * 0.55 * uAmp * (1.0 - 0.4 * uNight);

  // 夜：星野 + 流星
  if (uNight > 0.01) {
    vec2 sg = p * 150.0;
    vec2 sid = floor(sg);
    float sh = hash(sid);
    vec2 so = fract(sg) - 0.5 - (vec2(hash(sid + 1.3), hash(sid + 2.9)) - 0.5) * 0.6;
    float tw = 0.55 + 0.45 * sin(uTime * (1.5 + sh * 3.0) + sh * 80.0);
    float star = smoothstep(0.12, 0.0, length(so)) * step(0.978, sh) * tw;
    float big = smoothstep(0.22, 0.0, length(so)) * step(0.9975, sh);
    vec3 starCol = mix(vec3(0.85, 0.88, 1.0), vec3(1.0, 0.86, 0.6), hash(sid + 9.0));
    light += starCol * (star + big * 1.4) * uNight * (1.0 - smoothstep(0.45, 0.95, f) * 0.8);
    // 流星：每 ~7 秒一道
    float cyc = floor(uTime / 7.0);
    float lt = fract(uTime / 7.0);
    vec2 s0 = vec2(hash(vec2(cyc, 1.0)) * 1.6 - 0.4, 0.55 - hash(vec2(cyc, 2.0)) * 0.3);
    vec2 dir = normalize(vec2(-1.0, -0.42));
    vec2 head = s0 + dir * lt * 1.6;
    vec2 rel = p - head;
    float along = dot(rel, -dir);
    float across = abs(dot(rel, vec2(-dir.y, dir.x)));
    float trail = smoothstep(0.004, 0.0, across) * smoothstep(0.35, 0.0, along) * step(0.0, along);
    light += vec3(1.0, 0.92, 0.75) * trail * smoothstep(0.0, 0.15, lt) * smoothstep(0.6, 0.3, lt) * uNight * 1.6;
  }

  vec3 base = mix(sky, vec3(0.0), uOverlay);
  vec3 col = base + light * mix(1.0, 0.9, uOverlay);
  col *= 1.0 - 0.28 * uNight * dot(uv - 0.5, uv - 0.5) * (1.0 - uOverlay);
  col += (hash(gl_FragCoord.xy + fract(uTime)) - 0.5) / 255.0;
  gl_FragColor = vec4(col, 1.0);
}`

let gl = null
let prog = null
let raf = 0
let last = 0
let t0 = 0
let U = {}
let mouse = [0, 0]
let mouseT = [0, 0]
let pulse = 0
let night = 0
let nightT = 0
let pal = PALETTES.day.map(c => c.slice())
let palT = PALETTES.day
let scale = 0.5
let gap = 0

function compile(type, src) {
  const s = gl.createShader(type)
  gl.shaderSource(s, src)
  gl.compileShader(s)
  if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) {
    console.warn('[aether]', gl.getShaderInfoLog(s))
    return null
  }
  return s
}

function init() {
  const cv = canvasRef.value
  gl = cv.getContext('webgl', { antialias: false, alpha: false, premultipliedAlpha: false, powerPreference: 'low-power' })
  if (!gl) return false
  const vs = compile(gl.VERTEX_SHADER, VERT)
  const fs = compile(gl.FRAGMENT_SHADER, FRAG)
  if (!vs || !fs) return false
  prog = gl.createProgram()
  gl.attachShader(prog, vs)
  gl.attachShader(prog, fs)
  gl.linkProgram(prog)
  if (!gl.getProgramParameter(prog, gl.LINK_STATUS)) return false
  gl.useProgram(prog)
  const buf = gl.createBuffer()
  gl.bindBuffer(gl.ARRAY_BUFFER, buf)
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW)
  const loc = gl.getAttribLocation(prog, 'aPos')
  gl.enableVertexAttribArray(loc)
  gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0)
  for (const n of ['uRes', 'uTime', 'uMouse', 'uC0', 'uC1', 'uC2', 'uC3', 'uNight', 'uOverlay', 'uAmp', 'uSun', 'uPulse']) {
    U[n] = gl.getUniformLocation(prog, n)
  }
  return true
}

function tune() {
  const level = fx.value
  const auth = props.mode === 'auth'
  scale = level === 'full' ? (auth ? 0.6 : 0.5) : 0.38
  gap = level === 'full' ? (auth ? 0 : 33) : 50
  resize()
}

function resize() {
  const cv = canvasRef.value
  if (!cv) return
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  cv.width = Math.max(2, Math.round(window.innerWidth * dpr * scale))
  cv.height = Math.max(2, Math.round(window.innerHeight * dpr * scale))
  if (gl) gl.viewport(0, 0, cv.width, cv.height)
}

function draw(ts, dt) {
  const cv = canvasRef.value
  const k = 1 - Math.exp(-dt * 2.2)
  for (let i = 0; i < 4; i++) for (let j = 0; j < 3; j++) pal[i][j] += (palT[i][j] - pal[i][j]) * k
  night += (nightT - night) * k
  mouse[0] += (mouseT[0] - mouse[0]) * (1 - Math.exp(-dt * 6))
  mouse[1] += (mouseT[1] - mouse[1]) * (1 - Math.exp(-dt * 6))
  pulse *= Math.exp(-dt * 2.5)
  const auth = props.mode === 'auth'
  gl.uniform2f(U.uRes, cv.width, cv.height)
  gl.uniform1f(U.uTime, ts)
  gl.uniform2f(U.uMouse, mouse[0] * cv.width, (1 - mouse[1]) * cv.height)
  gl.uniform3fv(U.uC0, pal[0])
  gl.uniform3fv(U.uC1, pal[1])
  gl.uniform3fv(U.uC2, pal[2])
  gl.uniform3fv(U.uC3, pal[3])
  gl.uniform1f(U.uNight, night)
  gl.uniform1f(U.uOverlay, auth ? 1 : 0)
  gl.uniform1f(U.uAmp, auth ? 0.85 : 0.75)
  const aspect = cv.width / cv.height
  gl.uniform2f(U.uSun, auth ? -aspect * 0.12 : aspect * 0.42, 0.62)
  gl.uniform1f(U.uPulse, pulse)
  gl.drawArrays(gl.TRIANGLES, 0, 3)
}

function frame(t) {
  raf = requestAnimationFrame(frame)
  if (t - last < gap) return
  const dt = Math.min(0.1, (t - last) / 1000)
  last = t
  draw((t - t0) / 1000, dt)
}

function start() {
  if (raf || !gl || document.hidden) return
  if (fx.value === 'off') {
    // 静谧模式：直接定格到目标调色板，只画一帧
    pal = palT.map(c => c.slice())
    night = nightT
    draw(12, 0.016)
    return
  }
  last = performance.now()
  raf = requestAnimationFrame(frame)
}

function stop() {
  if (raf) cancelAnimationFrame(raf)
  raf = 0
}

function restart() {
  stop()
  tune()
  start()
}

function onMove(e) {
  mouseT = [e.clientX / window.innerWidth, e.clientY / window.innerHeight]
}
function onDown() { pulse = 1 }
function onVis() { document.hidden ? stop() : start() }
let rt = 0
function onResize() {
  clearTimeout(rt)
  rt = setTimeout(() => { resize(); if (!raf) start() }, 120)
}

function setPhase(p) {
  palT = PALETTES[p] || PALETTES.day
  nightT = p === 'night' ? 1 : 0
}

onMounted(() => {
  if (!init()) {
    document.documentElement.classList.add('no-aether')
    return
  }
  document.documentElement.classList.add('has-aether')
  setPhase(phase.value)
  pal = palT.map(c => c.slice())
  night = nightT
  mouseT = [0.7, 0.3]
  mouse = [0.7, 0.3]
  t0 = performance.now() - 20000
  tune()
  start()
  window.addEventListener('pointermove', onMove, { passive: true })
  window.addEventListener('pointerdown', onDown, { passive: true })
  window.addEventListener('resize', onResize, { passive: true })
  document.addEventListener('visibilitychange', onVis)
})

watch(phase, (p) => { setPhase(p); if (!raf) start() })
watch(fx, restart)
watch(() => props.mode, restart)

onUnmounted(() => {
  stop()
  window.removeEventListener('pointermove', onMove)
  window.removeEventListener('pointerdown', onDown)
  window.removeEventListener('resize', onResize)
  document.removeEventListener('visibilitychange', onVis)
  document.documentElement.classList.remove('has-aether')
})
</script>
