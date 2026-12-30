<template>
  <svg width="0" height="0" style="position:absolute" aria-hidden="true" focusable="false">
    <symbol id="i-feather" viewBox="0 0 24 24"><path d="M21 2.5c-7.6.3-13.4 4.7-15 12.4L4.2 21.2l1.5.5 1.9-4.6c3 .4 6.9-.7 9.6-3.6-1.6.1-3-.2-4-.8 2.3-.3 4.7-1.3 6.3-3.2-1.3 0-2.4-.3-3.3-.8 2.6-.9 4.2-3 4.8-6.2z"/></symbol>
    <symbol id="i-chat" viewBox="0 0 24 24"><path d="M4 6.5A2.5 2.5 0 0 1 6.5 4h11A2.5 2.5 0 0 1 20 6.5v7a2.5 2.5 0 0 1-2.5 2.5H10l-4.5 4v-4H6.5A2.5 2.5 0 0 1 4 13.5z"/><path d="M8.5 9.5h7M8.5 12.5h4"/></symbol>
    <symbol id="i-sliders" viewBox="0 0 24 24"><path d="M4 7h9M17 7h3M4 17h3M11 17h9"/><circle cx="15" cy="7" r="2.2"/><circle cx="9" cy="17" r="2.2"/></symbol>
    <symbol id="i-group" viewBox="0 0 24 24"><circle cx="9" cy="8.5" r="3.2"/><path d="M3 19.5c.4-3.3 3-5.3 6-5.3s5.6 2 6 5.3"/><circle cx="17" cy="9.5" r="2.5"/><path d="M16.5 14.3c2.4.2 4.2 1.9 4.5 4.7"/></symbol>
    <symbol id="i-hash" viewBox="0 0 24 24"><path d="M10 4 8 20M16 4l-2 16M4.5 9h15M4 15h15"/></symbol>
    <symbol id="i-note" viewBox="0 0 24 24"><path d="M6.5 3.5h11v17l-5.5-3.6-5.5 3.6z"/><path d="M9.5 8h5M9.5 11h3"/></symbol>
    <symbol id="i-spark" viewBox="0 0 24 24"><path d="M12 3.5c.6 4.4 2.7 6.9 7.5 8.5-4.8 1.6-6.9 4.1-7.5 8.5-.6-4.4-2.7-6.9-7.5-8.5 4.8-1.6 6.9-4.1 7.5-8.5z"/><path d="M19 3.5v3M17.5 5h3"/></symbol>
    <symbol id="i-pulse" viewBox="0 0 24 24"><path d="M3 12.5h4l2.5-6 4.5 12 2.5-6H21"/></symbol>
    <symbol id="i-log" viewBox="0 0 24 24"><rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><path d="m7.5 10 2.5 2-2.5 2M12.5 14.5h4"/></symbol>
    <symbol id="i-nexus" viewBox="0 0 24 24"><circle cx="12" cy="12" r="2.6"/><circle cx="5.5" cy="6.5" r="2"/><circle cx="18.5" cy="6.5" r="2"/><circle cx="12" cy="19.5" r="2"/><path d="m7.2 7.8 3 2.5M16.8 7.8l-3 2.5M12 14.6v2.9"/></symbol>
    <symbol id="i-gauge" viewBox="0 0 24 24"><path d="M4.5 17.5a8.5 8.5 0 1 1 15 0"/><path d="m12 13 4.2-4.2"/><circle cx="12" cy="13.5" r="1.4"/></symbol>
    <symbol id="i-update" viewBox="0 0 24 24"><path d="M20 11a8 8 0 0 0-14.5-4.7M4 4v4.5h4.5M4 13a8 8 0 0 0 14.5 4.7M20 20v-4.5h-4.5"/></symbol>
    <symbol id="i-lock" viewBox="0 0 24 24"><rect x="5" y="10.5" width="14" height="10" rx="2.5"/><path d="M8.5 10.5V8a3.5 3.5 0 0 1 7 0v2.5M12 14.5v2"/></symbol>
    <symbol id="i-out" viewBox="0 0 24 24"><path d="M14 4.5h3.5A1.5 1.5 0 0 1 19 6v12a1.5 1.5 0 0 1-1.5 1.5H14M10 8l-4 4 4 4M6 12h9"/></symbol>
    <symbol id="i-menu" viewBox="0 0 24 24"><path d="M4 7h16M4 12h16M4 17h10"/></symbol>
    <symbol id="i-sun" viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2.5v2.2M12 19.3v2.2M2.5 12h2.2M19.3 12h2.2M5.3 5.3l1.6 1.6M17.1 17.1l1.6 1.6M5.3 18.7l1.6-1.6M17.1 6.9l1.6-1.6"/></symbol>
    <symbol id="i-moon" viewBox="0 0 24 24"><path d="M19.5 14.5A8 8 0 0 1 9.5 4.5a8 8 0 1 0 10 10z"/></symbol>
    <symbol id="i-wand" viewBox="0 0 24 24"><path d="m4 20 11-11M14 4.5v2M17.5 6.5l-1.4 1.4M19.5 10h-2M12 7l1.5 1.5"/><path d="M18 3l.6 1.4L20 5l-1.4.6L18 7l-.6-1.4L16 5l1.4-.6z"/></symbol>
    <symbol id="i-search" viewBox="0 0 24 24"><circle cx="11" cy="11" r="6.5"/><path d="m20 20-4.2-4.2"/></symbol>
    <symbol id="i-storm" viewBox="0 0 24 24"><path d="M7 4c3 1 4 4 3 7M13 3c2.5 2 3 5 1.5 8M18 6c1 2.5.5 5-1.5 7M6 14c2 1.5 2.5 4 1.5 6.5M12 14.5c1.5 1.5 1.6 3.8.5 6"/></symbol>
  </svg>

  <AetherSky :mode="isAuthed ? 'app' : 'auth'" />
  <FeatherSky :mode="isAuthed ? 'app' : 'auth'" />
  <CursorAura />
  <div class="scroll-rail" aria-hidden="true"><i :style="{ transform: `scaleX(${scrollK})` }"></i></div>

  <Transition name="busy">
    <span v-show="isBusy" id="app-busy"><span class="halo-sprite busy-glyph"></span>神谕处理中…</span>
  </Transition>

  <AuthView v-if="!isAuthed" @authenticated="onAuthenticated" />

  <template v-else>
    <AppSidebar
      :active-tab="activeTab"
      :username="username"
      :nav-open="navOpen"
      @select="showTab"
      @logout="logout"
      @close="navOpen = false"
      @oracle="oracleOpen = true"
    />

    <main id="app-view">
      <Transition name="toast">
        <div
          v-if="toast.msg"
          id="app-msg"
          :key="toast.msg"
          class="msg"
          :class="toast.ok ? 'ok' : 'err'"
          :style="{ '--life': (toast.ok ? TOAST_OK_MS : TOAST_ERR_MS) + 'ms' }"
          title="点击关闭"
          @click="flash('')"
        >{{ toast.msg }}<i class="toast-life"></i></div>
      </Transition>

      <div class="topbar">
        <div class="tb-sheen" aria-hidden="true"></div>
        <button id="nav-toggle" class="nav-toggle" title="菜单" @click="navOpen = !navOpen">
          <svg class="ico"><use href="#i-menu"/></svg>
        </button>
        <div class="t-text">
          <div class="crumb"><i></i>PlumeBot · 管理台<span class="crumb-sep">/</span><em>{{ TAB_LATIN[activeTab] }}</em></div>
          <h1 id="page-title"><SplitTitle :key="activeTab" :text="currentMeta[0]" /></h1>
          <p id="page-sub" :key="'s' + activeTab">{{ currentMeta[1] }}</p>
        </div>
        <CelestialClock class="tb-clock" />
        <HaloOrrery v-if="fx !== 'off' && showTopOrrery" class="tb-orrery" variant="mini" />
        <span v-else class="tb-orrery halo-sprite is-still"></span>
      </div>

      <Transition name="veil">
        <div v-if="restarting || needsRestart" class="restart-banner" :class="{ 'is-busy': restarting }">
          <div class="rb-main">
            <span v-if="restarting" class="halo-sprite rb-glyph" aria-hidden="true"></span>
            <span v-else class="rb-dot" aria-hidden="true"></span>
            <div class="rb-text">
              <strong>{{ restarting ? '正在优雅重启 PlumeBot 服务…' : '部分配置变更需要重启服务生效' }}</strong>
              <span>{{ restarting ? restartMessage : (restartSummary || '检测到平台切换或向量配置变更，重启后即刻接管。') }}</span>
            </div>
          </div>
          <div v-if="!restarting" class="rb-ops">
            <button id="global-restart-btn" type="button" @click="triggerGracefulRestart(activeTab)">立即优雅重启</button>
            <button
              v-if="!agentRestartPending && restartReasons.length"
              class="gray"
              type="button"
              @click="dismissTransientReasons"
            >稍后处理</button>
          </div>
        </div>
      </Transition>

      <Transition name="veil" mode="out-in">
        <component :is="activeTabComponent" :key="activeTab" @navigate="showTab" />
      </Transition>

      <footer class="app-foot">
        <span class="foot-orn"></span>
        <span>PlumeBot · Seraph Orrery</span>
        <button class="foot-k gray" type="button" @click="oracleOpen = true"><kbd>Ctrl</kbd><kbd>K</kbd> 神谕</button>
        <span class="foot-orn r"></span>
      </footer>
    </main>
  </template>

  <OraclePalette v-model:open="oracleOpen" :items="oracleItems" @run="runOracle" />
  <AscensionOverlay ref="ascensionRef" />
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import FeatherSky from './components/FeatherSky.vue'
import AuthView from './components/AuthView.vue'
import AppSidebar from './components/AppSidebar.vue'
import SplitTitle from './components/SplitTitle.vue'
import CelestialClock from './components/CelestialClock.vue'
import AetherSky from './effects/AetherSky.vue'
import CursorAura from './effects/CursorAura.vue'
import HaloOrrery from './effects/HaloOrrery.vue'
import AscensionOverlay from './effects/AscensionOverlay.vue'
import OraclePalette from './effects/OraclePalette.vue'
import HistoryTab from './components/tabs/HistoryTab.vue'
import GroupConfigTab from './components/tabs/GroupConfigTab.vue'
import PersonaTab from './components/tabs/PersonaTab.vue'
import GroupProfileTab from './components/tabs/GroupProfileTab.vue'
import JargonTab from './components/tabs/JargonTab.vue'
import MemberFactTab from './components/tabs/MemberFactTab.vue'
import BotStateTab from './components/tabs/BotStateTab.vue'
import LogsTab from './components/tabs/LogsTab.vue'
import MonitorTab from './components/tabs/MonitorTab.vue'
import NexusTab from './components/tabs/NexusTab.vue'
import SystemTab from './components/tabs/SystemTab.vue'
import PasswordTab from './components/tabs/PasswordTab.vue'
import { api, flash, setToken, setUnauthorizedHandler, useApiState, TOAST_OK_MS, TOAST_ERR_MS } from './composables/useApi.js'
import { FX_META, PHASE_META, burst, rapture, useCelestial } from './composables/useCelestial.js'
import {
  clearRestartState,
  consumeRestartedFlag,
  consumeRestoredTab,
  refreshRestartState,
  useRestart,
} from './composables/useRestart.js'

const TAB_META = {
  history: ['对话历史', 'bot 内存中的上下文窗口，以及已压缩的更早纪要'],
  cfg: ['群配置', '触发模式、精力与冷却节律——每个群一套羽翼'],
  persona: ['智能体与人格', '多智能体矩阵、灵魂模板、推理预算、AI 工具与平台绑定'],
  profile: ['群画像', '群文化、活跃时段、话题与氛围'],
  jargon: ['黑话', '群内专属词汇表，帮 bot 听懂圈内话'],
  facts: ['成员事实', 'bot 记住的关于每位成员的小事'],
  state: ['运行态', '精力、连续回复与休息状态（只读）'],
  nexus: ['模型与平台', '全局 LLM 模型端点池、向量召回底座与 IM 平台连接凭证'],
  monitor: ['资源监控', '主机算力、内存与外存状态'],
  logs: ['日志', '按等级与 trace 追溯每一次振翅'],
  system: ['系统更新', '检查 GitHub 新版本压缩包，一键校验替换并优雅重启'],
  pwd: ['修改密码', '守护管理台的那把钥匙'],
}

const TAB_LATIN = {
  history: 'MEMORIA', cfg: 'REGULA', persona: 'ANIMA', profile: 'COMMUNITAS', jargon: 'LINGUA',
  facts: 'FACTA', state: 'VITA', nexus: 'NEXUS', monitor: 'AETHER', logs: 'ANNALES', system: 'RENOVATIO', pwd: 'CLAVIS',
}

const TAB_ICONS = {
  history: 'i-chat', profile: 'i-group', jargon: 'i-hash', facts: 'i-note', cfg: 'i-sliders',
  persona: 'i-spark', state: 'i-pulse', nexus: 'i-nexus', monitor: 'i-gauge', logs: 'i-log', system: 'i-update', pwd: 'i-lock',
}

const TAB_COMPONENTS = {
  history: HistoryTab,
  cfg: GroupConfigTab,
  persona: PersonaTab,
  profile: GroupProfileTab,
  jargon: JargonTab,
  facts: MemberFactTab,
  state: BotStateTab,
  nexus: NexusTab,
  monitor: MonitorTab,
  logs: LogsTab,
  system: SystemTab,
  pwd: PasswordTab,
}

const { token, username, toast, isBusy } = useApiState()
const { fx, phase, cyclePhase, cycleFx, override } = useCelestial()
const {
  needsRestart,
  agentRestartPending,
  restartReasons,
  restartSummary,
  restarting,
  restartMessage,
  dismissTransientReasons,
  triggerGracefulRestart,
} = useRestart()
const activeTab = ref('cfg')
const navOpen = ref(false)
const oracleOpen = ref(false)
const ascensionRef = ref(null)
const scrollK = ref(0)
const showTopOrrery = ref(typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(min-width: 1101px)').matches : true)
let orreryMQ = null
let onOrreryMQChange = null

const isAuthed = computed(() => !!token.value)
const currentMeta = computed(() => TAB_META[activeTab.value] || [activeTab.value, ''])
const activeTabComponent = computed(() => TAB_COMPONENTS[activeTab.value] || GroupConfigTab)

const oracleItems = computed(() => {
  const tabs = isAuthed.value
    ? Object.keys(TAB_META).map(k => ({
      id: 'tab-' + k, group: '前往', title: TAB_META[k][0], sub: TAB_LATIN[k], icon: TAB_ICONS[k],
      keys: k + ' ' + TAB_META[k][1], run: () => showTab(k),
    }))
    : []
  const acts = [
    { id: 'phase', group: '天穹', title: '切换天穹相位', sub: '当前：' + (override.value === 'auto' ? '自动 · ' : '') + PHASE_META[phase.value].name, icon: 'i-sun', keys: 'theme dark night day 夜间 主题 昼夜', run: cyclePhase },
    { id: 'night', group: '天穹', title: '立即入夜', sub: 'NOCTURNE', icon: 'i-moon', keys: 'dark night 夜间 暗色', run: () => { override.value = 'night' } },
    { id: 'auto', group: '天穹', title: '随本地时间流转', sub: 'AUTO', icon: 'i-sun', keys: 'auto 自动', run: () => { override.value = 'auto' } },
    { id: 'fx', group: '圣光', title: '调整特效强度', sub: FX_META[fx.value], icon: 'i-wand', keys: 'fx effects 动画 性能 特效', run: cycleFx },
    { id: 'storm', group: '圣光', title: '召唤羽落风暴', sub: 'RAPTURE', icon: 'i-storm', keys: 'rapture feather storm 彩蛋 羽毛', run: rapture },
  ]
  if (isAuthed.value) {
    acts.push({ id: 'restart', group: '守护者', title: '优雅重启服务', sub: 'RESTART', icon: 'i-update', keys: 'restart reboot 重启 优雅重启', run: () => triggerGracefulRestart(activeTab.value) })
    acts.push({ id: 'logout', group: '守护者', title: '退出登录', sub: username.value, icon: 'i-out', keys: 'logout exit 退出', run: logout })
  }
  return [...tabs, ...acts]
})

function runOracle(it) {
  it && it.run && it.run()
}

function showTab(name) {
  activeTab.value = name
  const meta = TAB_META[name] || [name, '']
  document.title = meta[0] + ' · PlumeBot 管理'
  navOpen.value = false
  window.scrollTo({ top: 0, behavior: 'smooth' })
}

function enterApp(nextToken) {
  setToken(nextToken)
  const targetTab = consumeRestoredTab('cfg')
  showTab(TAB_COMPONENTS[targetTab] ? targetTab : 'cfg')
  if (consumeRestartedFlag()) {
    flash('服务已优雅重启并重新连接', true)
  }
  api('/auth/me').then((d) => {
    username.value = d.username || '管理员'
    refreshRestartState()
  }).catch(() => {})
}

async function onAuthenticated(nextToken, origin) {
  const fxRef = ascensionRef.value
  if (!fxRef) return enterApp(nextToken)
  await fxRef.play(origin && origin.x, origin && origin.y, () => enterApp(nextToken))
}

function logout() {
  burst(window.innerWidth / 2, window.innerHeight / 2, 14)
  clearRestartState()
  setToken('')
  navOpen.value = false
  document.title = 'PlumeBot 管理'
}

function onKeyDown(e) {
  if (e.key === 'Escape') {
    navOpen.value = false
  }
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    oracleOpen.value = !oracleOpen.value
  }
}

function onScroll() {
  const max = document.documentElement.scrollHeight - window.innerHeight
  scrollK.value = max > 4 ? Math.min(1, window.scrollY / max) : 0
}

onMounted(() => {
  setUnauthorizedHandler(() => {
    clearRestartState()
    navOpen.value = false
    document.title = 'PlumeBot 管理'
  })
  if (typeof window !== 'undefined' && window.matchMedia) {
    orreryMQ = window.matchMedia('(min-width: 1101px)')
    showTopOrrery.value = orreryMQ.matches
    onOrreryMQChange = (e) => { showTopOrrery.value = e.matches }
    orreryMQ.addEventListener('change', onOrreryMQChange)
  }
  window.addEventListener('keydown', onKeyDown)
  window.addEventListener('scroll', onScroll, { passive: true })
  if (token.value) {
    enterApp(token.value)
  }
})

onUnmounted(() => {
  setUnauthorizedHandler(null)
  if (orreryMQ && onOrreryMQChange) {
    orreryMQ.removeEventListener('change', onOrreryMQChange)
  }
  window.removeEventListener('keydown', onKeyDown)
  window.removeEventListener('scroll', onScroll)
})
</script>
