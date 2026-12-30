<template>
  <div id="nav-scrim" :class="{ on: navOpen }" @click="$emit('close')"></div>
  <aside id="app-bar" :class="{ open: navOpen }">
    <div class="brand" @click="poke">
      <div class="brand-ava" :class="{ poked }">
        <span class="halo-sprite brand-halo" aria-hidden="true"></span>
        <img src="/static/seraph-avatar.webp" alt="PlumeBot">
        <i class="orbit" aria-hidden="true"></i>
      </div>
      <div><b>PlumeBot</b><small>SERAPH · ORRERY</small></div>
    </div>

    <nav id="main-nav" ref="navRef">
      <span class="nav-rail" :class="{ 'is-tracking': railTracking }" :style="railStyle" aria-hidden="true"><i></i></span>
      <div v-for="g in GROUPS" :key="g.key" class="nav-section">
        <button
          class="gray nav-group"
          :class="{
            'is-collapsed': !openGroups[g.key],
            'has-active': groupHasActive(g),
          }"
          type="button"
          :aria-expanded="String(!!openGroups[g.key])"
          :aria-controls="'nav-grp-' + g.key"
          @click="toggleGroup(g.key)"
        >
          <i class="ng-dot" aria-hidden="true"></i>
          <span class="ng-title">{{ g.title }}</span>
          <i class="ng-rule" aria-hidden="true"></i>
          <em>{{ g.latin }}</em>
        </button>
        <div :id="'nav-grp-' + g.key" class="nav-fold" :class="{ 'is-collapsed': !openGroups[g.key] }">
          <div class="nav-fold-inner">
            <a
              v-for="it in g.items"
              :key="it.tab"
              class="nv"
              :class="{ active: activeTab === it.tab }"
              :data-tab="it.tab"
              :tabindex="openGroups[g.key] ? 0 : -1"
              role="button"
              @click="selectTab(it.tab)"
              @keydown.enter.prevent="selectTab(it.tab)"
              @keydown.space.prevent="selectTab(it.tab)"
            ><svg class="ico"><use :href="'#' + it.icon"/></svg><span class="nv-t">{{ it.label }}</span></a>
          </div>
        </div>
      </div>
    </nav>

    <div class="aether-box" :class="{ open: aetherOpen }">
      <button
        class="gray aether-trigger"
        type="button"
        :aria-expanded="String(aetherOpen)"
        aria-controls="aether-drawer-body"
        :title="aetherOpen ? '点击收拢' : '点击展开神谕与天穹圣光控制'"
        @click="toggleAether"
      >
        <svg class="ico aether-ico"><use href="#i-wand"/></svg>
        <span class="aether-title">天穹与神谕</span>
        <span class="aether-pill">{{ phaseLabel }} · {{ fxShortLabel }}</span>
      </button>
      <div id="aether-drawer-body" class="nav-fold" :class="{ 'is-collapsed': !aetherOpen }">
        <div class="nav-fold-inner">
          <div class="aether-body">
            <button
              class="gray oracle-btn"
              type="button"
              :tabindex="aetherOpen ? 0 : -1"
              @click="openOracle"
            >
              <svg class="ico"><use href="#i-search"/></svg>
              <span>召唤神谕</span>
              <kbd>Ctrl K</kbd>
            </button>
            <div class="side-tools">
              <button
                class="gray tool"
                type="button"
                :tabindex="aetherOpen ? 0 : -1"
                :title="'天穹相位：' + phaseTip + '（点击切换）'"
                @click="cyclePhase"
              >
                <svg class="ico"><use :href="isNight ? '#i-moon' : '#i-sun'"/></svg><span>{{ phaseLabel }}</span>
              </button>
              <button
                class="gray tool"
                type="button"
                :tabindex="aetherOpen ? 0 : -1"
                :title="FX_META[fx] + '（点击切换）'"
                @click="cycleFx"
              >
                <svg class="ico"><use href="#i-wand"/></svg><span>{{ fxShortLabel }}</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div class="side-user">
      <div class="u-ava" id="who-ava">{{ avatarChar }}</div>
      <div class="u-meta">
        <span id="whoami">{{ username }}</span>
        <span class="u-role">守护者 · Admin</span>
      </div>
      <a class="logout" @click="$emit('logout')" title="退出登录"><svg class="ico"><use href="#i-out"/></svg></a>
    </div>
  </aside>
</template>

<script setup>
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { flash } from '../composables/useApi.js'
import { FX_META, PHASE_META, burst, useCelestial } from '../composables/useCelestial.js'

const NAV_GROUPS_KEY = 'plumebot_nav_groups'
const AETHER_OPEN_KEY = 'plumebot_aether_open'

const props = defineProps({
  activeTab: {
    type: String,
    required: true,
  },
  username: {
    type: String,
    default: '管理员',
  },
  navOpen: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['select', 'logout', 'close', 'oracle'])

const GROUPS = [
  { key: 'memoria', title: '记忆与对话', latin: 'MEMORIA', items: [
    { tab: 'history', icon: 'i-chat', label: '对话历史' },
    { tab: 'profile', icon: 'i-group', label: '群画像' },
    { tab: 'jargon', icon: 'i-hash', label: '黑话' },
    { tab: 'facts', icon: 'i-note', label: '成员事实' },
  ] },
  { key: 'anima', title: '行为与灵魂', latin: 'ANIMA', items: [
    { tab: 'cfg', icon: 'i-sliders', label: '群配置' },
    { tab: 'persona', icon: 'i-spark', label: '智能体与人格' },
    { tab: 'state', icon: 'i-pulse', label: '运行态' },
  ] },
  { key: 'systema', title: '系统', latin: 'SYSTEMA', items: [
    { tab: 'nexus', icon: 'i-nexus', label: '模型与平台' },
    { tab: 'monitor', icon: 'i-gauge', label: '资源监控' },
    { tab: 'logs', icon: 'i-log', label: '日志' },
    { tab: 'system', icon: 'i-update', label: '系统更新' },
    { tab: 'pwd', icon: 'i-lock', label: '修改密码' },
  ] },
]

const ORACLE_LINES = [
  '「羽毛落下的地方，总会有人记得。」',
  '「我听见每一句玩笑，也守着每一个约定。」',
  '「精力有限，热爱无限——但请别 @ 我太多次。」',
  '「光环转得越快，说明我越想你。」',
  '「黑话学会了吗？我已经倒背如流。」',
  '「夜幕降临时，记得给群聊留一盏灯。」',
]

function findGroupKeyByTab(tab) {
  const found = GROUPS.find(g => g.items.some(it => it.tab === tab))
  return found ? found.key : 'anima'
}

function loadSavedGroups(defaultActiveKey) {
  const init = { memoria: false, anima: false, systema: false }
  try {
    const raw = localStorage.getItem(NAV_GROUPS_KEY)
    if (raw) {
      const parsed = JSON.parse(raw)
      if (parsed && typeof parsed === 'object') {
        for (const g of GROUPS) {
          if (typeof parsed[g.key] === 'boolean') init[g.key] = parsed[g.key]
        }
      }
    }
  } catch {
    // 忽略本地存储读取异常
  }
  if (defaultActiveKey) init[defaultActiveKey] = true
  return init
}

function saveGroupsState(state) {
  try {
    localStorage.setItem(NAV_GROUPS_KEY, JSON.stringify({
      memoria: !!state.memoria,
      anima: !!state.anima,
      systema: !!state.systema,
    }))
  } catch {
    // 忽略本地存储写入异常
  }
}

function loadSavedAether() {
  try {
    return localStorage.getItem(AETHER_OPEN_KEY) === '1'
  } catch {
    return false
  }
}

const { fx, phase, isNight, override, cyclePhase, cycleFx } = useCelestial()
const navRef = ref(null)
const railStyle = ref({ opacity: 0 })
const railTracking = ref(false)
const openGroups = reactive(loadSavedGroups(findGroupKeyByTab(props.activeTab)))
const aetherOpen = ref(loadSavedAether())
const poked = ref(false)
let pokes = 0
let trackRaf = 0
let trackUntil = 0

const avatarChar = computed(() => String(props.username || 'P').charAt(0).toUpperCase())
const phaseLabel = computed(() => PHASE_META[phase.value].name)
const phaseTip = computed(() => (override.value === 'auto' ? '自动 · ' : '') + phaseLabel.value)
const fxShortLabel = computed(() => FX_META[fx.value].split(' · ')[1] || FX_META[fx.value])

function groupHasActive(g) {
  return g.items.some(it => it.tab === props.activeTab)
}

function selectTab(tab) {
  emit('select', tab)
  emit('close')
}

function openOracle() {
  emit('oracle')
  emit('close')
}

function placeRail() {
  const nav = navRef.value
  if (!nav) return
  const activeGrpKey = findGroupKeyByTab(props.activeTab)
  if (!openGroups[activeGrpKey]) {
    railStyle.value = { ...railStyle.value, opacity: 0 }
    return
  }
  const el = nav.querySelector('.nv.active')
  if (!el) {
    railStyle.value = { opacity: 0 }
    return
  }
  let top = 0
  let cur = el
  while (cur && cur !== nav) {
    top += cur.offsetTop
    cur = cur.offsetParent
  }
  railStyle.value = { opacity: 1, transform: `translateY(${top}px)`, height: el.offsetHeight + 'px' }
}

function startRailTrack(durationMs = 380) {
  railTracking.value = true
  trackUntil = performance.now() + durationMs
  if (trackRaf) cancelAnimationFrame(trackRaf)
  const step = (now) => {
    placeRail()
    if (now < trackUntil) {
      trackRaf = requestAnimationFrame(step)
    } else {
      trackRaf = 0
      railTracking.value = false
      placeRail()
    }
  }
  trackRaf = requestAnimationFrame(step)
}

function toggleGroup(key) {
  openGroups[key] = !openGroups[key]
  saveGroupsState(openGroups)
  nextTick(() => startRailTrack(380))
}

function toggleAether() {
  aetherOpen.value = !aetherOpen.value
  try {
    localStorage.setItem(AETHER_OPEN_KEY, aetherOpen.value ? '1' : '0')
  } catch {
    // 忽略本地存储写入异常
  }
}

function poke(e) {
  pokes++
  poked.value = false
  requestAnimationFrame(() => { poked.value = true })
  burst(e.clientX, e.clientY, 6)
  if (pokes % 5 === 0) {
    flash(ORACLE_LINES[(pokes / 5 - 1) % ORACLE_LINES.length], true)
  }
}

watch(() => props.activeTab, (tab) => {
  const grpKey = findGroupKeyByTab(tab)
  if (!openGroups[grpKey]) {
    openGroups[grpKey] = true
    saveGroupsState(openGroups)
    nextTick(() => startRailTrack(380))
  } else {
    nextTick(placeRail)
  }
})

onMounted(() => {
  nextTick(placeRail)
  window.addEventListener('resize', placeRail, { passive: true })
})
onUnmounted(() => {
  if (trackRaf) cancelAnimationFrame(trackRaf)
  window.removeEventListener('resize', placeRail)
})
</script>
