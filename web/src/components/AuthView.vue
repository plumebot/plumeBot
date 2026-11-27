<template>
  <main id="auth-view">
    <div id="auth-bg" ref="bgRef" aria-hidden="true">
      <div class="hero-par" :style="parStyle">
        <img id="hero-img" ref="imgRef" src="/static/seraph.webp" alt="" decoding="async" @load="alignHero">
        <div class="hero-tint"></div>
        <div class="sun-rays"></div>
        <div class="hero-glow halo-glow"></div>
        <div class="hero-glow orb-glow"></div>
        <HaloOrrery v-if="showLiveHalo" class="hero-halo3d" variant="halo" />
      </div>
      <div class="hero-veil"></div>
      <div class="hero-rune-ring" aria-hidden="true">
        <svg viewBox="0 0 400 400">
          <defs><path id="rune-path" d="M200 200m-170 0a170 170 0 1 1 340 0a170 170 0 1 1-340 0" /></defs>
          <text><textPath href="#rune-path">SANCTUS · SANCTUS · SANCTUS · LUX IN TENEBRIS LUCET · MEMORIA · ANIMA · PLUMA ·</textPath></text>
        </svg>
      </div>
    </div>

    <div class="auth-stage">
      <div class="auth-hero">
        <div class="eyebrow"><span class="eb-line"></span>SERAPH · ANGEL CONSOLE<span class="eb-line r"></span></div>
        <h1 class="brand-xl"><SplitTitle text="PlumeBot" /></h1>
        <p class="tagline"><span class="tw">{{ typed }}</span><i class="caret"></i></p>
        <div class="hero-pills">
          <span class="pill"><i></i>记忆 · MEMORIA</span>
          <span class="pill"><i></i>人格 · ANIMA</span>
          <span class="pill"><i></i>节律 · RHYTHMUS</span>
        </div>
        <div class="hero-hint">双击天空落羽 · 键入 <kbd>seraph</kbd> 有惊喜</div>
      </div>

      <div class="auth-col">
        <HaloOrrery ref="crestRef" class="auth-crest" variant="crest" />
        <div class="card auth-card" :class="{ shake }" @animationend="shake = false">
          <img class="card-feather" src="/static/3d/feather-hero.webp" alt="" aria-hidden="true">
          <div class="card-border" aria-hidden="true"></div>
          <h2 id="auth-title">{{ isRegister ? '首次使用：注册管理员' : '登录' }}</h2>
          <p class="sub">{{ isRegister ? '为圣环机关铸造第一把钥匙。' : '欢迎回到云端，守护者。' }}</p>

          <Transition name="swap" mode="out-in">
            <div v-if="isRegister" id="register-form" key="reg">
              <label>用户名</label>
              <input v-model="regUser" autocomplete="username" placeholder="给自己起个名字">
              <label>密码（至少 8 位）</label>
              <input v-model="regPass" type="password" autocomplete="new-password" placeholder="••••••••" @keydown.enter="doRegister">
              <button class="wing-btn" :disabled="pending" @click="doRegister"><span class="wing l"></span>注册并登录<span class="wing r"></span></button>
              <span class="op" @click="toggleForm">已有账号？去登录</span>
            </div>

            <div v-else id="login-form" key="login">
              <label>用户名</label>
              <input v-model="loginUser" autocomplete="username" placeholder="用户名">
              <label>密码</label>
              <input v-model="loginPass" type="password" autocomplete="current-password" placeholder="••••••••" @keydown.enter="doLogin">
              <button class="wing-btn" :disabled="pending" @click="doLogin"><span class="wing l"></span>{{ pending ? '振翅中…' : '展翼登录' }}<span class="wing r"></span></button>
              <span class="op" @click="toggleForm">首次使用？去注册</span>
            </div>
          </Transition>

          <div id="auth-msg" class="msg" :class="{ err: !!authErr }">{{ authErr }}</div>
        </div>
      </div>
    </div>
  </main>
</template>

<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../composables/useApi.js'
import { useCelestial } from '../composables/useCelestial.js'
import HaloOrrery from '../effects/HaloOrrery.vue'
import SplitTitle from './SplitTitle.vue'

const emit = defineEmits(['authenticated'])

const HERO = { w: 1920, h: 1080, px: 0.30, py: 0.40, halo: [0.319, 0.315, 0.2], orb: [0.349, 0.598, 0.07], sun: [0.396, -0.02] }
const TAGLINES = [
  '羽落之处，皆有回响',
  '记得每一句玩笑，守住每一个约定',
  '在群聊的云端，为你守望',
  '你的天使系群聊伙伴',
]

const { fx } = useCelestial()
const bgRef = ref(null)
const imgRef = ref(null)
const crestRef = ref(null)
const isRegister = ref(false)
const regUser = ref('')
const regPass = ref('')
const loginUser = ref('')
const loginPass = ref('')
const authErr = ref('')
const shake = ref(false)
const pending = ref(false)
const typed = ref('')
const par = ref({ x: 0, y: 0 })
const wide = ref(window.innerWidth > 860)

const showLiveHalo = computed(() => fx.value === 'full' && wide.value)
const parStyle = computed(() => (fx.value === 'off'
  ? {}
  : { transform: `translate3d(${(par.value.x * -14).toFixed(1)}px, ${(par.value.y * -10).toFixed(1)}px, 0) scale(1.03)` }))

let alignTimer = 0
let typeTimer = 0
let parRaf = 0
let parTarget = { x: 0, y: 0 }

function alignHero() {
  const bg = bgRef.value
  const img = imgRef.value
  if (!bg || !img) return
  const W = bg.clientWidth
  const H = bg.clientHeight
  const mobile = window.innerWidth <= 860
  wide.value = !mobile
  const px = mobile ? 0.31 : HERO.px
  const py = mobile ? 0.30 : HERO.py
  const s = Math.max(W / HERO.w, H / HERO.h)
  const dw = HERO.w * s
  const dh = HERO.h * s
  const ox = (W - dw) * px
  const oy = (H - dh) * py
  const at = f => [ox + f[0] * dw, oy + f[1] * dh]
  const [hx, hy] = at(HERO.halo)
  const [qx, qy] = at(HERO.orb)
  const [sx, sy] = at(HERO.sun)
  const st = bg.style
  st.setProperty('--hpx', hx.toFixed(1) + 'px')
  st.setProperty('--hpy', hy.toFixed(1) + 'px')
  st.setProperty('--hs', (HERO.halo[2] * dw).toFixed(0) + 'px')
  st.setProperty('--opx', qx.toFixed(1) + 'px')
  st.setProperty('--opy', qy.toFixed(1) + 'px')
  st.setProperty('--os', (HERO.orb[2] * dw).toFixed(0) + 'px')
  st.setProperty('--spx', sx.toFixed(1) + 'px')
  st.setProperty('--spy', sy.toFixed(1) + 'px')
  img.style.setProperty('--hx', ((hx / W) * 100).toFixed(1) + '%')
  img.style.setProperty('--hy', ((hy / H) * 100).toFixed(1) + '%')
}

function onResize() {
  clearTimeout(alignTimer)
  alignTimer = setTimeout(alignHero, 100)
}

function onMove(e) {
  parTarget = { x: e.clientX / window.innerWidth - 0.5, y: e.clientY / window.innerHeight - 0.5 }
  if (!parRaf) parRaf = requestAnimationFrame(parStep)
}
function parStep() {
  const p = par.value
  const nx = p.x + (parTarget.x - p.x) * 0.08
  const ny = p.y + (parTarget.y - p.y) * 0.08
  par.value = { x: nx, y: ny }
  parRaf = Math.abs(nx - parTarget.x) + Math.abs(ny - parTarget.y) > 0.001 ? requestAnimationFrame(parStep) : 0
}

// 打字机标语：逐字打出 → 停留 → 逐字擦除 → 下一句
function runTypewriter() {
  let li = 0
  let ci = 0
  let dir = 1
  const tick = () => {
    const line = TAGLINES[li]
    ci += dir
    typed.value = line.slice(0, ci)
    let delay = dir > 0 ? 95 : 38
    if (dir > 0 && ci >= line.length) { dir = -1; delay = 2600 }
    else if (dir < 0 && ci <= 0) { dir = 1; li = (li + 1) % TAGLINES.length; delay = 420 }
    typeTimer = setTimeout(tick, delay)
  }
  tick()
}

async function checkAuthStatus() {
  try {
    const d = await api('/auth/status')
    isRegister.value = !d.registered
  } catch {
    // 后端不可达时保留默认登录表单
  }
}

function toggleForm() {
  isRegister.value = !isRegister.value
  authErr.value = ''
}

function crestCenter() {
  const el = crestRef.value && crestRef.value.$el
  if (!el) return { x: window.innerWidth / 2, y: window.innerHeight / 2 }
  const r = el.getBoundingClientRect()
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
}

async function succeed(tokenValue) {
  const origin = crestCenter()
  if (crestRef.value && crestRef.value.ascend) crestRef.value.ascend()
  emit('authenticated', tokenValue, origin)
}

function fail(e) {
  authErr.value = e.message
  shake.value = false
  requestAnimationFrame(() => { shake.value = true })
}

async function doRegister() {
  authErr.value = ''
  pending.value = true
  try {
    const d = await api('/auth/register', {
      method: 'POST',
      body: { username: regUser.value.trim(), password: regPass.value },
    })
    await succeed(d.token)
  } catch (e) {
    fail(e)
  } finally {
    pending.value = false
  }
}

async function doLogin() {
  authErr.value = ''
  pending.value = true
  try {
    const d = await api('/auth/login', {
      method: 'POST',
      body: { username: loginUser.value.trim(), password: loginPass.value },
    })
    await succeed(d.token)
  } catch (e) {
    fail(e)
  } finally {
    pending.value = false
  }
}

onMounted(() => {
  nextTick(alignHero)
  window.addEventListener('resize', onResize, { passive: true })
  window.addEventListener('pointermove', onMove, { passive: true })
  checkAuthStatus()
  runTypewriter()
})

onUnmounted(() => {
  clearTimeout(alignTimer)
  clearTimeout(typeTimer)
  if (parRaf) cancelAnimationFrame(parRaf)
  window.removeEventListener('resize', onResize)
  window.removeEventListener('pointermove', onMove)
})
</script>
