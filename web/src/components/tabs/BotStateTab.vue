<template>
  <section id="tab-state">
    <div class="card">
      <h2>运行态（只读）</h2>
      <div class="dir-shell">
        <aside class="dir-pane">
          <div class="dir-head">
            <div class="dir-search">
              <svg class="ico"><use href="#i-search"/></svg>
              <input v-model="query" placeholder="搜群号 / 群名 / 昵称…">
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
                <span class="ag-badge" :class="it.has_state ? 'is-ok' : 'is-muted'">
                  {{ it.has_state ? '有运行态' : '暂无落库' }}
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
            请从左侧选择群聊或私聊会话查看精力、冷却与休息状态。
          </div>
          <template v-else>
            <div class="work-head">
              <div class="work-title">
                <h3>
                  <span>{{ currentEntry?.label || sessionKey }}</span>
                  <code>{{ sessionKey }}</code>
                  <span v-if="currentEntry?.is_private" class="ag-badge is-plat">私聊</span>
                </h3>
                <p>运行态在 bot 于该会话产生 auto 回复后才首次落库（只读展示）</p>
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

            <div id="state-summary" style="margin-top:0">
              <template v-if="status === 'idle'">
                群 ID 形如 <code>123456789</code>，私聊形如 <code>private:10001</code>。
              </template>
              <template v-else-if="status === 'ok'">
                <b>查询成功</b>：会话 {{ queriedKey }}
                ｜ 精力 {{ summary.energy }}
                ｜ 连续回复 {{ summary.consecutive }}
                ｜ 上次回复 {{ summary.lastReply }}
                ｜ 休息至 {{ summary.restUntil }}{{ summary.restRemain > 0 ? `（剩余 ${summary.restRemain}s）` : '' }}
              </template>
              <span v-else style="color:var(--rose)"><b>暂无运行态</b>：{{ errMsg }}</span>
            </div>

            <pre id="state-view" class="is-scroll">{{ rawJson }}</pre>
          </template>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import NameSyncEditor from '../NameSyncEditor.vue'
import { api, flash, fmtTime } from '../../composables/useApi.js'
import {
  fetchGroupSummaries,
  groupHasAlias,
  groupPrimaryLabel,
  matchText,
  saveGroupRemark,
  saveMemberRemark,
  syncDirectoryName,
} from '../../composables/useDirectory.js'

const SCOPES = [
  { id: 'state', label: '有运行态' },
  { id: 'all', label: '全部群聊' },
]

const groups = ref([])
const privStates = ref([])
const query = ref('')
const scope = ref('state')
const manualKey = ref('')
const sessionKey = ref('')
const savingRemark = ref(false)
const syncingName = ref(false)

const status = ref('idle')
const queriedKey = ref('')
const errMsg = ref('')
const rawJson = ref('')
const summary = reactive({
  energy: '—',
  consecutive: '—',
  lastReply: '—',
  restUntil: '—',
  restRemain: 0,
})

const mergedItems = computed(() => {
  const list = []
  for (const p of privStates.value) {
    const label = (p.remark || p.display_name || p.session_key).trim()
    list.push({
      key: p.session_key,
      user_id: p.user_id,
      is_private: true,
      has_state: true,
      display_name: p.display_name || '',
      remark: p.remark || '',
      label,
      sub: `私聊 ${p.user_id}${p.display_name && p.remark ? ' · ' + p.display_name : ''}`,
      last_active_at: p.last_active_at || 0,
    })
  }
  for (const g of groups.value) {
    list.push({
      key: g.group_id,
      is_private: false,
      has_state: !!g.has_bot_state,
      display_name: g.name || '',
      remark: g.remark || '',
      label: groupPrimaryLabel(g),
      sub: (groupHasAlias(g) ? g.group_id + ' · ' : '') + (g.profile_preview || '群聊会话'),
      last_active_at: g.last_active_at || 0,
    })
  }
  return list
})

const filteredItems = computed(() => {
  return mergedItems.value.filter((it) => {
    if (scope.value === 'state' && !it.has_state) return false
    return matchText([it.key, it.label, it.sub, it.remark].join(' '), query.value)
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

async function loadDirectory(quiet = true) {
  try {
    const res = await fetchGroupSummaries({ quiet })
    groups.value = res.items || []
    privStates.value = res.private_state_sessions || []
    if (!sessionKey.value) {
      const first = filteredItems.value[0] || mergedItems.value[0]
      if (first) {
        await selectSession(first.key, true)
      }
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectSession(key, quiet = true) {
  sessionKey.value = key
  await loadState(quiet)
}

function jumpManual() {
  const k = manualKey.value.trim()
  if (!k) return flash('请填写会话键（群 ID 或 private:QQ）')
  manualKey.value = ''
  selectSession(k, false)
}

async function loadState(quiet = false) {
  const key = sessionKey.value.trim()
  if (!key) return
  try {
    const d = await api('/sessions/' + encodeURIComponent(key) + '/state', { quiet })
    const raw = d.state ?? d
    rawJson.value = JSON.stringify(raw, null, 2)
    const s = raw && typeof raw === 'object' ? raw : {}
    const now = Math.floor(Date.now() / 1000)
    summary.energy = s.energy ?? '—'
    summary.consecutive = s.consecutive_count ?? '—'
    summary.lastReply = fmtTime(s.last_reply_at)
    summary.restUntil = fmtTime(s.rest_until)
    summary.restRemain = s.rest_until ? Math.max(0, s.rest_until - now) : 0
    queriedKey.value = key
    status.value = 'ok'
    if (!quiet) flash('运行态查询成功：' + key, true)
  } catch (e) {
    rawJson.value = ''
    errMsg.value = e.message
    status.value = 'err'
    if (!quiet) flash(e.message)
  }
}

async function refreshAll() {
  await loadDirectory(false)
  if (sessionKey.value) {
    await loadState(false)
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
    await loadDirectory(true)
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
    await loadDirectory(true)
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
  loadDirectory(true)
})
</script>
