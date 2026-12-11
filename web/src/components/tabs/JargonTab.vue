<template>
  <section id="tab-jargon">
    <div class="card">
      <h2>群黑话</h2>
      <div class="dir-shell">
        <aside class="dir-pane">
          <div class="dir-head">
            <div class="dir-search">
              <svg class="ico"><use href="#i-search"/></svg>
              <input v-model="groupQuery" placeholder="搜群号 / 群名 / 画像…">
            </div>
            <div class="dir-filters">
              <span
                v-for="sc in GROUP_SCOPES"
                :key="sc.id"
                class="dir-chip"
                :class="{ on: groupScope === sc.id, warn: sc.id === 'pending', gold: sc.id !== 'pending' }"
                @click="groupScope = sc.id"
              >{{ sc.label }}</span>
            </div>
          </div>

          <div class="dir-list">
            <div v-if="!filteredGroups.length" class="dir-empty">
              暂无匹配的群聊，可在下方手动定位群 ID
            </div>
            <button
              v-for="g in filteredGroups"
              :key="g.group_id"
              type="button"
              class="dir-item"
              :class="{ active: gid === g.group_id }"
              @click="selectGroup(g.group_id)"
            >
              <div class="dir-item-top">
                <span class="dir-name">{{ groupPrimaryLabel(g) }}</span>
                <div class="ag-badges">
                  <span v-if="g.jargon_pending > 0" class="ag-badge is-warn">待审 {{ g.jargon_pending }}</span>
                  <span class="ag-pill">{{ g.jargon_total }} 词</span>
                </div>
              </div>
              <div class="dir-sub">
                <template v-if="groupHasAlias(g)">{{ g.group_id }} · </template>{{ g.profile_preview || '暂无群画像摘要' }}
              </div>
            </button>
          </div>

          <div class="dir-manual">
            <input v-model="manualGid" placeholder="定位新群 ID…" @keydown.enter.prevent="jumpManualGroup">
            <button class="gray" type="button" @click="jumpManualGroup">定位</button>
          </div>
        </aside>

        <div class="work-pane">
          <div v-if="!gid" class="work-empty">
            请从左侧目录选择一个群聊，或在左下角输入群 ID 查看并维护黑话词典。
          </div>
          <template v-else>
            <div class="work-head">
              <div class="work-title">
                <h3>
                  <span>{{ currentGroup ? groupPrimaryLabel(currentGroup) : gid }}</span>
                  <code>{{ gid }}</code>
                  <span v-if="currentGroup?.name && currentGroup?.remark" class="ag-badge is-muted">
                    原群名：{{ currentGroup.name }}
                  </span>
                </h3>
                <p>{{ currentGroup?.profile_preview || '暂无群画像摘要' }} · 共 {{ items.length }} 条黑话（待审核 {{ pendingCount }} 条）</p>
              </div>
              <div class="work-ops">
                <NameSyncEditor
                  :manual-name="currentGroup?.remark || ''"
                  :platform-name="currentGroup?.name || ''"
                  target-label="群聊"
                  :target-id="gid"
                  :saving="savingRemark"
                  :syncing="syncingName"
                  placeholder="为该群更改名称"
                  @save="onSaveRemark"
                  @sync="onSyncName"
                />
                <button class="gray mini-btn" type="button" @click="refreshAll">刷新</button>
              </div>
            </div>

            <div class="work-toolbar">
              <div class="lv-bar">
                <span class="lv-chip" :class="{ on: statusFilter === 'all' }" @click="statusFilter = 'all'">
                  全部 ({{ items.length }})
                </span>
                <span class="lv-chip" :class="{ on: statusFilter === 'pending' }" data-lv="warn" @click="statusFilter = 'pending'">
                  待审核 ({{ pendingCount }})
                </span>
                <span class="lv-chip" :class="{ on: statusFilter === 'confirmed' }" data-lv="info" @click="statusFilter = 'confirmed'">
                  已确认 ({{ items.length - pendingCount }})
                </span>
              </div>
              <div class="dir-search" style="min-width:210px;flex:1;max-width:300px">
                <svg class="ico"><use href="#i-search"/></svg>
                <input v-model="jargonQuery" placeholder="在当前群黑话中搜索关键词…">
              </div>
            </div>

            <div class="work-add-bar">
              <div class="grow">
                <label>新增黑话（默认直接已确认）</label>
                <input v-model="newJargon" placeholder="输入新黑话词条…" @keydown.enter.prevent="addJargon">
              </div>
              <button type="button" @click="addJargon">添加</button>
            </div>

            <div class="tbl-wrap is-scroll">
              <table id="jargon-table">
                <thead>
                  <tr><th>黑话</th><th>状态</th><th style="width:150px">操作</th></tr>
                </thead>
                <tbody>
                  <tr v-for="it in visibleItems" :key="it.jargon">
                    <td>{{ it.jargon }}</td>
                    <td>
                      <span class="ag-badge" :class="it.status === 'pending' ? 'is-warn' : 'is-ok'">
                        {{ it.status === 'pending' ? '待审核' : '已确认' }}
                      </span>
                    </td>
                    <td>
                      <button v-if="it.status === 'pending'" @click="confirmJargon(it.jargon)">确认</button>
                      <button class="danger" @click="delJargon(it.jargon)">删除</button>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import NameSyncEditor from '../NameSyncEditor.vue'
import { api, flash } from '../../composables/useApi.js'
import {
  fetchGroupSummaries,
  groupHasAlias,
  groupPrimaryLabel,
  matchText,
  saveGroupRemark,
  syncDirectoryName,
} from '../../composables/useDirectory.js'

const GROUP_SCOPES = [
  { id: 'all', label: '全部群' },
  { id: 'pending', label: '待审核' },
  { id: 'jargon', label: '有黑话' },
]

const groups = ref([])
const groupQuery = ref('')
const groupScope = ref('all')
const manualGid = ref('')
const gid = ref('')

const items = ref([])
const statusFilter = ref('all')
const jargonQuery = ref('')
const newJargon = ref('')
const savingRemark = ref(false)
const syncingName = ref(false)

const currentGroup = computed(() => groups.value.find(g => g.group_id === gid.value) || null)
const pendingCount = computed(() => items.value.filter(it => it.status === 'pending').length)

const filteredGroups = computed(() => {
  return groups.value.filter((g) => {
    if (groupScope.value === 'pending' && g.jargon_pending <= 0) return false
    if (groupScope.value === 'jargon' && g.jargon_total <= 0) return false
    return matchText([g.group_id, g.name, g.remark, g.profile_preview, ...(g.topics_preview || [])].join(' '), groupQuery.value)
  })
})

const visibleItems = computed(() => {
  return items.value.filter((it) => {
    if (statusFilter.value !== 'all' && it.status !== statusFilter.value) return false
    return matchText(it.jargon, jargonQuery.value)
  })
})

async function loadGroups(quiet = true) {
  try {
    const res = await fetchGroupSummaries({ quiet })
    groups.value = res.items || []
    if (!gid.value && groups.value.length) {
      const preferred = groups.value.find(g => g.jargon_pending > 0) || groups.value[0]
      await selectGroup(preferred.group_id)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectGroup(targetId) {
  gid.value = targetId
  jargonQuery.value = ''
  await loadJargons()
}

function jumpManualGroup() {
  const id = manualGid.value.trim()
  if (!id) return flash('请填写群 ID')
  manualGid.value = ''
  selectGroup(id)
}

async function loadJargons() {
  const id = gid.value.trim()
  if (!id) return
  try {
    const d = await api('/groups/' + encodeURIComponent(id) + '/jargons?status=all')
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

async function refreshAll() {
  await Promise.all([loadGroups(false), loadJargons()])
}

async function addJargon() {
  const id = gid.value.trim()
  const j = newJargon.value.trim()
  if (!id) return flash('请先选择群聊')
  if (!j) return flash('请填写黑话')
  try {
    await api('/groups/' + encodeURIComponent(id) + '/jargons', {
      method: 'POST',
      body: { jargon: j },
    })
    flash('已添加（默认已确认）', true)
    newJargon.value = ''
    await Promise.all([loadJargons(), loadGroups(true)])
  } catch (e) {
    flash(e.message)
  }
}

async function confirmJargon(j) {
  try {
    await api('/groups/' + encodeURIComponent(gid.value.trim()) + '/jargons/confirm', {
      method: 'POST',
      body: { jargon: j },
    })
    flash('已确认', true)
    await Promise.all([loadJargons(), loadGroups(true)])
  } catch (e) {
    flash(e.message)
  }
}

async function delJargon(j) {
  try {
    await api('/groups/' + encodeURIComponent(gid.value.trim()) + '/jargons', {
      method: 'DELETE',
      body: { jargon: j },
    })
    flash('已删除', true)
    await Promise.all([loadJargons(), loadGroups(true)])
  } catch (e) {
    flash(e.message)
  }
}

async function onSaveRemark(nextRemark, done) {
  if (!gid.value) return
  savingRemark.value = true
  try {
    await saveGroupRemark(gid.value, nextRemark)
    flash(nextRemark ? '群名称已更改' : '已恢复默认群名称', true)
    await loadGroups(true)
    done?.()
  } catch (e) {
    flash(e.message)
  } finally {
    savingRemark.value = false
  }
}

async function onSyncName(done) {
  if (!gid.value) return
  syncingName.value = true
  try {
    const res = await syncDirectoryName({ targetType: 'group', groupId: gid.value })
    await loadGroups(true)
    flash('已同步最新群名称：' + (res?.name || ''), true)
    done?.()
  } catch (e) {
    flash(e.message)
    done?.()
  } finally {
    syncingName.value = false
  }
}

onMounted(() => {
  loadGroups(true)
})
</script>
