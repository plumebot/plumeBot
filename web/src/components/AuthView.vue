<template>
  <main id="auth-view">
    <div id="auth-bg" ref="bgRef" aria-hidden="true">
      <div class="hero-par">
        <img id="hero-img" ref="imgRef" src="/static/seraph.webp" alt="" decoding="async" @load="alignHero">
      </div>
      <div class="sun-rays"></div>
      <div class="hero-glow halo-glow"></div>
      <div class="hero-glow orb-glow"></div>
      <div class="hero-veil"></div>
    </div>

    <div class="auth-stage">
      <div class="auth-hero">
        <div class="eyebrow">SERAPH · ANGEL CONSOLE</div>
        <h1 class="brand-xl">PlumeBot</h1>
        <p class="tagline">羽落之处，皆有回响 · 你的天使系群聊伙伴</p>
        <div class="hero-pills">
          <span class="pill"><i></i>记忆</span>
          <span class="pill"><i></i>人格</span>
          <span class="pill"><i></i>节律</span>
        </div>
      </div>

      <div class="card auth-card">
        <h2 id="auth-title">{{ isRegister ? '首次使用：注册管理员' : '登录' }}</h2>
        <p class="sub">欢迎回到云端，守护者。</p>

        <div v-if="isRegister" id="register-form">
          <label>用户名</label>
          <input v-model="regUser" autocomplete="username" placeholder="给自己起个名字">
          <label>密码（至少 8 位）</label>
          <input v-model="regPass" type="password" autocomplete="new-password" placeholder="••••••••" @keydown.enter="doRegister">
          <button @click="doRegister">注册并登录</button>
          <span class="op" @click="toggleForm">已有账号？去登录</span>
        </div>

        <div v-else id="login-form">
          <label>用户名</label>
          <input v-model="loginUser" autocomplete="username" placeholder="用户名">
          <label>密码</label>
          <input v-model="loginPass" type="password" autocomplete="current-password" placeholder="••••••••" @keydown.enter="doLogin">
          <button @click="doLogin">展翼登录</button>
          <span class="op" @click="toggleForm">首次使用？去注册</span>
        </div>

        <div id="auth-msg" class="msg" :class="{ err: !!authErr }">{{ authErr }}</div>
      </div>
    </div>
  </main>
</template>

<script setup>
import { nextTick, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../composables/useApi.js'

const emit = defineEmits(['authenticated'])

const HERO = { w: 1920, h: 1080, px: 0.30, py: 0.40, halo: [0.319, 0.315, 0.2], orb: [0.349, 0.598, 0.07], sun: [0.396, -0.02] }

const bgRef = ref(null)
const imgRef = ref(null)
const isRegister = ref(false)
const regUser = ref('')
const regPass = ref('')
const loginUser = ref('')
const loginPass = ref('')
const authErr = ref('')

let alignTimer = 0

function alignHero() {
  const bg = bgRef.value
  const img = imgRef.value
  if (!bg || !img) return
  const W = bg.clientWidth
  const H = bg.clientHeight
  const mobile = window.innerWidth <= 860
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

async function doRegister() {
  authErr.value = ''
  try {
    const d = await api('/auth/register', {
      method: 'POST',
      body: { username: regUser.value.trim(), password: regPass.value },
    })
    emit('authenticated', d.token)
  } catch (e) {
    authErr.value = e.message
  }
}

async function doLogin() {
  authErr.value = ''
  try {
    const d = await api('/auth/login', {
      method: 'POST',
      body: { username: loginUser.value.trim(), password: loginPass.value },
    })
    emit('authenticated', d.token)
  } catch (e) {
    authErr.value = e.message
  }
}

onMounted(() => {
  nextTick(alignHero)
  window.addEventListener('resize', onResize, { passive: true })
  checkAuthStatus()
})

onUnmounted(() => {
  clearTimeout(alignTimer)
  window.removeEventListener('resize', onResize)
})
</script>
