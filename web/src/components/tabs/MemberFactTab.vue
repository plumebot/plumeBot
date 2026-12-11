<template>
  <section id="tab-facts">
    <div class="card">
      <h2>成员事实</h2>
      <div class="dir-shell">
        <aside class="dir-pane">
          <div class="dir-head">
            <div class="dir-search">
              <svg class="ico"><use href="#i-search"/></svg>
              <input v-model="groupQuery" placeholder="搜群号 / 群名…">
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
            <!-- 私聊作用域 -->
            <div>
              <button
                type="button"
                class="dir-item"
                :class="{ active: gid === '' }"
                @click="selectGroup('')"
              >
                <div class="dir-item-top">
                  <span class="dir-name">私聊（group_id = ""）</span>
                  <span class="ag-badge is-active">{{ privStats.members }} 人 · {{ privStats.facts }} 条</span>
                </div>
                <div class="dir-sub">私聊场景下记住的用户事实</div>
              </button>
              <div v-if="gid === ''" class="dir-children">
                <input
                  v-model="memberQuery"
                  style="padding:5px 8px;font-size:12px;margin-bottom:4px"
                  placeholder="过滤私聊用户 QQ / 昵称…"
                >
                <div v-if="!filteredMembers.length" class="muted" style="padding:4px 2px">暂无匹配私聊成员</div>
                <button
                  v-for="m in filteredMembers"
                  :key="'p-' + m.user_id"
                  type="button"
                  class="dir-child"
                  :class="{ active: uid === m.user_id }"
                  @click="selectMember(m.user_id)"
                >
                  <span class="dir-child-name">{{ memberPrimaryLabel(m) }}</span>
                  <span class="ag-pill">{{ m.fact_count }}</span>
                </button>
              </div>
            </div>

            <!-- 群聊目录与展开成员 -->
            <div v-if="!filteredGroups.length" class="dir-empty">
              暂无匹配的群聊，可在下方手动定位群 ID
            </div>
            <div v-for="g in filteredGroups" :key="g.group_id">
              <button
                type="button"
                class="dir-item"
                :class="{ active: gid === g.group_id }"
                @click="selectGroup(g.group_id)"
              >
                <div class="dir-item-top">
                  <span class="dir-name">{{ groupPrimaryLabel(g) }}</span>
                  <span class="ag-pill">{{ g.fact_member_count }} 人 · {{ g.fact_count }} 条</span>
                </div>
                <div class="dir-sub">
                  <template v-if="groupHasAlias(g)">{{ g.group_id }} · </template>{{ g.profile_preview || '暂无群画像' }}
                </div>
              </button>
              <div v-if="gid === g.group_id" class="dir-children">
                <input
                  v-model="memberQuery"
                  style="padding:5px 8px;font-size:12px;margin-bottom:4px"
                  placeholder="过滤群成员 QQ / 昵称…"
                >
                <div v-if="!filteredMembers.length" class="muted" style="padding:4px 2px">
                  该群暂无成员事实记录，可在右侧定位新 QQ
                </div>
                <button
                  v-for="m in filteredMembers"
                  :key="g.group_id + '-' + m.user_id"
                  type="button"
                  class="dir-child"
                  :class="{ active: uid === m.user_id }"
                  @click="selectMember(m.user_id)"
                >
                  <span class="dir-child-name">{{ memberPrimaryLabel(m) }}</span>
                  <span class="ag-pill">{{ m.fact_count }}</span>
                </button>
              </div>
            </div>
          </div>

          <div class="dir-manual">
            <input v-model="manualGid" placeholder="定位新群 ID…" @keydown.enter.prevent="jumpManualGroup">
            <button class="gray" type="button" @click="jumpManualGroup">定位群</button>
          </div>
        </aside>

        <div class="work-pane">
          <div class="work-head">
            <div class="work-title">
              <h3>
                <template v-if="uid">
                  <span>{{ currentMember ? memberPrimaryLabel(currentMember) : uid }}</span>
                  <code>{{ uid }}</code>
                  <span v-if="currentMember?.display_name && currentMember?.remark" class="ag-badge is-muted">
                    原昵称：{{ currentMember.display_name }}
                  </span>
                </template>
                <template v-else>
                  <span>未选择成员</span>
                </template>
                <span class="ag-badge is-plat">
                  {{ gid === '' ? '私聊作用域' : '群 ' + (currentGroup ? groupPrimaryLabel(currentGroup) : gid) }}
                </span>
              </h3>
              <p v-if="uid">共 {{ items.length }} 条成员事实{{ currentMember?.fact_preview ? ' · ' + currentMember.fact_preview : '' }}</p>
              <p v-else>从左侧展开群/私聊并点击成员，或直接在下方输入新 QQ 号定位补记。</p>
            </div>
            <div class="work-ops">
              <NameSyncEditor
                v-if="uid"
                :manual-name="currentMember?.remark || ''"
                :platform-name="currentMember?.display_name || ''"
                :target-label="gid === '' ? '私聊用户' : '群成员'"
                :target-id="gid === '' ? uid : `${gid} / ${uid}`"
                :saving="savingRemark"
                :syncing="syncingName"
                placeholder="为该成员更改名称"
                @save="onSaveMemberRemark"
                @sync="onSyncMemberName"
              />
              <button class="gray mini-btn" type="button" @click="refreshAll">刷新</button>
            </div>
          </div>

          <div class="work-add-bar" style="margin-bottom:12px">
            <div style="width:190px">
              <label>定位或新建成员 QQ</label>
              <input v-model="manualUid" placeholder="输入用户 QQ 号…" @keydown.enter.prevent="jumpManualUser">
            </div>
            <button class="gray" type="button" @click="jumpManualUser">定位 QQ</button>

            <div class="grow">
              <label>补记事实（当前选中成员）</label>
              <input v-model="newFact" placeholder="输入事实内容（上限 500 字符）" :disabled="!uid" @keydown.enter.prevent="addFact">
            </div>
            <button type="button" :disabled="!uid" @click="addFact">补记</button>
          </div>

          <div v-if="!uid" class="work-empty">
            请先在左侧选择一名成员，或输入 QQ 号后点击「定位 QQ」。
          </div>
          <div v-else class="tbl-wrap is-scroll">
            <table id="fact-table">
              <thead>
                <tr><th>事实</th><th style="width:90px">操作</th></tr>
              </thead>
              <tbody>
                <tr v-for="(f, idx) in items" :key="idx">
                  <td>{{ f }}</td>
                  <td><button class="danger" @click="delFact(f)">删除</button></td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import NameSyncEditor from '../NameSyncEditor.vue'
import { api, flash } from '../../composables/useApi.js'
import {
  fetchFactMembers,
  fetchGroupSummaries,
  groupHasAlias,
  groupPrimaryLabel,
  matchText,
  memberPrimaryLabel,
  saveMemberRemark,
  syncDirectoryName,
} from '../../composables/useDirectory.js'

const GROUP_SCOPES = [
  { id: 'all', label: '全部群' },
  { id: 'facts', label: '有事实记录' },
]

const groups = ref([])
const privStats = reactive({ members: 0, facts: 0 })
const groupQuery = ref('')
const groupScope = ref('facts')
const manualGid = ref('')
const gid = ref('')

const members = ref([])
const memberQuery = ref('')
const manualUid = ref('')
const uid = ref('')
const newFact = ref('')
const items = ref([])
const savingRemark = ref(false)
const syncingName = ref(false)

const currentGroup = computed(() => groups.value.find(g => g.group_id === gid.value) || null)
const currentMember = computed(() => members.value.find(m => m.user_id === uid.value) || null)

const filteredGroups = computed(() => {
  return groups.value.filter((g) => {
    if (groupScope.value === 'facts' && g.fact_count <= 0) return false
    return matchText([g.group_id, g.name, g.remark, g.profile_preview].join(' '), groupQuery.value)
  })
})

const filteredMembers = computed(() => {
  return members.value.filter(m =>
    matchText([m.user_id, m.display_name, m.remark, m.fact_preview].join(' '), memberQuery.value))
})

async function loadGroups(quiet = true, autoSelect = false) {
  try {
    const res = await fetchGroupSummaries({ quiet })
    groups.value = res.items || []
    privStats.members = res.private_fact_member_count
    privStats.facts = res.private_fact_count
    if (autoSelect) {
      const firstGroup = groups.value.find(g => g.fact_count > 0)
      if (firstGroup) {
        await selectGroup(firstGroup.group_id)
      } else {
        await selectGroup('')
      }
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectGroup(targetGid) {
  gid.value = targetGid
  memberQuery.value = ''
  uid.value = ''
  items.value = []
  await loadMembers(true)
}

async function loadMembers(autoPickFirst = false) {
  try {
    members.value = await fetchFactMembers(gid.value, { quiet: true })
    if (autoPickFirst && members.value.length && !uid.value) {
      await selectMember(members.value[0].user_id)
    } else if (uid.value) {
      await loadFacts()
    }
  } catch (e) {
    flash(e.message)
  }
}

async function selectMember(targetUid) {
  uid.value = targetUid
  await loadFacts()
}

function jumpManualGroup() {
  const id = manualGid.value.trim()
  if (!id) return flash('请填写群 ID')
  manualGid.value = ''
  groupScope.value = 'all'
  selectGroup(id)
}

function jumpManualUser() {
  const id = manualUid.value.trim()
  if (!id) return flash('请填写用户 QQ 号')
  manualUid.value = ''
  selectMember(id)
}

async function loadFacts() {
  if (!uid.value.trim()) {
    items.value = []
    return
  }
  try {
    const d = await api('/member-facts?group_id=' + encodeURIComponent(gid.value.trim()) + '&user_id=' + encodeURIComponent(uid.value.trim()))
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

async function refreshAll() {
  await Promise.all([loadGroups(false, false), loadMembers(false)])
}

async function addFact() {
  if (!uid.value.trim()) return flash('请先选择或定位用户 QQ')
  if (!newFact.value.trim()) return flash('请填写事实内容')
  try {
    await api('/member-facts', {
      method: 'POST',
      body: {
        group_id: gid.value.trim(),
        user_id: uid.value.trim(),
        fact: newFact.value.trim(),
      },
    })
    flash('已补记', true)
    newFact.value = ''
    await Promise.all([loadFacts(), loadMembers(false), loadGroups(true, false)])
  } catch (e) {
    flash(e.message)
  }
}

async function delFact(f) {
  try {
    await api('/member-facts?group_id=' + encodeURIComponent(gid.value.trim()) + '&user_id=' + encodeURIComponent(uid.value.trim()) + '&fact=' + encodeURIComponent(f), {
      method: 'DELETE',
    })
    flash('已删除', true)
    await Promise.all([loadFacts(), loadMembers(false), loadGroups(true, false)])
  } catch (e) {
    flash(e.message)
  }
}

async function onSaveMemberRemark(nextRemark, done) {
  if (!uid.value.trim()) return
  savingRemark.value = true
  try {
    await saveMemberRemark(gid.value, uid.value, nextRemark)
    flash(nextRemark ? '名称已更改' : '已恢复默认名称', true)
    await loadMembers(false)
    done?.()
  } catch (e) {
    flash(e.message)
  } finally {
    savingRemark.value = false
  }
}

async function onSyncMemberName(done) {
  if (!uid.value.trim()) return
  syncingName.value = true
  try {
    const groupId = gid.value.trim()
    const userId = uid.value.trim()
    const res = await syncDirectoryName(
      groupId === ''
        ? { targetType: 'private', userId }
        : { targetType: 'member', groupId, userId },
    )
    await loadMembers(false)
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
  loadGroups(true, true)
})
</script>
