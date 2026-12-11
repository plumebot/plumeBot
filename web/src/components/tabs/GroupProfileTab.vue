<template>
  <section id="tab-profile">
    <div class="card">
      <h2>群画像</h2>
      <div class="dir-shell">
        <aside class="dir-pane">
          <div class="dir-head">
            <div class="dir-search">
              <svg class="ico"><use href="#i-search"/></svg>
              <input v-model="groupQuery" placeholder="搜群号 / 群名 / 文化…">
            </div>
            <div class="dir-filters">
              <span
                v-for="sc in GROUP_SCOPES"
                :key="sc.id"
                class="dir-chip gold"
                :class="{ on: groupScope === sc.id }"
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
                <span class="ag-badge" :class="g.has_profile ? 'is-ok' : 'is-muted'">
                  {{ g.has_profile ? '有画像' : '无画像' }}
                </span>
              </div>
              <div class="dir-sub">
                <template v-if="groupHasAlias(g)">{{ g.group_id }} · </template>{{ g.profile_preview || '暂无群画像' }}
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
            请从左侧目录选择一个群聊，或在左下角输入群 ID 编辑画像。
          </div>
          <template v-else>
            <div class="work-head">
              <div class="work-title">
                <h3>
                  <span>{{ currentGroup ? groupPrimaryLabel(currentGroup) : gid }}</span>
                  <code>{{ gid }}</code>
                  <span class="ag-badge" :class="configured ? 'is-ok' : 'is-muted'">
                    {{ configured ? '已配置画像' : '无画像态' }}
                  </span>
                </h3>
                <p>
                  <template v-if="currentGroup?.name && currentGroup?.remark">原群名：{{ currentGroup.name }} · </template>
                  保存后将自动失效 <code>ProfileCache</code> 内存缓存并即时生效
                </p>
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

            <div id="profile-editor">
              <div class="row">
                <div><label>culture（群文化）</label><input v-model="culture" placeholder="如：深夜技术交流与游戏摸鱼群"></div>
                <div><label>active_hours（活跃时段）</label><input v-model="activeHours" placeholder="如：21:00 - 02:30"></div>
                <div><label>topics（话题，逗号分隔）</label><input v-model="topics" placeholder="Go, 游戏, 键盘"></div>
                <div><label>rules（群规，逗号分隔）</label><input v-model="rules" placeholder="禁广告, 剧透打码"></div>
                <div><label>atmosphere（氛围，逗号分隔）</label><input v-model="atmosphere" placeholder="吐槽向, 友好"></div>
              </div>
              <div class="actions">
                <button @click="saveProfile">保存（写后失效缓存）</button>
                <button class="danger" :disabled="!configured" @click="deleteProfile">删除画像</button>
              </div>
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
  { id: 'profile', label: '已有画像' },
  { id: 'noprofile', label: '无画像' },
]

const groups = ref([])
const groupQuery = ref('')
const groupScope = ref('all')
const manualGid = ref('')
const gid = ref('')

const configured = ref(false)
const culture = ref('')
const activeHours = ref('')
const topics = ref('')
const rules = ref('')
const atmosphere = ref('')
const savingRemark = ref(false)
const syncingName = ref(false)

const currentGroup = computed(() => groups.value.find(g => g.group_id === gid.value) || null)

const filteredGroups = computed(() => {
  return groups.value.filter((g) => {
    if (groupScope.value === 'profile' && !g.has_profile) return false
    if (groupScope.value === 'noprofile' && g.has_profile) return false
    return matchText([g.group_id, g.name, g.remark, g.profile_preview, ...(g.topics_preview || [])].join(' '), groupQuery.value)
  })
})

function splitCSV(s) {
  return s.split(',').map(x => x.trim()).filter(Boolean)
}

async function loadGroups(quiet = true) {
  try {
    const res = await fetchGroupSummaries({ quiet })
    groups.value = res.items || []
    if (!gid.value && groups.value.length) {
      const preferred = groups.value.find(g => g.has_profile) || groups.value[0]
      await selectGroup(preferred.group_id)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectGroup(targetId) {
  gid.value = targetId
  await loadProfile(true)
}

function jumpManualGroup() {
  const id = manualGid.value.trim()
  if (!id) return flash('请填写群 ID')
  manualGid.value = ''
  selectGroup(id)
}

async function loadProfile(quiet = false) {
  const id = gid.value.trim()
  if (!id) return
  try {
    const it = await api('/groups/' + encodeURIComponent(id) + '/profile')
    configured.value = !!it.configured
    culture.value = it.culture || ''
    activeHours.value = it.active_hours || ''
    topics.value = (it.topics || []).join(',')
    rules.value = (it.rules || []).join(',')
    atmosphere.value = (it.atmosphere || []).join(',')
    if (!quiet) {
      flash(it.configured ? '已加载画像' : '该群无画像（走无画像态），可直接填写保存', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function refreshAll() {
  await Promise.all([loadGroups(false), loadProfile(true)])
}

async function saveProfile() {
  const id = gid.value.trim()
  if (!id) return flash('请填写群 ID')
  try {
    await api('/groups/' + encodeURIComponent(id) + '/profile', {
      method: 'PUT',
      body: {
        culture: culture.value,
        active_hours: activeHours.value,
        topics: splitCSV(topics.value),
        rules: splitCSV(rules.value),
        atmosphere: splitCSV(atmosphere.value),
      },
    })
    configured.value = true
    flash('画像已保存（缓存已失效）', true)
    await loadGroups(true)
  } catch (e) {
    flash(e.message)
  }
}

async function deleteProfile() {
  const id = gid.value.trim()
  if (!id) return flash('请填写群 ID')
  try {
    await api('/groups/' + encodeURIComponent(id) + '/profile', { method: 'DELETE' })
    configured.value = false
    culture.value = ''
    activeHours.value = ''
    topics.value = ''
    rules.value = ''
    atmosphere.value = ''
    flash('画像已删除', true)
    await loadGroups(true)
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
