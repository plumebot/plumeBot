<template>
  <section id="tab-persona">
    <div class="card">
      <h2>智能体矩阵</h2>
      <div class="agent-toolbar">
        <div class="actions">
          <button id="agent-new-btn" type="button" @click="startCreate">+ 新建智能体</button>
          <button class="gray" type="button" @click="loadAll(false)">刷新列表</button>
        </div>
        <div class="muted agent-runtime-meta">
          当前生效：<b>{{ activeAgent || '—' }}</b>
          <span class="crumb-sep">｜</span>
          实际运行配置：<b>{{ runtimePlatformConfig || '—' }}</b>（{{ platformLabel(runtimePlatform) }}）
        </div>
      </div>

      <div v-if="!agents.length" class="hist-empty">
        暂无智能体配置，点击上方「+ 新建智能体」创建第一个灵魂实例
      </div>

      <div v-else class="agent-grid">
        <article
          v-for="it in agents"
          :key="it.name"
          class="agent-card"
          :class="{
            'is-active': it.is_active,
            'is-editing': editingMode === 'edit' && form.name === it.name,
          }"
        >
          <div class="ag-head">
            <div class="ag-title">
              <strong>{{ it.display_name || it.name }}</strong>
              <code>{{ it.name }}</code>
            </div>
            <div class="ag-badges">
              <span v-if="it.is_active" class="ag-badge is-active">当前生效</span>
              <span v-if="it.restart_pending" class="ag-badge is-warn">
                待重启切至 {{ it.platform_config || platformLabel(it.platform) }}
              </span>
              <span class="ag-badge is-plat">{{ it.platform_config || it.platform }} · {{ platformLabel(it.platform) }}</span>
            </div>
          </div>

          <p class="ag-desc">{{ it.description || '暂无能力简述' }}</p>
          <p class="ag-prompt-preview">
            {{ previewPrompt(it.system_prompt) }}
          </p>

          <div class="ag-meta-row">
            <span class="ag-pill">对话：{{ it.chat_model || '默认首模型' }}</span>
            <span class="ag-pill">识图：{{ it.vision_model || '关闭' }}</span>
            <span class="ag-pill">工具：{{ (it.tools_enabled || []).length }} 项</span>
          </div>

          <div class="actions ag-actions">
            <button
              v-if="!it.is_active"
              type="button"
              :disabled="busyAction"
              @click="activateAgent(it)"
            >设为当前</button>
            <button class="gray" type="button" :disabled="busyAction" @click="editAgent(it)">编辑配置</button>
            <button
              class="danger"
              type="button"
              :disabled="it.is_active || busyAction"
              :title="it.is_active ? '当前正在运行的智能体不可删除，请先切换其他智能体' : '删除该智能体'"
              @click="deleteAgent(it)"
            >删除</button>
          </div>
        </article>
      </div>
    </div>

    <div id="persona-editor" ref="editorRef" class="card">
      <div class="editor-head">
        <h2>{{ editingMode === 'create' ? '新建智能体' : `编辑智能体 · ${form.name || '未选择'}` }}</h2>
        <div class="editor-head-ops">
          <span v-if="editingMode === 'edit' && editingTarget?.is_active" class="ag-badge is-active">
            当前生效实例
          </span>
          <button
            v-if="editingMode === 'create' && agents.length"
            class="gray editor-cancel-btn"
            type="button"
            @click="cancelCreate"
          >取消新建</button>
        </div>
      </div>

      <div class="ag-sec">
        <div class="ag-sec-title"><span>① 身份与灵魂人设</span><em>ANIMA</em></div>
        <div class="row">
          <div>
            <label>智能体标识（name）</label>
            <input
              v-model="form.name"
              :disabled="editingMode === 'edit'"
              placeholder="如 plumebot-qq 或 assistant"
            >
          </div>
          <div>
            <label>展示名称（display_name）</label>
            <input v-model="form.display_name" placeholder="默认同标识名">
          </div>
          <div>
            <label>能力简述（description）</label>
            <input v-model="form.description" placeholder="简要描述人设定位或适用场景">
          </div>
        </div>
        <div class="prompt-label-row">
          <label>灵魂系统提示词（system_prompt）</label>
          <span class="muted">{{ form.system_prompt.length }} / 20000</span>
        </div>
        <textarea
          v-model="form.system_prompt"
          rows="8"
          :placeholder="editingMode === 'create' ? '留空将自动填充默认赛博群友人设；保存后对所有消息组装实时生效' : '必填，编辑后下一条消息即刻生效'"
        ></textarea>
      </div>

      <div class="ag-sec">
        <div class="ag-sec-title"><span>② 模型与推理预算</span><em>COGNITIO</em></div>
        <div v-if="!models.length" class="hint">
          当前尚未配置任何 LLM 模型端点，请先前往
          <button type="button" class="inline-link" @click="$emit('navigate', 'nexus')">模型与平台</button>
          新增至少一个对话模型后再保存智能体。
        </div>

        <div class="cfg-grid">
          <div>
            <label>对话模型（chat_model）</label>
            <select v-model="form.chat_model">
              <option value="" disabled>请选择对话模型</option>
              <option v-for="m in chatModelOptions" :key="m.value" :value="m.value">
                {{ m.label }}
              </option>
            </select>
          </div>
          <div>
            <label>视觉描述模型（vision_model）</label>
            <select v-model="form.vision_model">
              <option value="">关闭图片描述</option>
              <option v-for="m in visionModelOptions" :key="m.value" :value="m.value">
                {{ m.label }}
              </option>
            </select>
          </div>
          <div>
            <label>采样温度（temperature）</label>
            <input
              v-model="form.temperature"
              inputmode="decimal"
              placeholder="留空继承模型默认（0~2）"
            >
          </div>
          <div>
            <label>最大输出 Token（max_tokens）</label>
            <input
              v-model="form.max_tokens"
              inputmode="numeric"
              placeholder="0 或留空继承模型默认"
            >
          </div>
        </div>

        <div class="cfg-grid">
          <div>
            <label>每成员事实上限</label>
            <input v-model="form.prompt.facts_per_member" inputmode="numeric" placeholder="默认 3（0=全局）">
          </div>
          <div>
            <label>群黑话注入上限</label>
            <input v-model="form.prompt.jargon_cap" inputmode="numeric" placeholder="默认 20（0=全局）">
          </div>
          <div>
            <label>识图回溯轮数</label>
            <input v-model="form.prompt.describe_recent_rounds" inputmode="numeric" placeholder="默认 5（0=全局）">
          </div>
          <div>
            <label>单轮识图上限</label>
            <input v-model="form.prompt.describe_per_turn_cap" inputmode="numeric" placeholder="默认 10（0=全局）">
          </div>
        </div>
      </div>

      <div class="ag-sec">
        <div class="ag-sec-title">
          <span>③ AI 工具权限</span>
          <div class="tool-bulk-ops">
            <button class="gray mini-btn" type="button" @click="selectAllTools">全选</button>
            <button class="gray mini-btn" type="button" @click="clearAllTools">清空</button>
          </div>
        </div>

        <div v-if="!availableTools.length" class="muted" style="padding:8px 0">
          暂未发现已注册的可用工具。
        </div>
        <div v-else class="tool-grid">
          <label
            v-for="t in availableTools"
            :key="t.name"
            class="tool-chip"
            :class="{ on: isToolSelected(t.name) }"
          >
            <input
              type="checkbox"
              :checked="isToolSelected(t.name)"
              @change="toggleTool(t.name)"
            >
            <div class="tool-chip-body">
              <div class="tool-chip-head">
                <code>{{ t.name }}</code>
                <span class="tool-state">{{ isToolSelected(t.name) ? '已启用' : '未启用' }}</span>
              </div>
              <small>{{ t.description || '系统内置工具' }}</small>
            </div>
          </label>
        </div>
      </div>

      <div class="ag-sec">
        <div class="ag-sec-title"><span>④ 连接配置绑定</span><em>CONIUNCTIO</em></div>
        <div v-if="!groupedPlatformConfigs.length" class="hint">
          暂无可用的平台连接配置，请先前往
          <button type="button" class="inline-link" @click="$emit('navigate', 'nexus')">模型与平台</button>
          新增连接配置。
        </div>
        <div v-for="grp in groupedPlatformConfigs" :key="grp.platform" class="plat-group">
          <div class="plat-group-title">{{ grp.title }}</div>
          <div class="plat-pick-grid">
            <label
              v-for="cfg in grp.items"
              :key="cfg.name"
              class="plat-card"
              :class="{ on: form.platform_config === cfg.name }"
            >
              <input
                v-model="form.platform_config"
                type="radio"
                name="agent-platform-config"
                :value="cfg.name"
                @change="form.platform = cfg.platform"
              >
              <div class="plat-card-body">
                <div class="plat-card-head">
                  <strong>{{ cfg.display_name || cfg.name }} <code>{{ cfg.name }}</code></strong>
                  <div class="ag-badges">
                    <span v-if="cfg.is_running" class="ag-badge is-active">运行中</span>
                    <span class="ag-badge" :class="cfg.ready ? 'is-ok' : 'is-warn'">
                      {{ cfg.ready ? '凭证就绪' : '待配置' }}
                    </span>
                  </div>
                </div>
                <p>
                  <template v-if="cfg.platform === 'qqbot'">
                    AppID: {{ cfg.qqbot?.app_id || '未配置' }} · {{ cfg.qqbot?.sandbox ? '沙箱' : '正式' }}
                  </template>
                  <template v-else>
                    QQ: {{ cfg.onebot?.self_id || '未填' }} · {{ cfg.onebot?.ws_url || '默认 WS' }}
                  </template>
                </p>
                <small v-if="!cfg.ready && cfg.missing_fields?.length" class="muted">
                  缺少：{{ cfg.missing_fields.join('、') }}
                </small>
              </div>
            </label>
          </div>
        </div>

        <div v-if="selectedPlatform && !selectedPlatform.ready" class="hint">
          所选配置「{{ selectedPlatform.display_name || selectedPlatform.name }}」连接凭证尚未就绪（缺少：{{ selectedPlatform.missing_fields?.join('、') || '连接参数' }}），请前往
          <button type="button" class="inline-link" @click="$emit('navigate', 'nexus')">模型与平台</button>
          完成配置或扫码绑定。
        </div>

        <div v-if="willCrossPlatformOnSave" class="hint">
          当前正在编辑生效中的智能体，且目标配置「{{ form.platform_config }}」与正在运行的「{{ runtimePlatformConfig || platformLabel(runtimePlatform) }}」不同：保存时将自动清理未执行的定时计划，并需优雅重启后切换连接器生效。
        </div>
      </div>

      <div class="actions">
        <button id="agent-save-btn" type="button" :disabled="saving" @click="saveAgent">
          {{ editingMode === 'create' ? '创建智能体' : '保存配置与人设' }}
        </button>
        <span class="muted" style="margin-top:14px">
          同平台修改活跃智能体的模型、温度、工具或人设可免重启热生效。
        </span>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'
import {
  PLATFORM_META,
  markRestartRequired,
  parseNonNegInt,
  parseOptionalFloat,
  platformLabel,
  syncAgentsRestartState,
} from '../../composables/useRestart.js'

defineEmits(['navigate'])

const agents = ref([])
const activeAgent = ref('')
const runtimePlatform = ref('')
const runtimePlatformConfig = ref('')
const models = ref([])
const availableTools = ref([])
const platformConfigs = ref([])

const editingMode = ref('edit')
const saving = ref(false)
const acting = ref(false)
const editorRef = ref(null)

const busyAction = computed(() => saving.value || acting.value)

const form = reactive({
  name: '',
  display_name: '',
  description: '',
  system_prompt: '',
  platform: 'onebot',
  platform_config: 'onebot',
  chat_model: '',
  vision_model: '',
  temperature: '',
  max_tokens: '0',
  tools_enabled: [],
  prompt: {
    facts_per_member: '3',
    jargon_cap: '20',
    describe_recent_rounds: '5',
    describe_per_turn_cap: '10',
  },
})

const editingTarget = computed(() =>
  agents.value.find(it => it.name === form.name) || null,
)

const chatModelOptions = computed(() => {
  const opts = models.value.map(m => ({
    value: m.name,
    label: `${m.name}（${m.model}）`,
  }))
  const cur = String(form.chat_model || '').trim()
  if (cur && !opts.some(o => o.value === cur)) {
    opts.unshift({ value: cur, label: `${cur}（当前配置 · 模型池未找到）` })
  }
  return opts
})

const visionModelOptions = computed(() => {
  const opts = models.value.map(m => ({
    value: m.name,
    label: `${m.name}（${m.model}）`,
  }))
  const cur = String(form.vision_model || '').trim()
  if (cur && !opts.some(o => o.value === cur)) {
    opts.unshift({ value: cur, label: `${cur}（当前配置 · 模型池未找到）` })
  }
  return opts
})

const groupedPlatformConfigs = computed(() => {
  const order = ['qqbot', 'onebot']
  const groups = []
  for (const key of order) {
    const items = platformConfigs.value.filter(c => c.platform === key)
    if (items.length) {
      const meta = PLATFORM_META[key] || { title: key }
      groups.push({ platform: key, title: meta.title, items })
    }
  }
  return groups
})

const selectedPlatform = computed(() =>
  platformConfigs.value.find(c => c.name === form.platform_config) || null,
)

const willCrossPlatformOnSave = computed(() => {
  if (editingMode.value !== 'edit' || !editingTarget.value?.is_active) return false
  const rt = String(runtimePlatformConfig.value || editingTarget.value.active_platform_config || runtimePlatform.value || '').trim()
  return !!rt && form.platform_config !== rt
})

function previewPrompt(text) {
  const raw = String(text || '').trim().replace(/\s+/g, ' ')
  if (!raw) return '（未填写系统提示词）'
  return raw.length > 88 ? raw.slice(0, 88) + '…' : raw
}

function applyAgentToForm(it) {
  editingMode.value = 'edit'
  form.name = it.name || ''
  form.display_name = it.display_name || ''
  form.description = it.description || ''
  form.system_prompt = it.system_prompt || ''
  form.platform = it.platform || 'onebot'
  form.platform_config = it.platform_config || it.platform || 'onebot'
  form.chat_model = it.chat_model || (models.value[0]?.name || '')
  form.vision_model = it.vision_model || ''
  form.temperature = it.temperature === null || it.temperature === undefined ? '' : String(it.temperature)
  form.max_tokens = String(it.max_tokens ?? 0)
  form.tools_enabled = Array.isArray(it.tools_enabled) ? [...it.tools_enabled] : []
  const p = it.prompt || {}
  form.prompt.facts_per_member = String(p.facts_per_member ?? 3)
  form.prompt.jargon_cap = String(p.jargon_cap ?? 20)
  form.prompt.describe_recent_rounds = String(p.describe_recent_rounds ?? 5)
  form.prompt.describe_per_turn_cap = String(p.describe_per_turn_cap ?? 10)
}

function resetCreateForm() {
  editingMode.value = 'create'
  form.name = ''
  form.display_name = ''
  form.description = ''
  form.system_prompt = ''
  form.platform = runtimePlatform.value || 'onebot'
  form.platform_config = runtimePlatformConfig.value || platformConfigs.value[0]?.name || form.platform
  form.chat_model = models.value[0]?.name || ''
  form.vision_model = ''
  form.temperature = ''
  form.max_tokens = '0'
  form.tools_enabled = availableTools.value.map(t => t.name)
  form.prompt.facts_per_member = '3'
  form.prompt.jargon_cap = '20'
  form.prompt.describe_recent_rounds = '5'
  form.prompt.describe_per_turn_cap = '10'
}

function scrollToEditor() {
  nextTick(() => {
    editorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  })
}

function startCreate() {
  resetCreateForm()
  scrollToEditor()
}

function cancelCreate() {
  const target = agents.value.find(it => it.is_active) || agents.value[0]
  if (target) {
    applyAgentToForm(target)
  }
}

function editAgent(it) {
  applyAgentToForm(it)
  scrollToEditor()
}

function isToolSelected(name) {
  return form.tools_enabled.includes(name)
}

function toggleTool(name) {
  if (isToolSelected(name)) {
    form.tools_enabled = form.tools_enabled.filter(t => t !== name)
  } else {
    form.tools_enabled = [...form.tools_enabled, name]
  }
}

function selectAllTools() {
  form.tools_enabled = availableTools.value.map(t => t.name)
}

function clearAllTools() {
  form.tools_enabled = []
}

async function loadAll(quiet = true, preferAgentName = '') {
  try {
    const [agData, modelData, settingsData, platData] = await Promise.all([
      api('/agents', { quiet }),
      api('/llm/models', { quiet }),
      api('/llm/settings', { quiet }),
      api('/platforms/configs', { quiet }),
    ])
    agents.value = agData?.items || []
    activeAgent.value = agData?.active_agent || ''
    runtimePlatform.value = agData?.runtime_platform || ''
    runtimePlatformConfig.value = agData?.runtime_platform_config || agData?.runtime_platform || ''
    models.value = modelData?.items || []
    availableTools.value = settingsData?.available_tools || []
    platformConfigs.value = platData?.items || []

    syncAgentsRestartState(agData)

    const wantName = preferAgentName || (editingMode.value === 'edit' ? form.name : '')
    const matched = wantName ? agents.value.find(it => it.name === wantName) : null
    if (matched) {
      applyAgentToForm(matched)
    } else if (editingMode.value !== 'create') {
      const fallback = agents.value.find(it => it.is_active) || agents.value[0]
      if (fallback) {
        applyAgentToForm(fallback)
      } else {
        resetCreateForm()
      }
    } else {
      if (!form.chat_model && models.value.length) {
        form.chat_model = models.value[0].name
      }
    }
    if (!quiet) {
      flash('已刷新智能体与平台配置', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

async function saveAgent() {
  const name = form.name.trim()
  if (!name) return flash('请填写智能体标识（name）')
  if (editingMode.value === 'edit' && !form.system_prompt.trim()) {
    return flash('编辑智能体时灵魂系统提示词（system_prompt）不能为空')
  }
  const chatModel = String(form.chat_model || '').trim()
  if (!chatModel) {
    return flash('请先选择对话模型（chat_model）')
  }

  const tempParsed = parseOptionalFloat(form.temperature, '采样温度', 0, 2)
  if (!tempParsed.ok) return flash(tempParsed.error)

  const maxTokParsed = parseNonNegInt(form.max_tokens, '最大输出 Token', 0)
  if (!maxTokParsed.ok) return flash(maxTokParsed.error)

  const factsParsed = parseNonNegInt(form.prompt.facts_per_member, '每成员事实上限', 0)
  if (!factsParsed.ok) return flash(factsParsed.error)
  const jargonParsed = parseNonNegInt(form.prompt.jargon_cap, '群黑话注入上限', 0)
  if (!jargonParsed.ok) return flash(jargonParsed.error)
  const roundsParsed = parseNonNegInt(form.prompt.describe_recent_rounds, '识图回溯轮数', 0)
  if (!roundsParsed.ok) return flash(roundsParsed.error)
  const capParsed = parseNonNegInt(form.prompt.describe_per_turn_cap, '单轮识图上限', 0)
  if (!capParsed.ok) return flash(capParsed.error)

  const payload = {
    name,
    display_name: form.display_name.trim(),
    description: form.description.trim(),
    system_prompt: form.system_prompt,
    platform: selectedPlatform.value?.platform || form.platform,
    platform_config: form.platform_config,
    chat_model: chatModel,
    vision_model: String(form.vision_model || '').trim(),
    temperature: tempParsed.value,
    max_tokens: maxTokParsed.value,
    tools_enabled: [...form.tools_enabled],
    prompt: {
      facts_per_member: factsParsed.value,
      jargon_cap: jargonParsed.value,
      describe_recent_rounds: roundsParsed.value,
      describe_per_turn_cap: capParsed.value,
    },
  }

  saving.value = true
  try {
    if (editingMode.value === 'create') {
      const created = await api('/agents', { method: 'POST', body: payload })
      await loadAll(true, created?.name || name)
      flash(`智能体「${created?.display_name || name}」已创建，可随时点击「设为当前」启用`, true)
    } else {
      const res = await api('/agents/' + encodeURIComponent(name), {
        method: 'PUT',
        body: payload,
      })
      await loadAll(true, name)
      if (res?.restart_required) {
        markRestartRequired('修改活跃智能体绑定配置')
        const clearedHint = res.cleared_schedules > 0 ? `，已清理 ${res.cleared_schedules} 条未执行定时计划` : ''
        flash(`配置已保存${clearedHint}；因变更了运行连接配置，请点击顶部「立即优雅重启」生效`, true)
      } else if (res?.reloaded) {
        flash('配置与人设已保存并热重载生效（免重启）', true)
      } else {
        flash('智能体配置已保存', true)
      }
    }
  } catch (e) {
    flash(e.message)
  } finally {
    saving.value = false
  }
}

async function activateAgent(it) {
  if (busyAction.value) return
  const rtCfg = String(runtimePlatformConfig.value || runtimePlatform.value || '').trim()
  const targetCfg = String(it.platform_config || it.platform || '').trim()
  const crossConfig = !!rtCfg && targetCfg !== rtCfg
  if (crossConfig) {
    const okConfirm = window.confirm(
      `目标智能体「${it.display_name || it.name}」绑定配置为「${targetCfg}」（${platformLabel(it.platform)}），与当前运行配置「${rtCfg}」不同。\n` +
      '切换后将自动清理未执行的插件定时计划，且需优雅重启后生效。确认切换吗？',
    )
    if (!okConfirm) return
  }

  acting.value = true
  try {
    const res = await api('/agents/' + encodeURIComponent(it.name) + '/activate', {
      method: 'PUT',
    })
    const prefer = editingMode.value === 'create' ? '' : it.name
    await loadAll(true, prefer)
    if (res?.restart_required) {
      markRestartRequired('跨配置切换当前智能体')
      const clearedHint = res.cleared_schedules > 0 ? `，已清理 ${res.cleared_schedules} 条未执行定时计划` : ''
      flash(`已设为目标生效智能体${clearedHint}；请点击顶部「立即优雅重启」切换平台连接器`, true)
    } else if (res?.reloaded) {
      flash(`已热切换至智能体「${it.display_name || it.name}」（免重启即时生效）`, true)
    } else {
      flash(`已激活智能体「${it.display_name || it.name}」`, true)
    }
  } catch (e) {
    flash(e.message)
  } finally {
    acting.value = false
  }
}

async function deleteAgent(it) {
  if (it.is_active || busyAction.value) return
  if (!window.confirm(`确认删除智能体「${it.display_name || it.name}」（${it.name}）吗？\n将同时移除其关联的人格模板与平台绑定记录。`)) {
    return
  }
  acting.value = true
  try {
    await api('/agents/' + encodeURIComponent(it.name), { method: 'DELETE' })
    const nextPrefer = editingMode.value === 'create'
      ? ''
      : (form.name === it.name ? activeAgent.value : form.name)
    await loadAll(true, nextPrefer)
    flash(`已删除智能体「${it.name}」`, true)
  } catch (e) {
    flash(e.message)
  } finally {
    acting.value = false
  }
}

onMounted(() => {
  loadAll(true)
})
</script>
