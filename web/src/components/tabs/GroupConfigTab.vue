<template>
  <section id="tab-cfg">
    <div class="card">
      <h2>群配置</h2>
      <div class="row">
        <div>
          <label>群 ID</label>
          <input v-model="newGid" placeholder="如 123456789">
        </div>
        <div>
          <label>触发模式</label>
          <select v-model="newMode">
            <option value="mention">mention</option>
            <option value="auto">auto</option>
          </select>
        </div>
      </div>

      <div class="actions">
        <button @click="upsertCfgInput">新建 / 更新该群</button>
        <button class="gray" @click="loadCfgs">刷新配置列表</button>
      </div>

      <div class="tbl-wrap">
        <table id="cfg-table">
          <thead>
            <tr><th>群</th><th>模式</th><th>精力上限</th><th>群管理</th><th></th></tr>
          </thead>
          <tbody>
            <tr v-for="it in items" :key="it.group_id">
              <td>{{ it.group_id }}</td>
              <td>{{ it.mode || '走全局' }}</td>
              <td>{{ it.energy_max || '走全局' }}</td>
              <td>{{ it.group_mgmt_enabled ? '开' : '关' }}</td>
              <td>
                <button class="gray" @click="editCfg(it.group_id)">编辑</button>
                <button class="danger" @click="delCfg(it.group_id)">删除</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div id="cfg-editor" class="subpanel">
        <template v-if="editingGid">
          <h3>编辑群 {{ editingGid }}（0/空 = 走全局）</h3>
          <div class="muted">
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
          <button @click="saveCfg">保存</button>
        </template>
      </div>
    </div>
  </section>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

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

const newGid = ref('')
const newMode = ref('mention')
const items = ref([])
const editingGid = ref('')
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

function fillEditor(gid, cfg) {
  editingGid.value = gid
  form.mode = cfg.mode || 'mention'
  form.group_mgmt_enabled = cfg.group_mgmt_enabled === 0 ? 0 : 1
  for (const f of textFields) {
    const val = cfg[f.key]
    form[f.key] = val === undefined || val === null ? '' : String(val)
  }
}

async function loadCfgs() {
  try {
    const d = await api('/groups/configs')
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

async function editCfg(gid) {
  try {
    const it = await api('/groups/' + encodeURIComponent(gid) + '/config')
    fillEditor(gid, it)
    flash(it.configured
      ? '已加载该群配置（群被 bot 触达时会自动建行）'
      : '该群尚未被 bot 触达：无配置行（正走全局），保存后即独立于全局', true)
  } catch (e) {
    flash(e.message)
  }
}

async function upsertCfgInput() {
  const gid = newGid.value.trim()
  if (!gid) return flash('请填写群 ID')
  try {
    const it = await api('/groups/' + encodeURIComponent(gid) + '/config')
    if (!it.configured) it.mode = newMode.value || 'mention'
    fillEditor(gid, it)
  } catch (e) {
    flash(e.message)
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
    flash('群配置已保存（即时生效，且已独立于全局）', true)
    loadCfgs()
  } catch (e) {
    flash(e.message)
  }
}

async function delCfg(gid) {
  try {
    await api('/groups/' + encodeURIComponent(gid) + '/config', { method: 'DELETE' })
    flash('已删除，当前恢复全局兜底；注意该群下次被 bot 触达时会按当时的全局值重新自动建行', true)
    loadCfgs()
  } catch (e) {
    flash(e.message)
  }
}

onMounted(() => {
  loadCfgs()
})
</script>
