<template>
  <section id="tab-nexus">
    <div class="card">
      <h2>LLM 模型端点池</h2>
      <div class="agent-toolbar">
        <div class="actions">
          <button id="model-new-btn" type="button" @click="startCreateModel">+ 新增模型端点</button>
          <button class="gray" type="button" @click="loadAll(false)">刷新配置</button>
        </div>
        <span class="muted">
          密钥仅以掩码展示；支持环境变量 <code>PLUMEBOT_APIKEY_&lt;模型名大写&gt;</code> 内存覆盖（绝不回写库）。
        </span>
      </div>

      <div class="tbl-wrap">
        <table id="model-table">
          <thead>
            <tr>
              <th>标识名</th>
              <th>Provider</th>
              <th>模型 ID</th>
              <th>接口地址</th>
              <th>密钥状态</th>
              <th>默认采样</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in models" :key="m.name">
              <td><code>{{ m.name }}</code></td>
              <td>{{ m.provider || 'openai' }}</td>
              <td>{{ m.model }}</td>
              <td class="cell-break">{{ m.base_url || '默认 OpenAI 端点' }}</td>
              <td>
                <div class="ag-badges">
                  <span class="ag-badge" :class="m.api_key_set ? 'is-ok' : 'is-muted'">
                    {{ m.api_key_set ? (m.api_key_masked || '已配置') : '未配置' }}
                  </span>
                  <span v-if="m.env_overridden" class="ag-badge is-env">ENV 托管</span>
                </div>
              </td>
              <td>
                <span class="muted">
                  T={{ m.temperature ?? '默认' }} / Max={{ m.max_tokens > 0 ? m.max_tokens : '不限' }}
                </span>
              </td>
              <td>
                <button class="gray" type="button" :disabled="deletingModel === m.name" @click="editModel(m)">编辑</button>
                <button class="danger" type="button" :disabled="deletingModel === m.name" @click="deleteModel(m)">删除</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="modelEditorOpen" ref="modelEditorRef" class="subpanel">
        <div class="editor-head">
          <h3>{{ modelMode === 'create' ? '新增模型端点' : `编辑模型端点 · ${modelForm.name}` }}</h3>
          <button class="gray mini-btn" type="button" @click="modelEditorOpen = false">收起</button>
        </div>
        <div class="row">
          <div>
            <label>端点标识（name）</label>
            <input
              v-model="modelForm.name"
              :disabled="modelMode === 'edit'"
              placeholder="如 chat / vision / embed"
            >
          </div>
          <div>
            <label>协议提供方（provider）</label>
            <select v-model="modelForm.provider">
              <option value="openai">openai（OpenAI 兼容接口）</option>
            </select>
          </div>
          <div>
            <label>模型 ID（model）</label>
            <input v-model="modelForm.model" placeholder="如 gpt-4o-mini / qwen-plus">
          </div>
        </div>

        <div class="row">
          <div>
            <label>接口 Base URL</label>
            <input v-model="modelForm.base_url" placeholder="留空使用默认 OpenAI 端点（http(s)://...）">
          </div>
          <div>
            <label>默认温度（temperature）</label>
            <input v-model="modelForm.temperature" inputmode="decimal" placeholder="留空使用模型默认（0~2）">
          </div>
          <div>
            <label>默认 Max Tokens</label>
            <input v-model="modelForm.max_tokens" inputmode="numeric" placeholder="0 表示不限">
          </div>
        </div>

        <div class="row">
          <div>
            <label>API Key（仅写入，永不明文回显）</label>
            <input
              v-model="modelForm.api_key"
              type="password"
              autocomplete="new-password"
              :disabled="modelForm.clear_api_key"
              :placeholder="modelKeyPlaceholder"
            >
          </div>
          <div v-if="modelMode === 'edit'" class="chk-col">
            <label>密钥清理选项</label>
            <label class="chk-line">
              <input v-model="modelForm.clear_api_key" type="checkbox" @change="onToggleClearModelKey">
              <span>清空数据库中已保存的 API Key</span>
            </label>
          </div>
          <div v-if="modelMode === 'edit' && editingModelEnv" class="chk-col">
            <label>运行期托管状态</label>
            <div class="muted" style="padding:10px 0">
              当前存在环境变量 <code>{{ modelEnvVarName }}</code>，运行期以环境变量为最高优先级。
            </div>
          </div>
        </div>

        <div class="actions">
          <button type="button" :disabled="savingModel" @click="saveModel">
            {{ modelMode === 'create' ? '创建模型端点' : '保存模型配置' }}
          </button>
          <button class="gray" type="button" @click="modelEditorOpen = false">取消</button>
        </div>
      </div>
    </div>

    <div class="card">
      <h2>全局推理与向量召回</h2>
      <div class="row">
        <div>
          <label>单次推理超时（秒 · timeout_seconds）</label>
          <input v-model="settingsForm.timeout_seconds" inputmode="numeric" placeholder="1~3600，默认 60">
        </div>
        <div>
          <label>向量嵌入模型（embedding_model）</label>
          <select v-model="settingsForm.embedding_model">
            <option value="">关闭向量召回（仅本地关键词检索）</option>
            <option v-for="m in embeddingModelOptions" :key="m.value" :value="m.value">
              {{ m.label }}
            </option>
          </select>
        </div>
        <div>
          <label>最低余弦相似度（recall_min_similarity）</label>
          <input
            v-model="settingsForm.recall_min_similarity"
            inputmode="decimal"
            placeholder="-1 ~ 1，默认 0.45"
          >
        </div>
      </div>

      <div class="hint">
        调整 <code>timeout_seconds</code> 将即时热重载当前活跃智能体；修改 <code>embedding_model</code> 或
        <code>recall_min_similarity</code> 需优雅重启生效。启用外部向量模型时，历史可归属原文、摘要及召回查询词会发送至所选端点。
      </div>

      <div class="actions">
        <button id="llm-settings-save-btn" type="button" :disabled="savingSettings" @click="saveSettings">
          保存全局设置
        </button>
      </div>
    </div>

    <div class="card">
      <h2>IM 平台连接凭证</h2>
      <div class="plat-cred-grid">
        <div class="subpanel plat-cred-box">
          <div class="plat-card-head">
            <h3>OneBot v11（NapCat）</h3>
            <div class="ag-badges">
              <span class="ag-badge" :class="onebotView?.ready ? 'is-ok' : 'is-warn'">
                {{ onebotView?.ready ? '配置就绪' : '待完善' }}
              </span>
              <span v-if="hasAnyEnv(onebotView)" class="ag-badge is-env">含 ENV 覆盖</span>
            </div>
          </div>
          <p class="muted" style="margin-top:4px">
            缺少字段：{{ onebotView?.missing_fields?.length ? onebotView.missing_fields.join('、') : '无' }}
          </p>

          <div class="plat-field">
            <label>
              Bot QQ 号（self_id）
              <span v-if="onebotView?.env_overridden?.self_id" class="ag-badge is-env inline-badge">ENV 托管</span>
            </label>
            <input v-model="onebotForm.self_id" inputmode="numeric" placeholder="可选；需为正整数 QQ 号">
          </div>

          <div class="plat-field">
            <label>WebSocket 地址（ws_url）</label>
            <input v-model="onebotForm.ws_url" placeholder="如 ws://127.0.0.1:3001">
          </div>

          <div class="plat-field">
            <label>Access Token（当前：{{ onebotTokenLabel }}）</label>
            <input
              v-model="onebotForm.access_token"
              type="password"
              autocomplete="new-password"
              :disabled="onebotForm.clear_access_token"
              placeholder="留空保持现有 Access Token"
            >
            <label class="chk-line">
              <input v-model="onebotForm.clear_access_token" type="checkbox" @change="onToggleClearOnebotToken">
              <span>清空已保存的 Access Token</span>
            </label>
          </div>

          <div class="actions">
            <button id="onebot-save-btn" type="button" :disabled="savingOneBot" @click="saveOneBot">
              保存 OneBot 配置
            </button>
          </div>
        </div>

        <div class="subpanel plat-cred-box">
          <div class="plat-card-head">
            <h3>QQ 官方机器人（OpenAPI v2）</h3>
            <div class="ag-badges">
              <span class="ag-badge" :class="qqbotView?.ready ? 'is-ok' : 'is-warn'">
                {{ qqbotView?.ready ? '配置就绪' : '待完善' }}
              </span>
              <span v-if="hasAnyEnv(qqbotView)" class="ag-badge is-env">含 ENV 覆盖</span>
            </div>
          </div>
          <p class="muted" style="margin-top:4px">
            缺少字段：{{ qqbotView?.missing_fields?.length ? qqbotView.missing_fields.join('、') : '无' }}
          </p>

          <div class="plat-field">
            <label>
              AppID（app_id）
              <span v-if="qqbotView?.env_overridden?.app_id" class="ag-badge is-env inline-badge">ENV 托管</span>
            </label>
            <input v-model="qqbotForm.app_id" placeholder="QQ 开放平台机器人 AppID">
          </div>

          <div class="plat-field">
            <label>
              Client Secret（当前：{{ qqbotSecretLabel }}）
              <span v-if="qqbotView?.env_overridden?.client_secret" class="ag-badge is-env inline-badge">ENV 托管</span>
            </label>
            <input
              v-model="qqbotForm.client_secret"
              type="password"
              autocomplete="new-password"
              :disabled="qqbotForm.clear_client_secret"
              placeholder="留空保持现有 Client Secret"
            >
            <label class="chk-line">
              <input v-model="qqbotForm.clear_client_secret" type="checkbox" @change="onToggleClearQQBotSecret">
              <span>清空已保存的 Client Secret</span>
            </label>
          </div>

          <label class="chk-line" style="margin-top:10px">
            <input v-model="qqbotForm.sandbox" type="checkbox">
            <span>启用沙箱环境（sandbox）</span>
          </label>

          <div class="actions">
            <button id="qqbot-save-btn" type="button" :disabled="savingQQBot" @click="saveQQBot">
              保存 QQ 官方机器人配置
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'
import {
  markRestartRequired,
  parseNonNegInt,
  parseOptionalFloat,
} from '../../composables/useRestart.js'

const models = ref([])
const modelEditorOpen = ref(false)
const modelMode = ref('create')
const modelEditorRef = ref(null)
const savingModel = ref(false)
const deletingModel = ref('')
const editingModelEnv = ref(false)
const editingModelMasked = ref('')

const modelForm = reactive({
  name: '',
  provider: 'openai',
  base_url: '',
  model: '',
  api_key: '',
  clear_api_key: false,
  temperature: '',
  max_tokens: '0',
})

const settingsForm = reactive({
  timeout_seconds: '60',
  embedding_model: '',
  recall_min_similarity: '0.45',
})
const savingSettings = ref(false)

const platformViews = ref([])
const savingOneBot = ref(false)
const savingQQBot = ref(false)

const onebotForm = reactive({
  self_id: '',
  ws_url: '',
  access_token: '',
  clear_access_token: false,
})

const qqbotForm = reactive({
  app_id: '',
  client_secret: '',
  clear_client_secret: false,
  sandbox: false,
})

const onebotView = computed(() =>
  platformViews.value.find(v => v.platform === 'onebot') || null,
)
const qqbotView = computed(() =>
  platformViews.value.find(v => v.platform === 'qqbot') || null,
)

const embeddingModelOptions = computed(() => {
  const opts = models.value.map(m => ({
    value: m.name,
    label: `${m.name}（${m.model}）`,
  }))
  const cur = String(settingsForm.embedding_model || '').trim()
  if (cur && !opts.some(o => o.value === cur)) {
    opts.unshift({ value: cur, label: `${cur}（当前配置 · 模型池未找到）` })
  }
  return opts
})

const modelEnvVarName = computed(() => {
  const upper = String(modelForm.name || '').trim().toUpperCase()
  if (!upper) return 'PLUMEBOT_APIKEY_*'
  const exact = 'PLUMEBOT_APIKEY_' + upper
  const sanitized = 'PLUMEBOT_APIKEY_' + upper.replace(/[^A-Z0-9_]/g, '_')
  return exact === sanitized ? exact : `${exact} / ${sanitized}`
})

const modelKeyPlaceholder = computed(() => {
  if (modelMode.value === 'create') return '填写 API Key（可选，留空可由环境变量提供）'
  if (editingModelMasked.value) return `留空保持现有密钥（当前：${editingModelMasked.value}）`
  return '留空保持未配置，或输入新 API Key'
})

const onebotTokenLabel = computed(() => {
  const ob = onebotView.value?.onebot
  if (!ob) return '未知'
  return ob.access_token_set ? (ob.access_token_masked || '已配置') : '未配置'
})

const qqbotSecretLabel = computed(() => {
  const qb = qqbotView.value?.qqbot
  if (!qb) return '未知'
  return qb.client_secret_set ? (qb.client_secret_masked || '已配置') : '未配置'
})

function hasAnyEnv(view) {
  const map = view?.env_overridden
  if (!map || typeof map !== 'object') return false
  return Object.values(map).some(Boolean)
}

function applySettings(st) {
  settingsForm.timeout_seconds = String(st?.timeout_seconds ?? 60)
  settingsForm.embedding_model = st?.embedding_model || ''
  settingsForm.recall_min_similarity = st?.recall_min_similarity !== undefined && st?.recall_min_similarity !== null
    ? String(st.recall_min_similarity)
    : '0.45'
}

function applyPlatformViews(items) {
  platformViews.value = Array.isArray(items) ? items : []
  const ob = onebotView.value?.onebot
  if (ob) {
    onebotForm.self_id = ob.self_id || ''
    onebotForm.ws_url = ob.ws_url || ''
    onebotForm.access_token = ''
    onebotForm.clear_access_token = false
  }
  const qb = qqbotView.value?.qqbot
  if (qb) {
    qqbotForm.app_id = qb.app_id || ''
    qqbotForm.client_secret = ''
    qqbotForm.clear_client_secret = false
    qqbotForm.sandbox = !!qb.sandbox
  }
}

async function loadAll(quiet = true) {
  try {
    const [mData, stData, pData] = await Promise.all([
      api('/llm/models', { quiet }),
      api('/llm/settings', { quiet }),
      api('/platforms/configs', { quiet }),
    ])
    models.value = mData?.items || []
    applySettings(stData)
    applyPlatformViews(pData?.items || [])
    if (!quiet) {
      flash('已刷新模型池、全局设置与平台凭证', true)
    }
  } catch (e) {
    flash(e.message)
  }
}

function startCreateModel() {
  modelMode.value = 'create'
  editingModelEnv.value = false
  editingModelMasked.value = ''
  modelForm.name = ''
  modelForm.provider = 'openai'
  modelForm.base_url = ''
  modelForm.model = ''
  modelForm.api_key = ''
  modelForm.clear_api_key = false
  modelForm.temperature = ''
  modelForm.max_tokens = '0'
  modelEditorOpen.value = true
  nextTick(() => {
    modelEditorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

function editModel(m) {
  modelMode.value = 'edit'
  editingModelEnv.value = !!m.env_overridden
  editingModelMasked.value = m.api_key_set ? (m.api_key_masked || '已配置') : ''
  modelForm.name = m.name || ''
  modelForm.provider = m.provider || 'openai'
  modelForm.base_url = m.base_url || ''
  modelForm.model = m.model || ''
  modelForm.api_key = ''
  modelForm.clear_api_key = false
  modelForm.temperature = m.temperature === null || m.temperature === undefined ? '' : String(m.temperature)
  modelForm.max_tokens = String(m.max_tokens ?? 0)
  modelEditorOpen.value = true
  nextTick(() => {
    modelEditorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

function onToggleClearModelKey() {
  if (modelForm.clear_api_key) {
    modelForm.api_key = ''
  }
}

function onToggleClearOnebotToken() {
  if (onebotForm.clear_access_token) {
    onebotForm.access_token = ''
  }
}

function onToggleClearQQBotSecret() {
  if (qqbotForm.clear_client_secret) {
    qqbotForm.client_secret = ''
  }
}

async function saveModel() {
  const name = modelForm.name.trim()
  const modelID = modelForm.model.trim()
  if (!name) return flash('请填写模型端点标识（name）')
  if (!modelID) return flash('请填写模型 ID（model）')

  const tempParsed = parseOptionalFloat(modelForm.temperature, '默认温度', 0, 2)
  if (!tempParsed.ok) return flash(tempParsed.error)

  const maxTokParsed = parseNonNegInt(modelForm.max_tokens, '默认 Max Tokens', 0)
  if (!maxTokParsed.ok) return flash(maxTokParsed.error)

  savingModel.value = true
  try {
    if (modelMode.value === 'create') {
      await api('/llm/models', {
        method: 'POST',
        body: {
          name,
          provider: modelForm.provider || 'openai',
          base_url: modelForm.base_url.trim(),
          api_key: modelForm.api_key.trim(),
          model: modelID,
          temperature: tempParsed.value,
          max_tokens: maxTokParsed.value,
        },
      })
      await loadAll(true)
      modelEditorOpen.value = false
      flash(`模型端点「${name}」已创建`, true)
    } else {
      const res = await api('/llm/models/' + encodeURIComponent(name), {
        method: 'PUT',
        body: {
          name,
          provider: modelForm.provider || 'openai',
          base_url: modelForm.base_url.trim(),
          api_key: modelForm.clear_api_key ? '' : modelForm.api_key.trim(),
          clear_api_key: !!modelForm.clear_api_key,
          model: modelID,
          temperature: tempParsed.value,
          max_tokens: maxTokParsed.value,
        },
      })
      await loadAll(true)
      modelEditorOpen.value = false
      if (res?.restart_required) {
        markRestartRequired('修改了全局向量模型端点配置')
      }
      if (res?.reloaded && res?.restart_required) {
        flash('模型已更新并热重载对话实例；因涉及全局向量模型，请重启重建向量客户端', true)
      } else if (res?.restart_required) {
        flash('模型已更新；因正用于全局向量召回，请点击顶部「立即优雅重启」生效', true)
      } else if (res?.reloaded) {
        flash(`模型端点「${name}」已保存并热重载生效（免重启）`, true)
      } else {
        flash(`模型端点「${name}」已保存`, true)
      }
    }
  } catch (e) {
    flash(e.message)
  } finally {
    savingModel.value = false
  }
}

async function deleteModel(m) {
  if (deletingModel.value) return
  if (!window.confirm(`确认删除模型端点「${m.name}」吗？\n若正被任何智能体或全局向量召回引用，删除将被安全拦截。`)) {
    return
  }
  deletingModel.value = m.name
  try {
    await api('/llm/models/' + encodeURIComponent(m.name), { method: 'DELETE' })
    if (modelEditorOpen.value && modelForm.name === m.name) {
      modelEditorOpen.value = false
    }
    await loadAll(true)
    flash(`已删除模型端点「${m.name}」`, true)
  } catch (e) {
    flash(e.message)
  } finally {
    deletingModel.value = ''
  }
}

async function saveSettings() {
  const timeoutParsed = parseNonNegInt(settingsForm.timeout_seconds, '单次推理超时秒数', 0)
  if (!timeoutParsed.ok || timeoutParsed.value < 1 || timeoutParsed.value > 3600) {
    return flash('单次推理超时秒数必须为 1~3600 之间的正整数')
  }
  const simParsed = parseOptionalFloat(settingsForm.recall_min_similarity, '最低余弦相似度', -1, 1)
  if (!simParsed.ok || simParsed.value === null) {
    return flash('最低余弦相似度必须为 -1 ~ 1 之间的有效数字')
  }

  savingSettings.value = true
  try {
    const res = await api('/llm/settings', {
      method: 'PUT',
      body: {
        timeout_seconds: timeoutParsed.value,
        embedding_model: String(settingsForm.embedding_model || '').trim(),
        recall_min_similarity: simParsed.value,
      },
    })
    if (res?.settings) {
      applySettings(res.settings)
    }
    if (res?.restart_required) {
      markRestartRequired('修改全局向量召回底座配置')
      flash('全局设置已保存；向量召回变更需点击顶部「立即优雅重启」生效', true)
    } else if (res?.reloaded) {
      flash('全局设置已保存并即时热重载生效（免重启）', true)
    } else {
      flash('全局 LLM 设置已保存', true)
    }
  } catch (e) {
    flash(e.message)
  } finally {
    savingSettings.value = false
  }
}

async function saveOneBot() {
  savingOneBot.value = true
  try {
    const res = await api('/platforms/configs/onebot', {
      method: 'PUT',
      body: {
        self_id: onebotForm.self_id.trim(),
        ws_url: onebotForm.ws_url.trim(),
        access_token: onebotForm.clear_access_token ? '' : onebotForm.access_token.trim(),
        clear_access_token: !!onebotForm.clear_access_token,
      },
    })
    await loadAll(true)
    if (res?.restart_required) {
      markRestartRequired('修改了 OneBot 平台连接配置')
      flash('OneBot 连接配置已保存，请点击顶部「立即优雅重启」使连接器重连生效', true)
    } else {
      flash('OneBot 连接配置已保存', true)
    }
  } catch (e) {
    flash(e.message)
  } finally {
    savingOneBot.value = false
  }
}

async function saveQQBot() {
  savingQQBot.value = true
  try {
    const res = await api('/platforms/configs/qqbot', {
      method: 'PUT',
      body: {
        app_id: qqbotForm.app_id.trim(),
        client_secret: qqbotForm.clear_client_secret ? '' : qqbotForm.client_secret.trim(),
        clear_client_secret: !!qqbotForm.clear_client_secret,
        sandbox: !!qqbotForm.sandbox,
      },
    })
    await loadAll(true)
    if (res?.restart_required) {
      markRestartRequired('修改了 QQ 官方机器人连接配置')
      flash('QQ 官方机器人配置已保存，请点击顶部「立即优雅重启」使连接器重连生效', true)
    } else {
      flash('QQ 官方机器人配置已保存', true)
    }
  } catch (e) {
    flash(e.message)
  } finally {
    savingQQBot.value = false
  }
}

onMounted(() => {
  loadAll(true)
})
</script>
