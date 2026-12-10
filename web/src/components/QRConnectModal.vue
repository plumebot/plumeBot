<template>
  <Teleport to="body">
    <div v-if="open" class="qr-modal-scrim" @click.self="closeModal">
      <div class="qr-modal" role="dialog" aria-modal="true">
        <div class="qr-modal-head">
          <div>
            <h3>{{ modalTitle }}</h3>
            <p class="muted">目标配置：<code>{{ configName }}</code></p>
          </div>
          <button class="gray mini-btn" type="button" @click="closeModal">关闭</button>
        </div>

        <div class="qr-modal-body">
          <div v-if="loading && !session" class="qr-loading">正在向平台申请二维码…</div>

          <template v-else-if="session">
            <div class="qr-frame">
              <img v-if="session.qr_image" :src="session.qr_image" alt="连接二维码" class="qr-img">
              <div v-if="isTerminalOverlay" class="qr-overlay">
                <span>{{ statusText }}</span>
                <button class="mini-btn" type="button" @click="$emit('retry')">重新生成二维码</button>
              </div>
            </div>

            <div class="qr-status-pill" :class="statusClass">
              {{ statusText }}
            </div>

            <p v-if="countdownText" class="muted" style="margin-top:6px">
              {{ countdownText }}
            </p>
            <p v-if="accountHint" class="muted" style="margin-top:4px">
              已识别账号：<b>{{ accountHint }}</b>
            </p>

            <div v-if="session.qr_url" class="qr-link-row">
              <button class="gray mini-btn" type="button" @click="copyQRURL">复制授权链接</button>
            </div>
          </template>

          <div v-else-if="errorMsg" class="msg err" style="display:block;width:100%">
            {{ errorMsg }}
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { api, flash } from '../composables/useApi.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  session: { type: Object, default: null },
  loading: { type: Boolean, default: false },
  errorMsg: { type: String, default: '' },
})

const emit = defineEmits(['close', 'retry', 'succeeded'])

const status = ref('pending')
const message = ref('')
const accountHint = ref('')
const remainingSec = ref(0)

let pollTimer = null
let tickTimer = null
let activeSessionId = ''

const configName = computed(() => props.session?.config_name || '—')
const modalTitle = computed(() => {
  return props.session?.mode === 'create'
    ? 'QQ 官方机器人 · 扫码新建配置'
    : 'QQ 官方机器人 · 扫码绑定凭证'
})

const isTerminalOverlay = computed(() => status.value === 'expired' || status.value === 'error')

const statusText = computed(() => {
  if (message.value) return message.value
  switch (status.value) {
    case 'scanned':
      return '已扫码，请在手机 QQ 上点击确认…'
    case 'succeeded':
      return '连接成功，凭证已安全入库'
    case 'expired':
      return '二维码已过期，请重新生成'
    case 'error':
      return '扫码连接异常'
    default:
      return '等待手机 QQ 扫描二维码…'
  }
})

const statusClass = computed(() => {
  switch (status.value) {
    case 'scanned':
      return 'is-scanned'
    case 'succeeded':
      return 'is-ok'
    case 'expired':
    case 'error':
      return 'is-expired'
    default:
      return ''
  }
})

const countdownText = computed(() => {
  if (status.value === 'succeeded') {
    return '即将关闭弹窗并更新配置池…'
  }
  if (status.value === 'expired' || remainingSec.value <= 0) return ''
  return `二维码有效倒计时：${remainingSec.value} 秒`
})

function stopTimers() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
  if (tickTimer) {
    clearInterval(tickTimer)
    tickTimer = null
  }
}

async function cancelRemoteSession(sid) {
  if (!sid) return
  try {
    await api('/platforms/qr/sessions/' + encodeURIComponent(sid), { method: 'DELETE', quiet: true })
  } catch {
    // 静默忽略已销毁或过期的会话
  }
}

function closeModal() {
  const sid = activeSessionId
  stopTimers()
  activeSessionId = ''
  if (sid && status.value !== 'succeeded') {
    cancelRemoteSession(sid)
  }
  emit('close')
}

async function pollOnce() {
  if (!props.open || !activeSessionId) return
  const sid = activeSessionId
  try {
    const res = await api('/platforms/qr/sessions/' + encodeURIComponent(sid), { quiet: true })
    if (!props.open || sid !== activeSessionId) return
    status.value = res?.status || 'pending'
    message.value = res?.message || ''
    accountHint.value = res?.account_hint || ''
    if (status.value === 'succeeded') {
      stopTimers()
      activeSessionId = ''
      emit('succeeded', res)
      return
    }
    if (status.value === 'expired' || status.value === 'error') {
      stopTimers()
      return
    }
  } catch (e) {
    if (!props.open || sid !== activeSessionId) return
    status.value = 'error'
    message.value = e?.message || '轮询状态失败'
    stopTimers()
    return
  }
  pollTimer = setTimeout(pollOnce, 2000)
}

function startSessionLoop(sess) {
  stopTimers()
  activeSessionId = sess?.session_id || ''
  status.value = sess?.status || 'pending'
  message.value = sess?.message || ''
  accountHint.value = ''
  const exp = Number(sess?.expires_at || 0)
  remainingSec.value = exp > 0 ? Math.max(1, exp - Math.floor(Date.now() / 1000)) : 300

  if (!activeSessionId) return
  tickTimer = setInterval(() => {
    if (remainingSec.value > 0) {
      remainingSec.value -= 1
      if (remainingSec.value <= 0 && (status.value === 'pending' || status.value === 'scanned')) {
        status.value = 'expired'
        message.value = '二维码已过期，请重新生成'
        stopTimers()
      }
    }
  }, 1000)
  pollTimer = setTimeout(pollOnce, 2000)
}

async function copyQRURL() {
  const raw = props.session?.qr_url || ''
  if (!raw) return
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(raw)
      flash('已复制授权链接到剪贴板', true)
      return
    }
  } catch {
    // 回退到传统复制方案
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = raw
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    if (ok) {
      flash('已复制授权链接到剪贴板', true)
    } else {
      flash('复制失败，请手动在浏览器打开')
    }
  } catch {
    flash('复制失败，请手动在浏览器打开')
  }
}

watch(
  () => [props.open, props.session],
  ([isOpen, sess]) => {
    const nextSid = sess?.session_id || ''
    if (activeSessionId && (!isOpen || !nextSid || nextSid !== activeSessionId)) {
      const oldSid = activeSessionId
      stopTimers()
      activeSessionId = ''
      if (status.value !== 'succeeded') {
        cancelRemoteSession(oldSid)
      }
    }
    if (!isOpen) {
      stopTimers()
      return
    }
    if (nextSid && nextSid !== activeSessionId) {
      startSessionLoop(sess)
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  stopTimers()
  if (activeSessionId && status.value !== 'succeeded') {
    cancelRemoteSession(activeSessionId)
  }
})
</script>
