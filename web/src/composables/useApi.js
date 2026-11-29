import { computed, reactive, ref } from 'vue'

const TOKEN_KEY = 'plumebot_admin_token'

const token = ref(localStorage.getItem(TOKEN_KEY) || '')
const username = ref('管理员')
const toast = reactive({ msg: '', ok: false })
const busyCount = ref(0)

let flashTimer = null
let unauthorizedHandler = null

// 提示停留时长（App 的提示条倒计时光带与之同步）
export const TOAST_OK_MS = 1800
export const TOAST_ERR_MS = 3200

export function setUnauthorizedHandler(fn) {
  unauthorizedHandler = fn
}

export function flash(msg, ok = false) {
  clearTimeout(flashTimer)
  if (!msg) {
    toast.msg = ''
    toast.ok = false
    return
  }
  toast.msg = msg
  toast.ok = !!ok
  flashTimer = setTimeout(() => {
    toast.msg = ''
    toast.ok = false
  }, ok ? TOAST_OK_MS : TOAST_ERR_MS)
}

export function setToken(nextToken) {
  if (nextToken) {
    localStorage.setItem(TOKEN_KEY, nextToken)
    token.value = nextToken
  } else {
    localStorage.removeItem(TOKEN_KEY)
    token.value = ''
  }
}

export async function api(path, opts = {}) {
  const method = (opts.method || 'GET').toUpperCase()
  const headers = { 'Content-Type': 'application/json' }
  const curToken = token.value || localStorage.getItem(TOKEN_KEY) || ''
  if (curToken) {
    headers['Authorization'] = 'Bearer ' + curToken
  }
  if (!opts.quiet) {
    busyCount.value += 1
  }
  try {
    const res = await fetch('/api/v1' + path, {
      method,
      headers,
      cache: opts.cache || (method === 'GET' ? 'no-cache' : 'no-store'),
      signal: opts.signal,
      body: opts.body != null ? JSON.stringify(opts.body) : undefined,
    })
    const data = await res.json().catch(() => ({}))
    if (res.status === 401 && data.code === 4011 && curToken) {
      setToken('')
      if (unauthorizedHandler) {
        unauthorizedHandler()
      }
      const err = new Error(data.message || '登录已过期')
      err.code = data.code
      err.status = res.status
      throw err
    }
    if (data.code !== 0) {
      const err = new Error(data.message || ('请求失败 ' + res.status))
      err.code = data.code
      err.status = res.status
      throw err
    }
    return data.data
  } finally {
    if (!opts.quiet) {
      busyCount.value = Math.max(0, busyCount.value - 1)
    }
  }
}

export function fmtTime(unixSec) {
  if (!unixSec) return '—'
  return new Date(unixSec * 1000).toLocaleString('zh-CN', { hour12: false })
}

export function fmtLogTS(ts) {
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return String(ts || '')
  return d.toLocaleString('zh-CN', {
    hour12: false,
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

export function fmtHistTS(unixSec) {
  if (!unixSec) return '—'
  const d = new Date(unixSec * 1000)
  if (Number.isNaN(d.getTime())) return String(unixSec)
  const hm = String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0')
  return d.toDateString() === new Date().toDateString()
    ? '今天 ' + hm
    : (d.getMonth() + 1) + '月' + d.getDate() + '日 ' + hm
}

export function fmtBytes(n) {
  const num = Number(n || 0)
  if (!num) return '0 B'
  if (num < 1024) return num + ' B'
  if (num < 1048576) return (num / 1024).toFixed(1) + ' KB'
  return (num / 1048576).toFixed(2) + ' MB'
}

export function useApiState() {
  return {
    token,
    username,
    toast,
    isBusy: computed(() => busyCount.value > 0),
  }
}
