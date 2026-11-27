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
    <symbol id="i-update" viewBox="0 0 24 24"><path d="M20 11a8 8 0 0 0-14.5-4.7M4 4v4.5h4.5M4 13a8 8 0 0 0 14.5 4.7M20 20v-4.5h-4.5"/></symbol>
    <symbol id="i-lock" viewBox="0 0 24 24"><rect x="5" y="10.5" width="14" height="10" rx="2.5"/><path d="M8.5 10.5V8a3.5 3.5 0 0 1 7 0v2.5M12 14.5v2"/></symbol>
    <symbol id="i-out" viewBox="0 0 24 24"><path d="M14 4.5h3.5A1.5 1.5 0 0 1 19 6v12a1.5 1.5 0 0 1-1.5 1.5H14M10 8l-4 4 4 4M6 12h9"/></symbol>
    <symbol id="i-menu" viewBox="0 0 24 24"><path d="M4 7h16M4 12h16M4 17h10"/></symbol>
  </svg>

  <FeatherSky :mode="isAuthed ? 'app' : 'auth'" />
  <span v-show="isBusy" id="app-busy"><svg><use href="#i-feather"/></svg>请求中…</span>

  <AuthView v-if="!isAuthed" @authenticated="enterApp" />

  <template v-else>
    <AppSidebar
      :active-tab="activeTab"
      :username="username"
      :nav-open="navOpen"
      @select="showTab"
      @logout="logout"
      @close="navOpen = false"
    />

    <main id="app-view">
      <div
        id="app-msg"
        class="msg"
        :class="{ ok: toast.msg && toast.ok, err: toast.msg && !toast.ok }"
        title="点击关闭"
        @click="flash('')"
      >{{ toast.msg }}</div>

      <div class="topbar">
        <button id="nav-toggle" class="nav-toggle" title="菜单" @click="navOpen = !navOpen">
          <svg class="ico"><use href="#i-menu"/></svg>
        </button>
        <div class="t-text">
          <div class="crumb"><i></i>PlumeBot · 管理台</div>
          <h1 id="page-title">{{ currentMeta[0] }}</h1>
          <p id="page-sub">{{ currentMeta[1] }}</p>
        </div>
      </div>

      <component :is="activeTabComponent" />
    </main>
  </template>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import FeatherSky from './components/FeatherSky.vue'
import AuthView from './components/AuthView.vue'
import AppSidebar from './components/AppSidebar.vue'
import HistoryTab from './components/tabs/HistoryTab.vue'
import GroupConfigTab from './components/tabs/GroupConfigTab.vue'
import PersonaTab from './components/tabs/PersonaTab.vue'
import GroupProfileTab from './components/tabs/GroupProfileTab.vue'
import JargonTab from './components/tabs/JargonTab.vue'
import MemberFactTab from './components/tabs/MemberFactTab.vue'
import BotStateTab from './components/tabs/BotStateTab.vue'
import LogsTab from './components/tabs/LogsTab.vue'
import SystemTab from './components/tabs/SystemTab.vue'
import PasswordTab from './components/tabs/PasswordTab.vue'
import { api, flash, setToken, setUnauthorizedHandler, useApiState } from './composables/useApi.js'

const TAB_META = {
  history: ['对话历史', 'bot 内存中的上下文窗口，以及已压缩的更早纪要'],
  cfg: ['群配置', '触发模式、精力与冷却节律——每个群一套羽翼'],
  persona: ['人格', 'bot 的灵魂模板，保存后下一条消息即生效'],
  profile: ['群画像', '群文化、活跃时段、话题与氛围'],
  jargon: ['黑话', '群内专属词汇表，帮 bot 听懂圈内话'],
  facts: ['成员事实', 'bot 记住的关于每位成员的小事'],
  state: ['运行态', '精力、连续回复与休息状态（只读）'],
  logs: ['日志', '按等级与 trace 追溯每一次振翅'],
  system: ['系统更新', '检查 GitHub 新版本压缩包，一键校验替换并优雅重启'],
  pwd: ['修改密码', '守护管理台的那把钥匙'],
}

const TAB_COMPONENTS = {
  history: HistoryTab,
  cfg: GroupConfigTab,
  persona: PersonaTab,
  profile: GroupProfileTab,
  jargon: JargonTab,
  facts: MemberFactTab,
  state: BotStateTab,
  logs: LogsTab,
  system: SystemTab,
  pwd: PasswordTab,
}

const { token, username, toast, isBusy } = useApiState()
const activeTab = ref('cfg')
const navOpen = ref(false)

const isAuthed = computed(() => !!token.value)
const currentMeta = computed(() => TAB_META[activeTab.value] || [activeTab.value, ''])
const activeTabComponent = computed(() => TAB_COMPONENTS[activeTab.value] || GroupConfigTab)

function showTab(name) {
  activeTab.value = name
  const meta = TAB_META[name] || [name, '']
  document.title = meta[0] + ' · PlumeBot 管理'
  navOpen.value = false
}

function enterApp(nextToken) {
  setToken(nextToken)
  showTab('cfg')
  api('/auth/me').then((d) => {
    username.value = d.username || '管理员'
  }).catch(() => {})
}

function logout() {
  setToken('')
  navOpen.value = false
  document.title = 'PlumeBot 管理'
}

function onKeyDown(e) {
  if (e.key === 'Escape') {
    navOpen.value = false
  }
}

onMounted(() => {
  setUnauthorizedHandler(() => {
    navOpen.value = false
    document.title = 'PlumeBot 管理'
  })
  window.addEventListener('keydown', onKeyDown)
  if (token.value) {
    enterApp(token.value)
  }
})

onUnmounted(() => {
  setUnauthorizedHandler(null)
  window.removeEventListener('keydown', onKeyDown)
})
</script>
