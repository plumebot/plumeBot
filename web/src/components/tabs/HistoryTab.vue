<template>
  <section id="tab-history">
    <div class="card">
      <h2>对话窗口（只读）</h2>
      <div class="row">
        <div>
          <label>活跃会话</label>
          <select v-model="selectedSession" @change="onPickSession">
            <option value="">{{ sessions.length ? '— 选择活跃会话 —' : '— 无活跃会话（bot 重启后窗口为空）—' }}</option>
            <option v-for="o in sessions" :key="o.key" :value="o.key">
              {{ o.key }}（{{ o.count }} 条{{ o.last_render ? ' · ' + o.last_render.slice(0, 20) : '' }}）
            </option>
          </select>
        </div>
        <div>
          <label>或手动输入会话键（群号 / private:QQ）</label>
          <input v-model="sessionKey" placeholder="如 123456789 或 private:10001" @keydown.enter="loadWindow">
        </div>
      </div>

      <div class="actions">
        <button @click="loadWindow">查看</button>
        <button class="gray" @click="loadSessions(false)">刷新会话列表</button>
      </div>

      <div class="hint">
        读取的是 bot 内存中的上下文窗口（每会话 ≤100 条，群聊=群号、私聊=private:QQ）；
        首屏显示最新的一页，可点「加载更早」往前翻；bot 重启后窗口清空即为空态。
        窗口上方为「更早的对话纪要」——该会话已压缩进摘要的旧对话（内存摘要链，随窗口一同刷新）。
      </div>

      <div v-if="summaries.length" id="hist-sum" class="sum-wrap">
        <div class="sum-head">更早的对话纪要（已压缩进摘要 · {{ summaries.length }} 条）</div>
        <div class="sum-list">
          <div v-for="(s, idx) in summaries" :key="idx" class="sum-card">
            <div class="sum-meta">摘要 · {{ fmtHistTS(s.created_at) }}</div>
            <div class="sum-text">{{ s.text }}</div>
            <div v-if="(s.keywords && s.keywords.length) || (s.decisions && s.decisions.length)" class="sum-chips">
              <span v-for="(k, ki) in (s.keywords || [])" :key="'k' + ki" class="chipk">{{ k }}</span>
              <span v-for="(d, di) in (s.decisions || [])" :key="'d' + di" class="chipd">{{ d }}</span>
            </div>
          </div>
        </div>
      </div>

      <div v-if="loaded" id="hist-list" ref="listRef" class="chat">
        <div v-if="!items.length" class="hist-empty">
          该会话暂无活跃窗口{{ summaries.length ? '（更早的对话见上方纪要）' : '——bot 重启后内存窗口与摘要链均为空' }}。
        </div>
        <div v-for="(m, idx) in visibleItems" :key="idx" class="chat-row" :class="m.is_self ? 'me' : 'other'">
          <div class="avatar">
            <img v-if="m.is_self" src="/static/seraph-avatar.webp" alt="">
            <template v-else>{{ (m.sender || '?').charAt(0) }}</template>
          </div>
          <div class="bubble-wrap">
            <div class="who">{{ m.sender }}<span class="ts">{{ fmtHistTS(m.send_at) }}</span></div>
            <div class="bubble">
              <template v-for="(seg, si) in splitMediaTokens(m.render)" :key="si">
                <span v-if="seg.media" class="med">{{ seg.text }}</span>
                <template v-else>{{ seg.text }}</template>
              </template>
            </div>
          </div>
        </div>
      </div>

      <div class="hist-more-bar">
        <button v-if="items.length && shown < items.length" class="gray" @click="loadOlder">加载更早</button>
        <span v-if="items.length" class="muted">{{ shown >= items.length ? '共 ' + items.length + ' 条' : '已显示 ' + shown + ' / ' + items.length + ' 条' }}</span>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import { api, flash, fmtHistTS } from '../../composables/useApi.js'

const HIST_PAGE = 20

const sessions = ref([])
const selectedSession = ref('')
const sessionKey = ref('')
const summaries = ref([])
const items = ref([])
const shown = ref(0)
const loaded = ref(false)
const listRef = ref(null)

const visibleItems = computed(() => {
  if (!items.value.length || !shown.value) return []
  return items.value.slice(-shown.value)
})

function splitMediaTokens(raw) {
  const text = String(raw ?? '')
  const re = /(\[(?:图片|语音|视频|文件)\])/g
  const parts = []
  let lastIdx = 0
  let match
  while ((match = re.exec(text)) !== null) {
    if (match.index > lastIdx) {
      parts.push({ media: false, text: text.slice(lastIdx, match.index) })
    }
    parts.push({ media: true, text: match[1] })
    lastIdx = re.lastIndex
  }
  if (lastIdx < text.length || parts.length === 0) {
    parts.push({ media: false, text: text.slice(lastIdx) })
  }
  return parts
}

async function loadSessions(quiet = false) {
  try {
    const d = await api('/sessions')
    sessions.value = d.items || []
    if (!quiet) {
      flash('已刷新会话列表：' + sessions.value.length + ' 个活跃会话', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

function onPickSession() {
  if (!selectedSession.value) return
  sessionKey.value = selectedSession.value
  loadWindow()
}

async function loadWindow() {
  const key = sessionKey.value.trim() || selectedSession.value
  if (!key) return flash('请选择或输入会话键')
  try {
    const d = await api('/sessions/' + encodeURIComponent(key) + '/window')
    const nextItems = d.items || []
    const nextSums = d.summaries || []
    summaries.value = nextSums
    items.value = nextItems
    shown.value = Math.min(HIST_PAGE, nextItems.length)
    loaded.value = true
    await nextTick()
    if (listRef.value) {
      listRef.value.scrollTop = listRef.value.scrollHeight
    }
    flash('已加载 ' + key + '：摘要 ' + nextSums.length + ' 条 · 窗口 ' + nextItems.length + ' 条', true)
  } catch (e) {
    flash(e.message)
  }
}

async function loadOlder() {
  if (!items.value.length || shown.value >= items.value.length) {
    return flash('已显示全部消息')
  }
  const el = listRef.value
  const oldH = el ? el.scrollHeight : 0
  const nextShown = Math.min(items.value.length, shown.value + HIST_PAGE)
  shown.value = nextShown
  await nextTick()
  if (el) {
    el.scrollTop += (el.scrollHeight - oldH)
  }
  if (nextShown >= items.value.length) {
    flash('已显示全部 ' + items.value.length + ' 条', true)
  }
}

onMounted(() => {
  loadSessions(true)
})
</script>
