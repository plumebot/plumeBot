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

    <button class="oracle-btn" type="button" @click="$emit('oracle')">
      <svg class="ico"><use href="#i-search"/></svg>
      <span>召唤神谕</span>
      <kbd>Ctrl K</kbd>
    </button>

    <nav id="main-nav" ref="navRef">
      <span class="nav-rail" :style="railStyle" aria-hidden="true"><i></i></span>
      <template v-for="g in GROUPS" :key="g.title">
        <div class="nav-group"><span>{{ g.title }}</span><em>{{ g.latin }}</em></div>
        <a
          v-for="it in g.items"
          :key="it.tab"
          class="nv"
          :class="{ active: activeTab === it.tab }"
          :data-tab="it.tab"
          @click="selectTab(it.tab)"
        ><svg class="ico"><use :href="'#' + it.icon"/></svg><span class="nv-t">{{ it.label }}</span></a>
      </template>
    </nav>

    <div class="side-tools">
      <button class="gray tool" type="button" :title="'天穹相位：' + phaseLabel + '（点击切换）'" @click="cyclePhase">
        <svg class="ico"><use :href="isNight ? '#i-moon' : '#i-sun'"/></svg><span>{{ phaseLabel }}</span>
      </button>
      <button class="gray tool" type="button" :title="FX_META[fx] + '（点击切换）'" @click="cycleFx">
        <svg class="ico"><use href="#i-wand"/></svg><span>{{ FX_META[fx].split(' · ')[1] }}</span>
      </button>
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
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { flash } from '../composables/useApi.js'
import { FX_META, PHASE_META, burst, useCelestial } from '../composables/useCelestial.js'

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
  { title: '记忆与对话', latin: 'MEMORIA', items: [
    { tab: 'history', icon: 'i-chat', label: '对话历史' },
    { tab: 'profile', icon: 'i-group', label: '群画像' },
    { tab: 'jargon', icon: 'i-hash', label: '黑话' },
    { tab: 'facts', icon: 'i-note', label: '成员事实' },
  ] },
  { title: '行为与灵魂', latin: 'ANIMA', items: [
    { tab: 'cfg', icon: 'i-sliders', label: '群配置' },
    { tab: 'persona', icon: 'i-spark', label: '智能体与人格' },
    { tab: 'state', icon: 'i-pulse', label: '运行态' },
  ] },
  { title: '系统', latin: 'SYSTEMA', items: [
    { tab: 'nexus', icon: 'i-nexus', label: '模型与平台' },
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

const { fx, phase, isNight, cyclePhase, cycleFx } = useCelestial()
const navRef = ref(null)
const railStyle = ref({ opacity: 0 })
const poked = ref(false)
let pokes = 0

const avatarChar = computed(() => String(props.username || 'P').charAt(0).toUpperCase())
const phaseLabel = computed(() => PHASE_META[phase.value].name)

function selectTab(tab) {
  emit('select', tab)
  emit('close')
}

function placeRail() {
  const nav = navRef.value
  if (!nav) return
  const el = nav.querySelector('.nv.active')
  if (!el) {
    railStyle.value = { opacity: 0 }
    return
  }
  railStyle.value = { opacity: 1, transform: `translateY(${el.offsetTop}px)`, height: el.offsetHeight + 'px' }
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

watch(() => props.activeTab, () => nextTick(placeRail))
onMounted(() => {
  nextTick(placeRail)
  window.addEventListener('resize', placeRail, { passive: true })
})
onUnmounted(() => window.removeEventListener('resize', placeRail))
</script>
