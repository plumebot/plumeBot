import { computed, ref } from 'vue'
import { api, flash } from './useApi.js'

export const PLATFORM_META = {
  onebot: {
    label: 'OneBot (NapCat)',
    title: 'OneBot v11 · NapCat',
    desc: '经典 QQ 群聊与私聊连接器，基于 WebSocket 对接 NapCat。',
  },
  qqbot: {
    label: 'QQ 官方机器人',
    title: 'QQ 官方机器人 · OpenAPI v2',
    desc: '腾讯官方机器人网关，支持沙箱调试与正式环境长连接。',
  },
}

const RESTORE_TAB_KEY = 'plumebot_restore_tab'
const RESTARTED_OK_KEY = 'plumebot_restarted_ok'

const restartReasons = ref([])
const agentRestartPending = ref(false)
const pendingAgentText = ref('')
const restarting = ref(false)
const restartMessage = ref('')

let pollTimer = null
let sawDown = false
let restartRequesting = false
let restartEpoch = 0

export function platformLabel(platform) {
  const key = String(platform || '').trim()
  if (!key) return '未指定'
  return PLATFORM_META[key]?.label || key
}

export function parseOptionalFloat(raw, label, min, max) {
  const s = String(raw ?? '').trim()
  if (s === '') {
    return { ok: true, value: null }
  }
  const n = Number(s)
  if (!Number.isFinite(n) || n < min || n > max) {
    return { ok: false, error: `${label} 必须为 ${min} ~ ${max} 之间的有效数字` }
  }
  return { ok: true, value: n }
}

export function parseNonNegInt(raw, label, emptyDefault = 0) {
  const s = String(raw ?? '').trim()
  if (s === '') {
    return { ok: true, value: emptyDefault }
  }
  if (!/^\d+$/.test(s)) {
    return { ok: false, error: `${label} 需为非负整数` }
  }
  const n = Number(s)
  if (!Number.isSafeInteger(n)) {
    return { ok: false, error: `${label} 数值超出合理范围` }
  }
  return { ok: true, value: n }
}

export function markRestartRequired(reason) {
  const text = String(reason || '').trim()
  if (!text) return
  if (!restartReasons.value.includes(text)) {
    restartReasons.value = [...restartReasons.value, text]
  }
}

export function dismissTransientReasons() {
  restartReasons.value = []
}

export function syncAgentsRestartState(agentListData) {
  const items = Array.isArray(agentListData?.items) ? agentListData.items : []
  const runtimeConfig = String(agentListData?.runtime_platform_config || agentListData?.runtime_platform || '').trim()
  const pending = items.find(it => it && it.is_active && it.restart_pending)
  if (pending) {
    agentRestartPending.value = true
    const name = pending.display_name || pending.name
    const targetCfg = String(pending.platform_config || pending.platform || '').trim()
    const runCfg = String(runtimeConfig || pending.active_platform_config || pending.active_platform || '').trim()
    pendingAgentText.value = `当前生效智能体「${name}」目标配置（${targetCfg}）与运行中配置（${runCfg}）不同`
  } else {
    agentRestartPending.value = false
    pendingAgentText.value = ''
    restartReasons.value = restartReasons.value.filter(
      r => r !== '跨平台切换当前智能体' && r !== '跨配置切换当前智能体' && r !== '修改活跃智能体绑定平台' && r !== '修改活跃智能体绑定配置',
    )
  }
}

export async function refreshRestartState() {
  try {
    const data = await api('/agents', { quiet: true })
    syncAgentsRestartState(data)
  } catch {
    // 静默忽略，避免影响登录或页面切换
  }
}

export function stopRestartPoll() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

export function clearRestartState() {
  restartEpoch += 1
  restartRequesting = false
  stopRestartPoll()
  restarting.value = false
  restartMessage.value = ''
  restartReasons.value = []
  agentRestartPending.value = false
  pendingAgentText.value = ''
  sawDown = false
}

export function consumeRestoredTab(fallback = 'cfg') {
  try {
    const tab = sessionStorage.getItem(RESTORE_TAB_KEY)
    if (tab) {
      sessionStorage.removeItem(RESTORE_TAB_KEY)
      return tab
    }
  } catch {
    // 忽略存储异常
  }
  return fallback
}

export function consumeRestartedFlag() {
  try {
    const flag = sessionStorage.getItem(RESTARTED_OK_KEY)
    if (flag) {
      sessionStorage.removeItem(RESTARTED_OK_KEY)
      return true
    }
  } catch {
    // 忽略存储异常
  }
  return false
}

export function markRestoreAfterRestart(tab) {
  try {
    if (tab) sessionStorage.setItem(RESTORE_TAB_KEY, tab)
    sessionStorage.setItem(RESTARTED_OK_KEY, '1')
  } catch {
    // 忽略存储异常
  }
}

export async function triggerGracefulRestart(currentTab = '') {
  if (restarting.value || restartRequesting) return false
  if (!window.confirm('确认立即优雅重启 PlumeBot 服务吗？\n在途消息与请求排空后将自动拉起新进程，就绪后页面会自动重连刷新。')) {
    return false
  }
  const epoch = restartEpoch
  restartRequesting = true
  try {
    await api('/system/restart', { method: 'POST', body: {} })
  } catch (e) {
    restartRequesting = false
    flash(e.message)
    return false
  }
  restartRequesting = false
  if (epoch !== restartEpoch) {
    return false
  }

  stopRestartPoll()
  sawDown = false
  restarting.value = true
  restartMessage.value = '正在通知服务排空连接并优雅重启，请稍候…'

  let attempts = 0
  const probe = async () => {
    if (epoch !== restartEpoch) {
      return
    }
    attempts += 1
    if (attempts > 40) {
      stopRestartPoll()
      restarting.value = false
      restartMessage.value = ''
      flash('等待服务重启恢复超时，请检查日志后手动刷新页面')
      return
    }
    try {
      const pingRes = await fetch('/ping', { cache: 'no-store' })
      if (!pingRes.ok) {
        sawDown = true
        restartMessage.value = '旧进程已退出，正在等待新进程监听端口…'
        pollTimer = setTimeout(probe, 1300)
        return
      }
      const st = await api('/system/update/status', { quiet: true })
      if (!sawDown && st && st.stage === 'restarting') {
        restartMessage.value = '旧进程正在排空退出，请稍候…'
        pollTimer = setTimeout(probe, 1200)
        return
      }
      if ((st && st.stage === 'idle') || sawDown) {
        stopRestartPoll()
        restartReasons.value = []
        agentRestartPending.value = false
        pendingAgentText.value = ''
        markRestoreAfterRestart(currentTab || 'cfg')
        restartMessage.value = '新进程已就绪，正在刷新控制台…'
        flash('服务已完成优雅重启，正在刷新页面…', true)
        setTimeout(() => window.location.reload(), 450)
        return
      }
    } catch (e) {
      if (epoch !== restartEpoch) {
        return
      }
      if (e && (e.status === 401 || e.code === 4011)) {
        stopRestartPoll()
        restarting.value = false
        restartMessage.value = ''
        return
      }
      if (e && e.status === 429) {
        restartMessage.value = '探测频率受限，稍后重试…'
        pollTimer = setTimeout(probe, 1800)
        return
      }
      sawDown = true
      restartMessage.value = '旧进程已退出，正在等待新进程监听端口…'
    }
    pollTimer = setTimeout(probe, 1300)
  }

  pollTimer = setTimeout(probe, 900)
  return true
}

const needsRestart = computed(() => agentRestartPending.value || restartReasons.value.length > 0)

const restartSummary = computed(() => {
  const parts = []
  if (pendingAgentText.value) {
    parts.push(pendingAgentText.value)
  }
  for (const r of restartReasons.value) {
    if (!parts.includes(r)) {
      parts.push(r)
    }
  }
  return parts.join('；')
})

export function useRestart() {
  return {
    needsRestart,
    agentRestartPending,
    restartReasons,
    restartSummary,
    restarting,
    restartMessage,
    markRestartRequired,
    dismissTransientReasons,
    syncAgentsRestartState,
    refreshRestartState,
    clearRestartState,
    triggerGracefulRestart,
  }
}
