<template>
  <section id="tab-history">
    <div class="card">
      <h2>对话窗口（只读）</h2>
      <div class="dir-shell">
        <aside class="dir-pane">
          <div class="dir-head">
            <div class="dir-search">
              <svg class="ico"><use href="#i-search"/></svg>
              <input v-model="query" placeholder="搜会话键 / 群名 / 昵称…">
            </div>
            <div class="dir-filters">
              <span
                v-for="sc in SCOPES"
                :key="sc.id"
                class="dir-chip gold"
                :class="{ on: scope === sc.id }"
                @click="scope = sc.id"
              >{{ sc.label }}</span>
            </div>
          </div>

          <div class="dir-list">
            <div v-if="!filteredItems.length" class="dir-empty">
              暂无匹配会话，可在下方手动输入会话键
            </div>
            <button
              v-for="it in filteredItems"
              :key="it.key"
              type="button"
              class="dir-item"
              :class="{ active: sessionKey === it.key }"
              @click="selectSession(it.key)"
            >
              <div class="dir-item-top">
                <span class="dir-name">{{ it.label }}</span>
                <span class="ag-badge" :class="it.active ? 'is-ok' : 'is-muted'">
                  {{ it.active ? (it.is_private ? `私聊 · ${it.count} 条` : `${it.count} 条`) : (it.is_private ? '历史私聊' : '历史群') }}
                </span>
              </div>
              <div class="dir-sub">{{ it.sub }}</div>
            </button>
          </div>

          <div class="dir-manual">
            <input v-model="manualKey" placeholder="群号或 private:QQ…" @keydown.enter.prevent="jumpManual">
            <button class="gray" type="button" @click="jumpManual">查看</button>
          </div>
        </aside>

        <div class="work-pane">
          <div v-if="!sessionKey" class="work-empty">
            请从左侧选择活跃会话或历史群聊/私聊，查看上下文窗口与压缩摘要纪要。
          </div>
          <template v-else>
            <div class="work-head">
              <div class="work-title">
                <h3>
                  <span>{{ currentEntry?.label || sessionKey }}</span>
                  <code>{{ sessionKey }}</code>
                  <span v-if="currentEntry?.is_private" class="ag-badge is-plat">私聊</span>
                  <span v-if="currentEntry?.active" class="ag-badge is-ok">活跃窗口 {{ currentEntry.count }} 条</span>
                </h3>
                <p>
                  <template v-if="currentEntry?.display_name && currentEntry?.remark">原名称：{{ currentEntry.display_name }} · </template>
                  内存窗口每会话 ≤100 条；首屏显示最新一页，可点「加载更早」往前翻；重启后窗口为空时仍可查看下方摘要热链。
                </p>
              </div>
              <div class="work-ops">
                <NameSyncEditor
                  v-if="remarkTarget"
                  :manual-name="currentEntry?.remark || ''"
                  :platform-name="currentEntry?.display_name || ''"
                  :target-label="remarkTarget.isPrivate ? '私聊用户' : '群聊'"
                  :target-id="remarkTarget.isPrivate ? remarkTarget.userId : remarkTarget.groupId"
                  :saving="savingRemark"
                  :syncing="syncingName"
                  :placeholder="remarkTarget.isPrivate ? '为该私聊用户更改名称' : '为该群更改名称'"
                  @save="onSaveRemark"
                  @sync="onSyncName"
                />
                <button class="gray mini-btn" type="button" @click="refreshAll">刷新</button>
              </div>
            </div>

            <div v-if="summaries.length" id="hist-sum" class="sum-wrap" style="margin-top:0">
              <div class="sum-head">更早的对话纪要（已压缩进摘要 · {{ summaries.length }} 条）</div>
              <div class="sum-list is-scroll">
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
          </template>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import NameSyncEditor from '../NameSyncEditor.vue'
import { api, flash, fmtHistTS } from '../../composables/useApi.js'
import {
  fetchGroupSummaries,
  groupHasAlias,
  groupPrimaryLabel,
  matchText,
  saveGroupRemark,
  saveMemberRemark,
  sessionPrimaryLabel,
  syncDirectoryName,
} from '../../composables/useDirectory.js'

const HIST_PAGE = 20
const SCOPES = [
  { id: 'all', label: '全部会话' },
  { id: 'active', label: '仅活跃窗口' },
  { id: 'group', label: '群聊' },
  { id: 'private', label: '私聊' },
]

const sessions = ref([])
const groups = ref([])
const privSessions = ref([])
const query = ref('')
const scope = ref('all')
const manualKey = ref('')
const sessionKey = ref('')
const savingRemark = ref(false)
const syncingName = ref(false)

const summaries = ref([])
const items = ref([])
const shown = ref(0)
const loaded = ref(false)
const listRef = ref(null)

const visibleItems = computed(() => {
  if (!items.value.length || !shown.value) return []
  return items.value.slice(-shown.value)
})

const mergedItems = computed(() => {
  const list = []
  const seen = new Set()
  for (const s of sessions.value) {
    seen.add(s.key)
    const isPrivate = String(s.key || '').startsWith('private:')
    const label = sessionPrimaryLabel(s)
    const hasAlias = !!(s.remark || s.display_name)
    list.push({
      key: s.key,
      is_private: isPrivate,
      active: true,
      count: s.count || 0,
      display_name: s.display_name || '',
      remark: s.remark || '',
      label,
      sub: (hasAlias ? s.key + ' · ' : '') + (s.last_render || '活跃会话'),
    })
  }
  for (const p of privSessions.value) {
    if (seen.has(p.session_key)) continue
    seen.add(p.session_key)
    const label = (p.remark || p.display_name || p.session_key).trim()
    const hasAlias = !!(p.remark || p.display_name)
    list.push({
      key: p.session_key,
      is_private: true,
      active: false,
      count: 0,
      display_name: p.display_name || '',
      remark: p.remark || '',
      label,
      sub: (hasAlias ? p.user_id + ' · ' : '') + '历史私聊（可查归档纪要）',
    })
  }
  for (const g of groups.value) {
    if (seen.has(g.group_id)) continue
    list.push({
      key: g.group_id,
      is_private: false,
      active: false,
      count: 0,
      display_name: g.name || '',
      remark: g.remark || '',
      label: groupPrimaryLabel(g),
      sub: (groupHasAlias(g) ? g.group_id + ' · ' : '') + (g.profile_preview || '已知群聊（可查归档纪要）'),
    })
  }
  return list
})

const filteredItems = computed(() => {
  return mergedItems.value.filter((it) => {
    if (scope.value === 'active' && !it.active) return false
    if (scope.value === 'group' && it.is_private) return false
    if (scope.value === 'private' && !it.is_private) return false
    return matchText([it.key, it.label, it.sub, it.display_name, it.remark].join(' '), query.value)
  })
})

const currentEntry = computed(() => mergedItems.value.find(it => it.key === sessionKey.value) || null)

const remarkTarget = computed(() => {
  const k = sessionKey.value.trim()
  if (!k) return null
  if (k.startsWith('private:')) {
    const uid = k.slice('private:'.length).trim()
    return uid ? { isPrivate: true, userId: uid } : null
  }
  return { isPrivate: false, groupId: k }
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
    const [sessRes, dirRes] = await Promise.all([
      api('/sessions', { quiet }),
      fetchGroupSummaries({ quiet: true }),
    ])
    sessions.value = sessRes.items || []
    groups.value = dirRes.items || []
    privSessions.value = dirRes.private_sessions || []
    if (!sessionKey.value && mergedItems.value.length) {
      await selectSession(mergedItems.value[0].key, true)
    }
    if (!quiet) {
      flash('已刷新会话列表：' + sessions.value.length + ' 个活跃会话', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectSession(key, quiet = true) {
  sessionKey.value = key
  await loadWindow(quiet)
}

function jumpManual() {
  const k = manualKey.value.trim()
  if (!k) return flash('请填写会话键（群号或 private:QQ）')
  manualKey.value = ''
  selectSession(k, false)
}

async function loadWindow(quiet = false) {
  const key = sessionKey.value.trim()
  if (!key) return flash('请选择或输入会话键')
  try {
    const d = await api('/sessions/' + encodeURIComponent(key) + '/window', { quiet })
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
    if (!quiet) {
      flash('已加载 ' + key + '：摘要 ' + nextSums.length + ' 条 · 窗口 ' + nextItems.length + ' 条', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function refreshAll() {
  await loadSessions(false)
  if (sessionKey.value) {
    await loadWindow(true)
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

async function onSaveRemark(nextRemark, done) {
  const target = remarkTarget.value
  if (!target) return
  savingRemark.value = true
  try {
    if (target.isPrivate) {
      await saveMemberRemark('', target.userId, nextRemark)
    } else {
      await saveGroupRemark(target.groupId, nextRemark)
    }
    flash(nextRemark ? '名称已更改' : '已恢复默认名称', true)
    await loadSessions(true)
    done?.()
  } catch (e) {
    flash(e.message)
  } finally {
    savingRemark.value = false
  }
}

async function onSyncName(done) {
  const target = remarkTarget.value
  if (!target) return
  syncingName.value = true
  try {
    const res = await syncDirectoryName(
      target.isPrivate
        ? { targetType: 'private', userId: target.userId }
        : { targetType: 'group', groupId: target.groupId },
    )
    await loadSessions(true)
    flash('已同步最新名称：' + (res?.name || ''), true)
    done?.()
  } catch (e) {
    flash(e.message)
    done?.()
  } finally {
    syncingName.value = false
  }
}

onMounted(() => {
  loadSessions(true)
})
</script>
