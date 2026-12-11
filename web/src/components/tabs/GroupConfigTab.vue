<template>
  <section id="tab-cfg">
    <div class="card">
      <h2>群配置</h2>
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
            <div v-if="!filteredGroups.length" class="dir-empty">
              暂无匹配的群聊，可在下方手动新建或定位群 ID
            </div>
            <button
              v-for="g in filteredGroups"
              :key="g.group_id"
              type="button"
              class="dir-item"
              :class="{ active: editingGid === g.group_id }"
              @click="editCfg(g.group_id)"
            >
              <div class="dir-item-top">
                <span class="dir-name">{{ groupPrimaryLabel(g) }}</span>
                <div class="ag-badges">
                  <span class="ag-badge" :class="g.configured ? 'is-plat' : 'is-muted'">
                    {{ g.configured ? (g.mode || 'global') : '走全局' }}
                  </span>
                  <span v-if="g.configured" class="ag-pill">
                    群管{{ g.group_mgmt_enabled ? '开' : '关' }}
                  </span>
                </div>
              </div>
              <div class="dir-sub">
                <template v-if="groupHasAlias(g)">{{ g.group_id }} · </template>
                {{ g.configured ? `精力上限 ${g.energy_max || '全局'}` : '未独立建行（正走全局配置）' }}
              </div>
            </button>
          </div>

          <div class="dir-manual">
            <input v-model="newGid" placeholder="新建 / 定位群 ID…" @keydown.enter.prevent="upsertCfgInput">
            <button class="gray" type="button" @click="upsertCfgInput">定位</button>
          </div>
        </aside>

        <div class="work-pane">
          <div v-if="!editingGid" class="work-empty">
            请从左侧目录选择一个群聊，或在左下角输入新群 ID 进行配置。
          </div>
          <template v-else>
            <div class="work-head">
              <div class="work-title">
                <h3>
                  <span>{{ currentGroup ? groupPrimaryLabel(currentGroup) : editingGid }}</span>
                  <code>{{ editingGid }}</code>
                  <span class="ag-badge" :class="isConfigured ? 'is-ok' : 'is-muted'">
                    {{ isConfigured ? '已独立建行' : '走全局兜底' }}
                  </span>
                </h3>
                <p>
                  <template v-if="currentGroup?.name && currentGroup?.remark">原群名：{{ currentGroup.name }} · </template>
                  0 或空串表示走全局默认；保存后即时生效
                </p>
              </div>
              <div class="work-ops">
                <NameSyncEditor
                  :manual-name="currentGroup?.remark || ''"
                  :platform-name="currentGroup?.name || ''"
                  target-label="群聊"
                  :target-id="editingGid"
                  :saving="savingRemark"
                  :syncing="syncingName"
                  placeholder="为该群更改名称"
                  @save="onSaveRemark"
                  @sync="onSyncName"
                />
                <button class="gray mini-btn" type="button" @click="refreshAll">刷新</button>
              </div>
            </div>

            <div class="muted" style="margin-bottom:8px">
              群首次被 bot 触达时，会按当时的全局生效值自动建行；建行后该群即独立于全局
              （此后改 config.yaml 的 control 段不再影响它）。删除同样只是临时——下一条群消息会重新建行。
            </div>

            <div class="cfg-grid">
              <div>
                <label>触发模式</label>
                <select v-model="form.mode">
                  <option value="mention">mention</option>
                  <option value="auto">auto</option>
                </select>
              </div>
              <div>
                <label>群管理开关</label>
                <select v-model="form.group_mgmt_enabled">
                  <option :value="1">开</option>
                  <option :value="0">关</option>
                </select>
              </div>
              <div v-for="f in textFields" :key="f.key">
                <label>{{ f.label }}</label>
                <input v-model="form[f.key]" :inputmode="f.numeric ? 'numeric' : undefined">
              </div>
            </div>

            <div class="actions">
              <button @click="saveCfg">保存</button>
              <button class="danger" :disabled="!isConfigured" @click="delCfg(editingGid)">删除配置（恢复全局）</button>
            </div>
          </template>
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
  fetchGroupSummaries,
  groupHasAlias,
  groupPrimaryLabel,
  matchText,
  saveGroupRemark,
  syncDirectoryName,
} from '../../composables/useDirectory.js'

const GROUP_SCOPES = [
  { id: 'all', label: '全部群' },
  { id: 'configured', label: '已配置' },
  { id: 'unconfigured', label: '走全局' },
]

const NUM_KEYS = [
  'group_mgmt_enabled', 'energy_max', 'energy_cost', 'energy_recover',
  'energy_threshold', 'cooldown_seconds', 'consecutive_limit', 'rest_seconds', 'short_message_chars',
]

const textFields = [
  { key: 'energy_max', label: '精力上限', numeric: true },
  { key: 'energy_cost', label: '每次消耗', numeric: true },
  { key: 'energy_recover', label: '恢复(点/分)', numeric: true },
  { key: 'energy_threshold', label: '触发阈值', numeric: true },
  { key: 'cooldown_seconds', label: '冷却(秒)', numeric: true },
  { key: 'consecutive_limit', label: '连续上限', numeric: true },
  { key: 'rest_seconds', label: '休息(秒)', numeric: true },
  { key: 'quiet_hours_start', label: '静默起 HH:MM', numeric: false },
  { key: 'quiet_hours_end', label: '静默止 HH:MM', numeric: false },
  { key: 'short_message_chars', label: '短消息阈值', numeric: true },
]

const FIELD_LABELS = Object.fromEntries(textFields.map(f => [f.key, f.label]))

const groups = ref([])
const groupQuery = ref('')
const groupScope = ref('all')
const newGid = ref('')
const editingGid = ref('')
const isConfigured = ref(false)
const savingRemark = ref(false)
const syncingName = ref(false)

const form = reactive({
  mode: 'mention',
  group_mgmt_enabled: 1,
  energy_max: '',
  energy_cost: '',
  energy_recover: '',
  energy_threshold: '',
  cooldown_seconds: '',
  consecutive_limit: '',
  rest_seconds: '',
  quiet_hours_start: '',
  quiet_hours_end: '',
  short_message_chars: '',
})

const currentGroup = computed(() => groups.value.find(g => g.group_id === editingGid.value) || null)

const filteredGroups = computed(() => {
  return groups.value.filter((g) => {
    if (groupScope.value === 'configured' && !g.configured) return false
    if (groupScope.value === 'unconfigured' && g.configured) return false
    return matchText([g.group_id, g.name, g.remark, g.profile_preview].join(' '), groupQuery.value)
  })
})

function fillEditor(gid, cfg) {
  editingGid.value = gid
  isConfigured.value = !!cfg.configured
  form.mode = cfg.mode || 'mention'
  form.group_mgmt_enabled = cfg.group_mgmt_enabled === 0 ? 0 : 1
  for (const f of textFields) {
    const val = cfg[f.key]
    form[f.key] = val === undefined || val === null ? '' : String(val)
  }
}

async function loadCfgs(quiet = true) {
  try {
    const res = await fetchGroupSummaries({ quiet })
    groups.value = res.items || []
    if (!editingGid.value && groups.value.length) {
      const preferred = groups.value.find(g => g.configured) || groups.value[0]
      await editCfg(preferred.group_id, true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function editCfg(gid, quiet = false) {
  try {
    const it = await api('/groups/' + encodeURIComponent(gid) + '/config')
    fillEditor(gid, it)
    if (!quiet) {
      flash(it.configured
        ? '已加载该群配置（群被 bot 触达时会自动建行）'
        : '该群尚未被 bot 触达：无配置行（正走全局），保存后即独立于全局', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function upsertCfgInput() {
  const gid = newGid.value.trim()
  if (!gid) return flash('请填写群 ID')
  newGid.value = ''
  await editCfg(gid)
}

async function refreshAll() {
  await loadCfgs(false)
  if (editingGid.value) {
    await editCfg(editingGid.value, true)
  }
}

async function saveCfg() {
  if (!editingGid.value) return
  const body = {
    mode: form.mode,
    group_mgmt_enabled: Number(form.group_mgmt_enabled),
    quiet_hours_start: form.quiet_hours_start,
    quiet_hours_end: form.quiet_hours_end,
  }
  for (const k of NUM_KEYS) {
    if (k === 'group_mgmt_enabled') continue
    const v = String(form[k] ?? '').trim()
    if (v === '') {
      body[k] = 0
      continue
    }
    const label = FIELD_LABELS[k] || k
    if (!/^\d+$/.test(v)) {
      return flash(label + ' 需为非负整数（留空或 0 表示走全局）')
    }
    const num = Number(v)
    if (!Number.isSafeInteger(num)) {
      return flash(label + ' 数值超出合理范围')
    }
    body[k] = num
  }
  try {
    await api('/groups/' + encodeURIComponent(editingGid.value) + '/config', { method: 'PUT', body })
    isConfigured.value = true
    flash('群配置已保存（即时生效，且已独立于全局）', true)
    loadCfgs(true)
  } catch (e) {
    flash(e.message)
  }
}

async function delCfg(gid) {
  try {
    await api('/groups/' + encodeURIComponent(gid) + '/config', { method: 'DELETE' })
    isConfigured.value = false
    flash('已删除，当前恢复全局兜底；注意该群下次被 bot 触达时会按当时的全局值重新自动建行', true)
    await editCfg(gid, true)
    loadCfgs(true)
  } catch (e) {
    flash(e.message)
  }
}

async function onSaveRemark(nextRemark, done) {
  if (!editingGid.value) return
  savingRemark.value = true
  try {
    await saveGroupRemark(editingGid.value, nextRemark)
    flash(nextRemark ? '群名称已更改' : '已恢复默认群名称', true)
    await loadCfgs(true)
    done?.()
  } catch (e) {
    flash(e.message)
  } finally {
    savingRemark.value = false
  }
}

async function onSyncName(done) {
  if (!editingGid.value) return
  syncingName.value = true
  try {
    const res = await syncDirectoryName({ targetType: 'group', groupId: editingGid.value })
    await loadCfgs(true)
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
  loadCfgs(true)
})
</script>
