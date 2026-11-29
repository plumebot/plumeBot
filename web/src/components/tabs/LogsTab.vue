<template>
  <section id="tab-logs">
    <div class="card">
      <h2>日志浏览</h2>
      <div class="lv-bar">
        <span
          v-for="lv in LOG_LEVELS"
          :key="lv"
          class="lv-chip"
          :class="{ on: enabledLevels.has(lv) }"
          :data-lv="lv"
          @click="toggleLogLevel(lv)"
        >{{ lv }}</span>
      </div>

      <div class="row">
        <div>
          <label>时间范围</label>
          <select v-model="rangeVal">
            <option value="all">全部</option>
            <option value="15m">最近 15 分钟</option>
            <option value="1h">最近 1 小时</option>
            <option value="today">今天</option>
          </select>
        </div>
        <div>
          <label>trace_id（管理端=IP；群=group:群号；私聊=private:QQ）</label>
          <input v-model="traceInput" placeholder="如 group:123456789" @keydown.enter="refreshLogs">
        </div>
      </div>

      <div class="actions">
        <button @click="refreshLogs">刷新</button>
        <button class="gray" @click="clearFilters">清空筛选</button>
        <button v-if="openKeys.size" class="gray" type="button" @click="openKeys.clear()">全部收起</button>
        <label class="log-acc-switch">
          <input v-model="accordion" type="checkbox" @change="onAccordionChange">
          <span>手风琴单行展开</span>
        </label>
        <span id="log-hint" class="muted">{{ hint }}</span>
      </div>

      <div id="log-list" ref="listRef">
        <div v-if="!enabledLevels.size" class="muted">未开启任何等级</div>
        <div v-else-if="!pageSlice.length" class="muted">暂无日志（点「刷新」查询）</div>
        <div
          v-for="(entry, idx) in pageSlice"
          v-else
          :key="rowKey(entry, idx)"
          class="log-row"
          :class="['lv-' + entry.level, { open: openKeys.has(rowKey(entry, idx)) }]"
          @click="toggleOpen(rowKey(entry, idx))"
        >
          <div class="log-main">
            <div class="log-head">
              <span class="log-ts">{{ fmtLogTS(entry.ts) }}</span>
              <span class="log-badge" :class="'lv-' + entry.level">{{ entry.level }}</span>
              <span class="log-chev" aria-hidden="true">▸</span>
            </div>
            <span class="log-msg">{{ entry.message }}</span>
          </div>
          <div v-if="openKeys.has(rowKey(entry, idx))" class="log-fields" @click.stop>
            <div class="log-fields-bar">
              <span>{{ fieldCount(entry) ? `结构化字段（${fieldCount(entry)} 项）` : '无附加结构化字段' }}</span>
              <button class="gray log-copy-btn" type="button" @click.stop="copyLogEntry(entry, rowKey(entry, idx))">
                {{ copiedKey === rowKey(entry, idx) ? '✓ 已复制' : '复制 JSON' }}
              </button>
            </div>
            <div v-if="entry.trace_id">
              trace_id:
              <span class="log-trace" @click.stop="filterByTrace(entry.trace_id)">{{ entry.trace_id }}</span>
            </div>
            <div v-for="(val, k) in (entry.fields || {})" :key="k">
              {{ k }}: {{ typeof val === 'string' ? val : JSON.stringify(val) }}
            </div>
          </div>
        </div>
      </div>

      <div v-if="enabledLevels.size" id="log-pager">
        <button class="gray" :disabled="page <= 1" @click="goPage(-1)">← 上一页</button>
        <span id="log-pageinfo" class="muted">
          {{ allMerged.length ? `第 ${page}/${totalPages} 页 ｜ 本页 ${pageSlice.length} 条 ｜ 已加载 ${allMerged.length} 条` : '无匹配日志' }}
        </span>
        <button class="gray" :disabled="page >= totalPages" @click="goPage(1)">下一页 →</button>
        <button v-if="page >= totalPages" class="gray" :disabled="loadingMore || !hasMore" @click="loadMoreLogs">
          {{ loadingMore ? '加载中...' : (hasMore ? '加载更早' : '已到最早') }}
        </button>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { api, flash, fmtLogTS } from '../../composables/useApi.js'

const LOG_LEVELS = ['info', 'warn', 'error', 'fatal', 'debug']
const LOG_PAGE_SIZE = 50
const LOG_HINT_DEFAULT = '开关只切换显示，点「刷新」才重新查询'

const enabledLevels = reactive(new Set(['info', 'warn', 'error', 'fatal']))
const cache = reactive({})
const more = reactive({})
const openKeys = reactive(new Set())
const accordion = ref(true)
const copiedKey = ref('')
const page = ref(1)
const rangeVal = ref('all')
const traceInput = ref('')
const lastQuery = ref({ range: {}, trace: '' })
const loadingMore = ref(false)
const hint = ref(LOG_HINT_DEFAULT)
const listRef = ref(null)

let reqSeq = 0
let refreshAbort = null
let moreAbort = null
let copyTimer = null

const allMerged = computed(() => {
  const all = []
  for (const lv of LOG_LEVELS) {
    if (!enabledLevels.has(lv)) continue
    for (const e of (cache[lv] || [])) {
      all.push(e)
    }
  }
  all.sort((a, b) => new Date(b.ts) - new Date(a.ts))
  return all
})

const totalPages = computed(() => Math.max(1, Math.ceil(allMerged.value.length / LOG_PAGE_SIZE)))

const pageSlice = computed(() => {
  const cur = Math.min(Math.max(1, page.value), totalPages.value)
  const start = (cur - 1) * LOG_PAGE_SIZE
  return allMerged.value.slice(start, start + LOG_PAGE_SIZE)
})

const hasMore = computed(() => LOG_LEVELS.some(l => enabledLevels.has(l) && !!more[l]))

function rowKey(entry, idx) {
  return `${entry.ts || ''}|${entry.level || ''}|${idx}`
}

function toggleOpen(key) {
  if (openKeys.has(key)) {
    openKeys.delete(key)
    return
  }
  if (accordion.value) {
    openKeys.clear()
  }
  openKeys.add(key)
}

function onAccordionChange() {
  if (accordion.value && openKeys.size > 1) {
    const last = Array.from(openKeys).pop()
    openKeys.clear()
    if (last) openKeys.add(last)
  }
}

function fieldCount(entry) {
  return (entry.trace_id ? 1 : 0) + Object.keys(entry.fields || {}).length
}

function fallbackCopyText(text) {
  const ta = document.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.opacity = '0'
  ta.style.pointerEvents = 'none'
  document.body.appendChild(ta)
  ta.select()
  let ok = false
  try {
    ok = document.execCommand('copy')
  } finally {
    ta.remove()
  }
  return ok
}

async function copyLogEntry(entry, key) {
  const payload = JSON.stringify(entry, null, 2)
  let ok = false
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(payload)
      ok = true
    }
  } catch {
    ok = false
  }
  if (!ok) {
    try {
      ok = fallbackCopyText(payload)
    } catch {
      ok = false
    }
  }
  if (!ok) {
    return flash('复制失败，请手动长按文本复制')
  }
  copiedKey.value = key
  clearTimeout(copyTimer)
  copyTimer = setTimeout(() => {
    if (copiedKey.value === key) copiedKey.value = ''
  }, 1500)
  flash('日志 JSON 已复制', true)
}

function toggleLogLevel(lv) {
  if (enabledLevels.has(lv)) enabledLevels.delete(lv)
  else enabledLevels.add(lv)
  page.value = 1
  openKeys.clear()
}

function computeRange() {
  const v = rangeVal.value
  if (v === 'all') return {}
  const now = new Date()
  if (v === 'today') {
    const d = new Date(now)
    d.setHours(0, 0, 0, 0)
    return { begin: d.toISOString() }
  }
  return { begin: new Date(now.getTime() - (v === '15m' ? 15 : 60) * 60000).toISOString() }
}

function fetchLogs(lv, range, trace, offset, signal) {
  const p = new URLSearchParams({ levels: lv, limit: '200', offset: String(offset) })
  if (range.begin) p.set('begin', range.begin)
  if (trace) p.set('trace_id', trace)
  return api('/logs?' + p.toString(), { signal })
}

async function refreshLogs() {
  const seq = ++reqSeq
  if (refreshAbort) { refreshAbort.abort(); refreshAbort = null }
  if (moreAbort) { moreAbort.abort(); moreAbort = null }
  loadingMore.value = false
  openKeys.clear()

  const ctrl = new AbortController()
  refreshAbort = ctrl

  const levels = LOG_LEVELS.filter(l => enabledLevels.has(l))
  const query = { range: computeRange(), trace: traceInput.value.trim() }
  if (!levels.length) {
    for (const k of Object.keys(cache)) delete cache[k]
    for (const k of Object.keys(more)) delete more[k]
    page.value = 1
    lastQuery.value = query
    hint.value = LOG_HINT_DEFAULT
    return
  }

  const nextCache = {}
  const nextMore = {}
  try {
    await Promise.all(levels.map(async (lv) => {
      const d = await fetchLogs(lv, query.range, query.trace, 0, ctrl.signal)
      nextCache[lv] = d.items || []
      nextMore[lv] = !!d.has_more
    }))
    if (seq !== reqSeq) return
    for (const lv of LOG_LEVELS) {
      cache[lv] = nextCache[lv] || []
      more[lv] = !!nextMore[lv]
    }
    lastQuery.value = query
    page.value = 1
    hint.value = LOG_HINT_DEFAULT
    flash('日志已刷新：' + levels.join('/'), true)
  } catch (e) {
    if (e && e.name === 'AbortError') return
    if (seq !== reqSeq) return
    hint.value = '刷新失败：' + e.message + '（当前仍显示上次缓存）'
    flash('日志刷新失败：' + e.message)
  } finally {
    if (refreshAbort === ctrl) refreshAbort = null
  }
}

async function loadMoreLogs() {
  if (loadingMore.value) return
  const seq = reqSeq
  const levels = LOG_LEVELS.filter(l => enabledLevels.has(l) && more[l])
  if (!levels.length) return flash('没有更早的日志了')

  const ctrl = new AbortController()
  moreAbort = ctrl
  loadingMore.value = true

  const { range, trace } = lastQuery.value
  const appended = {}
  const nextMore = {}
  try {
    await Promise.all(levels.map(async (lv) => {
      const d = await fetchLogs(lv, range, trace, (cache[lv] || []).length, ctrl.signal)
      appended[lv] = d.items || []
      nextMore[lv] = !!d.has_more
    }))
    if (seq !== reqSeq) return
    for (const lv of levels) {
      cache[lv] = (cache[lv] || []).concat(appended[lv])
      more[lv] = nextMore[lv]
    }
    hint.value = LOG_HINT_DEFAULT
    flash('已加载更早的日志', true)
  } catch (e) {
    if (e && e.name === 'AbortError') return
    if (seq !== reqSeq) return
    hint.value = '加载更早失败：' + e.message
    flash(e.message)
  } finally {
    if (moreAbort === ctrl) {
      moreAbort = null
      loadingMore.value = false
    }
  }
}

function goPage(delta) {
  page.value = Math.min(Math.max(1, page.value + delta), totalPages.value)
  openKeys.clear()
  if (listRef.value) {
    listRef.value.scrollIntoView({ block: 'nearest' })
  }
}

function clearFilters() {
  traceInput.value = ''
  rangeVal.value = 'all'
  refreshLogs()
}

function filterByTrace(id) {
  traceInput.value = id
  rangeVal.value = 'all'
  refreshLogs()
}

onMounted(() => {
  refreshLogs()
})

onUnmounted(() => {
  reqSeq++
  clearTimeout(copyTimer)
  if (refreshAbort) { refreshAbort.abort(); refreshAbort = null }
  if (moreAbort) { moreAbort.abort(); moreAbort = null }
})
</script>
