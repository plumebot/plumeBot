<template>
  <section id="tab-system">
    <div class="card">
      <h2>当前版本</h2>
      <div class="sys-grid">
        <div class="sys-box"><div class="k">版本号</div><div class="v" id="sys-ver">{{ versionInfo?.version || 'dev' }}</div></div>
        <div class="sys-box"><div class="k">目标平台</div><div class="v" id="sys-plat">{{ (versionInfo?.os || '—') + '/' + (versionInfo?.arch || '—') }}</div></div>
        <div class="sys-box"><div class="k">Commit</div><div class="v" id="sys-commit">{{ versionInfo?.commit ? String(versionInfo.commit).slice(0, 12) : 'unknown' }}</div></div>
        <div class="sys-box"><div class="k">构建时间</div><div class="v" id="sys-built">{{ versionInfo?.build_time || 'unknown' }}</div></div>
      </div>
      <div v-if="versionInfo && !versionInfo.can_update" id="sys-disable-hint" class="hint">
        {{ versionInfo.disable_reason || '当前环境不可执行在线更新（仅可查看远端版本）' }}
      </div>
      <div class="actions">
        <button class="gray" @click="loadSystemVersion(false)">刷新版本信息</button>
        <button
          id="sys-restart-btn"
          type="button"
          class="gray"
          :disabled="restartBtnDisabled"
          @click="triggerGracefulRestart('system')"
        >优雅重启服务</button>
      </div>
    </div>

    <div class="card">
      <h2>检查与在线升级</h2>
      <div class="actions">
        <button id="sys-check-btn" @click="checkReleases(true)">检查新版本</button>
        <button
          id="sys-proxy-btn"
          type="button"
          class="gray proxy-toggle"
          :class="{ 'is-on': useProxy }"
          :disabled="proxyBtnDisabled"
          :aria-pressed="String(useProxy)"
          title="切换是否使用内置加速代理（https://gh-proxy.com/）进行版本检查与更新下载"
          @click="toggleProxy"
        >
          <span class="proxy-dot" aria-hidden="true"></span>
          <span>使用代理：{{ useProxy ? '开' : '关' }}</span>
        </button>
        <span id="sys-check-meta" class="muted" style="margin-top:14px">{{ checkMeta }}</span>
      </div>

      <div v-if="checked && releases.length" id="sys-rel-panel" style="margin-top:12px">
        <div class="row">
          <div>
            <label>选择目标新版本</label>
            <select id="sys-rel-select" v-model="selectedTag">
              <option v-for="(it, idx) in releases" :key="it.tag" :value="it.tag">
                {{ it.tag }}{{ idx === 0 ? '（最新）' : '' }}{{ it.prerelease ? ' [预发布]' : '' }}
              </option>
            </select>
          </div>
          <div>
            <label>发布压缩包信息</label>
            <div id="sys-rel-meta" class="muted" style="padding:10px 0">
              {{ selectedRelease ? `${selectedRelease.asset_name || '—'} · ${fmtBytes(selectedRelease.asset_size)} · 发布于 ${fmtLogTS(selectedRelease.published_at)}` : '—' }}
            </div>
          </div>
        </div>
        <label>更新日志（Release Notes）</label>
        <div id="sys-rel-notes" class="rel-notes">
          {{ selectedRelease && selectedRelease.body && selectedRelease.body.trim() ? selectedRelease.body : '暂无更新说明' }}
        </div>
        <div class="actions">
          <button id="sys-upd-btn" :disabled="updateDisabled" @click="startUpdate">立即更新并重启</button>
        </div>
      </div>

      <div v-else-if="checked && !releases.length" id="sys-rel-empty" class="muted" style="margin-top:14px">
        当前已是最新版本，没有可用的升级包。
      </div>

      <div v-if="upStatus && upStatus.stage !== 'idle'" id="sys-up-panel" class="upd-panel">
        <div class="upd-head">
          <span id="sys-up-stage">{{ stageText }}</span>
          <span id="sys-up-pct" class="muted">{{ pctText }}</span>
        </div>
        <div class="upd-track"><div id="sys-up-bar" class="upd-fill" :style="{ width: pct + '%' }"></div></div>
        <div id="sys-up-msg" class="muted" style="margin-top:8px">{{ upStatus.message || '' }}</div>
        <div v-if="upStatus.error" id="sys-up-err" class="msg err" style="margin-top:10px;display:block">{{ upStatus.error }}</div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api, flash, fmtBytes, fmtLogTS } from '../../composables/useApi.js'
import { markRestoreAfterRestart, useRestart } from '../../composables/useRestart.js'

const STAGE_TEXT = {
  idle: '空闲',
  fetching: '正在获取版本清单',
  downloading: '正在下载压缩包',
  verifying: '正在校验 SHA256 并解压',
  prechecking: '正在预检新版本与配置兼容性',
  applying: '正在替换可执行文件与前端资源',
  restarting: '正在重启新版服务',
  failed: '更新失败',
}

const versionInfo = ref(null)
const releases = ref([])
const selectedTag = ref('')
const checked = ref(false)
const useProxy = ref(true)
const checkMeta = ref(defaultCheckMeta(true))
const upStatus = ref(null)

let timer = null
let restarting = false
let lastStage = 'idle'
let targetTag = ''
let proxyTouched = false

function defaultCheckMeta(proxyOn) {
  const mode = proxyOn ? '通道：内置加速代理已开启' : '通道：直连 GitHub'
  return mode + ' ｜ 仅列出严格高于当前版本的同平台发布包（含主程序与前端资源）'
}

const selectedRelease = computed(() => releases.value.find(x => x.tag === selectedTag.value) || releases.value[0] || null)

const pct = computed(() => Math.max(0, Math.min(100, Number(upStatus.value?.progress_percent || 0))))

const stageText = computed(() => {
  const st = upStatus.value
  if (!st) return ''
  return (STAGE_TEXT[st.stage] || st.stage) + (st.target_tag ? '（' + st.target_tag + '）' : '')
})

const pctText = computed(() => {
  const st = upStatus.value
  if (!st) return '0%'
  return st.total_bytes > 0
    ? `${pct.value}%（${fmtBytes(st.downloaded_bytes)} / ${fmtBytes(st.total_bytes)}）`
    : `${pct.value}%`
})

const { restarting: globalRestarting, triggerGracefulRestart } = useRestart()

const updateDisabled = computed(() => {
  if (globalRestarting.value || restarting) return true
  if (!versionInfo.value || !versionInfo.value.can_update) return true
  const st = upStatus.value?.stage
  return !!st && st !== 'idle' && st !== 'failed'
})

const restartBtnDisabled = computed(() => {
  if (globalRestarting.value || restarting) return true
  const st = upStatus.value?.stage
  return !!st && st !== 'idle' && st !== 'failed'
})

const proxyBtnDisabled = computed(() => restartBtnDisabled.value)

function toggleProxy() {
  if (proxyBtnDisabled.value) return
  useProxy.value = !useProxy.value
  proxyTouched = true
  if (!checked.value) {
    checkMeta.value = defaultCheckMeta(useProxy.value)
  }
  flash(useProxy.value ? '已开启代理加速' : '已切换为直连模式', true)
}

function stopPoll() {
  if (timer) {
    clearTimeout(timer)
    timer = null
  }
}

async function loadSystemVersion(quiet = false) {
  try {
    const d = await api('/system/version', { quiet: !!quiet })
    versionInfo.value = d
    if (!proxyTouched && typeof d?.use_proxy === 'boolean') {
      useProxy.value = d.use_proxy
      if (!checked.value) {
        checkMeta.value = defaultCheckMeta(useProxy.value)
      }
    }
    if (!quiet) flash('已刷新当前版本信息', true)
  } catch (e) {
    if (!quiet) flash(e.message)
  }
}

async function checkReleases(refresh = true) {
  try {
    const query = `refresh=${refresh ? 'true' : 'false'}&use_proxy=${useProxy.value ? 'true' : 'false'}`
    const d = await api('/system/releases?' + query)
    const items = d.items || []
    releases.value = items
    checked.value = true
    const src = d.source === 'mirror' ? '加速镜像' : 'GitHub API'
    const mode = d.use_proxy ? '代理加速' : '直连'
    checkMeta.value = `通道：${mode}（${src}） ｜ 检查于 ${fmtLogTS(d.checked_at)} ｜ 可升级版本 ${items.length} 个`
    if (!items.length) {
      selectedTag.value = ''
      flash('当前已是最新版本', true)
      return
    }
    selectedTag.value = items[0].tag
    flash('发现 ' + items.length + ' 个可升级版本', true)
  } catch (e) {
    flash(e.message)
  }
}

function applyStatusSnapshot(st) {
  upStatus.value = st
  if (st && st.stage !== 'idle') {
    lastStage = st.stage
    if (st.target_tag) targetTag = st.target_tag
    if (!proxyTouched && typeof st.use_proxy === 'boolean') {
      useProxy.value = st.use_proxy
    }
  }
}

async function startUpdate() {
  const tag = selectedTag.value
  if (!tag) return flash('请先检查并选择目标新版本')
  if (!window.confirm('确认下载并更新到 ' + tag + '？\n更新校验通过后将同步替换程序与前端资源并自动重启服务。')) return
  try {
    stopPoll()
    restarting = false
    const st = await api('/system/update', { method: 'POST', body: { tag, use_proxy: useProxy.value } })
    applyStatusSnapshot(st)
    flash('已启动更新任务：' + tag, true)
    timer = setTimeout(() => pollUpdateStatus(false), 1000)
  } catch (e) {
    flash(e.message)
  }
}

async function pollUpdateStatus(initial = false) {
  stopPoll()
  if (restarting) return
  try {
    const st = await api('/system/update/status', { quiet: true })
    applyStatusSnapshot(st)
    if (st.stage === 'restarting') {
      waitRestart(st.target_tag || targetTag)
      return
    }
    if (st.stage !== 'idle' && st.stage !== 'failed') {
      timer = setTimeout(() => pollUpdateStatus(false), 1000)
    }
  } catch {
    if (!initial && (lastStage === 'applying' || lastStage === 'restarting')) {
      waitRestart(targetTag)
    }
  }
}

function waitRestart(tag) {
  if (restarting) return
  restarting = true
  stopPoll()
  upStatus.value = {
    stage: 'restarting',
    target_tag: tag,
    progress_percent: 100,
    message: '正在重启新版服务并释放端口，请稍候（就绪后将自动刷新页面）…',
  }
  const oldVer = versionInfo.value ? versionInfo.value.version : ''
  let attempts = 0
  const probe = async () => {
    attempts++
    if (attempts > 40) {
      restarting = false
      upStatus.value = {
        ...upStatus.value,
        message: '等待服务恢复超时，请检查日志后手动刷新页面。',
      }
      flash('等待服务重启超时')
      return
    }
    try {
      const pingRes = await fetch('/ping', { cache: 'no-store' })
      if (pingRes.ok) {
        const ver = await api('/system/version', { quiet: true }).catch(() => null)
        if (ver && ((tag && ver.version === tag) || (!tag && oldVer && ver.version !== oldVer))) {
          markRestoreAfterRestart('system')
          flash('已更新至 ' + ver.version + '，即将刷新页面', true)
          setTimeout(() => window.location.reload(), 600)
          return
        }
      }
    } catch {
      // 旧进程关闭或新进程尚未监听，继续探测
    }
    timer = setTimeout(probe, 1500)
  }
  timer = setTimeout(probe, 1000)
}

onMounted(async () => {
  await loadSystemVersion(true)
  await pollUpdateStatus(true)
})

onUnmounted(() => {
  stopPoll()
  restarting = false
})
</script>
