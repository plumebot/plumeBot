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
      <h2>IM 平台连接配置池</h2>
      <div class="agent-toolbar">
        <div class="actions">
          <button id="plat-new-btn" type="button" @click="startCreatePlatform">+ 新增平台配置</button>
          <button id="plat-qr-create-btn" type="button" @click="startQRCreate">+ QQBot 扫码新建</button>
          <button class="gray" type="button" @click="loadAll(false)">刷新配置</button>
        </div>
        <div class="plat-filter-chips">
          <span
            class="plat-chip"
            :class="{ on: platformFilter === 'all' }"
            @click="platformFilter = 'all'"
          >全部</span>
          <span
            class="plat-chip"
            :class="{ on: platformFilter === 'qqbot' }"
            @click="platformFilter = 'qqbot'"
          >QQ 官方机器人</span>
          <span
            class="plat-chip"
            :class="{ on: platformFilter === 'onebot' }"
            @click="platformFilter = 'onebot'"
          >OneBot (NapCat)</span>
        </div>
      </div>

      <div class="tbl-wrap">
        <table id="platform-table">
          <thead>
            <tr>
              <th>配置标识</th>
              <th>备注名称</th>
              <th>平台类型</th>
              <th>连接摘要</th>
              <th>状态与绑定</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in filteredPlatformViews" :key="p.name">
              <td><code>{{ p.name }}</code></td>
              <td>{{ p.display_name || p.name }}</td>
              <td>
                <span class="ag-badge is-plat">{{ platformLabel(p.platform) }}</span>
              </td>
              <td class="cell-break">
                <span v-if="p.platform === 'qqbot'" class="muted">
                  AppID: {{ p.qqbot?.app_id || '未配置' }} ·
                  {{ p.qqbot?.sandbox ? '沙箱' : '正式' }} ·
                  密钥: {{ p.qqbot?.client_secret_set ? (p.qqbot.client_secret_masked || '已配置') : '未配置' }}
                </span>
                <span v-else class="muted">
                  QQ: {{ p.onebot?.self_id || '未填' }} ·
                  {{ p.onebot?.ws_url || '默认 WS' }}
                  <template v-if="p.onebot?.webui_url"> · WebUI 已配</template>
                </span>
              </td>
              <td>
                <div class="ag-badges">
                  <span v-if="p.is_running" class="ag-badge is-active">运行中</span>
                  <span class="ag-badge" :class="p.ready ? 'is-ok' : 'is-warn'">
                    {{ p.ready ? '配置就绪' : '待完善' }}
                  </span>
                  <span v-if="hasAnyEnv(p)" class="ag-badge is-env">ENV 托管</span>
                  <span v-if="p.bound_agents?.length" class="ag-badge">
                    绑定: {{ p.bound_agents.join(', ') }}
                  </span>
                </div>
              </td>
              <td>
                <button
                  type="button"
                  :disabled="deletingPlatform === p.name"
                  @click="startQRExisting(p)"
                >{{ p.platform === 'qqbot' ? '扫码绑定' : '扫码登录' }}</button>
                <button class="gray" type="button" :disabled="deletingPlatform === p.name" @click="editPlatform(p)">编辑</button>
                <button class="danger" type="button" :disabled="deletingPlatform === p.name" @click="deletePlatform(p)">删除</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="platEditorOpen" ref="platEditorRef" class="subpanel">
        <div class="editor-head">
          <h3>{{ platMode === 'create' ? '新增平台连接配置' : `编辑连接配置 · ${platForm.name}` }}</h3>
          <button class="gray mini-btn" type="button" @click="platEditorOpen = false">收起</button>
        </div>

        <div class="row">
          <div>
            <label>配置标识（name）</label>
            <input
              v-model="platForm.name"
              :disabled="platMode === 'edit'"
              placeholder="如 qqbot-prod / napcat-alt"
            >
          </div>
          <div>
            <label>备注名称（display_name）</label>
            <input v-model="platForm.display_name" placeholder="如 正式主号 / 沙箱测试号">
          </div>
          <div>
            <label>平台类型（platform）</label>
            <select v-model="platForm.platform" :disabled="platMode === 'edit'">
              <option value="qqbot">qqbot（QQ 官方机器人）</option>
              <option value="onebot">onebot（OneBot v11 · NapCat）</option>
            </select>
          </div>
        </div>

        <template v-if="platForm.platform === 'onebot'">
          <div class="row">
            <div>
              <label>
                Bot QQ 号（self_id）
                <span v-if="editingPlatView?.env_overridden?.self_id" class="ag-badge is-env inline-badge">ENV 托管</span>
              </label>
              <input v-model="platForm.self_id" inputmode="numeric" placeholder="可选；或通过扫码登录自动回填">
            </div>
            <div>
              <label>WebSocket 地址（ws_url）</label>
              <input v-model="platForm.ws_url" placeholder="如 ws://127.0.0.1:3001">
            </div>
            <div>
              <label>
                Access Token（当前：{{ platAccessTokenLabel }}）
                <span v-if="editingPlatView?.env_overridden?.access_token" class="ag-badge is-env inline-badge">ENV 托管</span>
              </label>
              <input
                v-model="platForm.access_token"
                type="password"
                autocomplete="new-password"
                :disabled="platForm.clear_access_token"
                placeholder="留空保持现有 Access Token"
              >
              <label v-if="platMode === 'edit'" class="chk-line">
                <input v-model="platForm.clear_access_token" type="checkbox" @change="onToggleClearPlatAccessToken">
                <span>清空已保存的 Access Token</span>
              </label>
            </div>
          </div>

          <div class="row">
            <div>
              <label>NapCat WebUI 地址（用于台内扫码登录）</label>
              <input v-model="platForm.webui_url" placeholder="如 http://127.0.0.1:6099（可选）">
            </div>
            <div>
              <label>
                NapCat WebUI Token（当前：{{ platWebUITokenLabel }}）
                <span v-if="editingPlatView?.env_overridden?.webui_token" class="ag-badge is-env inline-badge">ENV 托管</span>
              </label>
              <input
                v-model="platForm.webui_token"
                type="password"
                autocomplete="new-password"
                :disabled="platForm.clear_webui_token"
                placeholder="留空保持现有 WebUI Token"
              >
            </div>
            <div v-if="platMode === 'edit'" class="chk-col">
              <label>WebUI Token 清理</label>
              <label class="chk-line">
                <input v-model="platForm.clear_webui_token" type="checkbox" @change="onToggleClearWebUIToken">
                <span>清空已保存的 WebUI Token</span>
              </label>
            </div>
          </div>
        </template>

        <template v-else>
          <div class="row">
            <div>
              <label>
                AppID（app_id）
                <span v-if="editingPlatView?.env_overridden?.app_id" class="ag-badge is-env inline-badge">ENV 托管</span>
              </label>
              <input v-model="platForm.app_id" placeholder="QQ 开放平台机器人 AppID">
            </div>
            <div>
              <label>
                Client Secret（当前：{{ platQQSecretLabel }}）
                <span v-if="editingPlatView?.env_overridden?.client_secret" class="ag-badge is-env inline-badge">ENV 托管</span>
              </label>
              <input
                v-model="platForm.client_secret"
                type="password"
                autocomplete="new-password"
                :disabled="platForm.clear_client_secret"
                placeholder="留空保持现有 Client Secret"
              >
              <label v-if="platMode === 'edit'" class="chk-line">
                <input v-model="platForm.clear_client_secret" type="checkbox" @change="onToggleClearQQSecret">
                <span>清空已保存的 Client Secret</span>
              </label>
            </div>
            <div class="chk-col">
              <label>运行环境</label>
              <label class="chk-line">
                <input v-model="platForm.sandbox" type="checkbox">
                <span>启用沙箱环境（sandbox）</span>
              </label>
            </div>
          </div>
        </template>

        <div class="actions">
          <button type="button" :disabled="savingPlatform" @click="savePlatform">
            {{ platMode === 'create' ? '创建平台配置' : '保存平台配置' }}
          </button>
          <button class="gray" type="button" @click="platEditorOpen = false">取消</button>
        </div>
      </div>

      <div v-if="qrCreateFormOpen" class="subpanel">
        <div class="editor-head">
          <h3>QQBot 扫码一键新建配置</h3>
          <button class="gray mini-btn" type="button" @click="qrCreateFormOpen = false">收起</button>
        </div>
        <div class="row">
          <div>
            <label>新配置标识（name）</label>
            <input v-model="qrCreateForm.name" placeholder="如 qqbot-main">
          </div>
          <div>
            <label>备注名称（display_name）</label>
            <input v-model="qrCreateForm.display_name" placeholder="如 正式主号">
          </div>
          <div class="chk-col">
            <label>运行环境</label>
            <label class="chk-line">
              <input v-model="qrCreateForm.sandbox" type="checkbox">
              <span>启用沙箱环境（sandbox）</span>
            </label>
          </div>
        </div>
        <div class="actions">
          <button type="button" :disabled="qrLoading" @click="submitQRCreate">生成绑定二维码</button>
          <button class="gray" type="button" @click="qrCreateFormOpen = false">取消</button>
        </div>
      </div>
    </div>

    <QRConnectModal
      :open="qrModalOpen"
      :session="qrSession"
      :loading="qrLoading"
      :error-msg="qrError"
      @close="onQRModalClose"
      @retry="retryQR"
      @succeeded="onQRSucceeded"
    />
  </section>
</template>

<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'
import QRConnectModal from '../QRConnectModal.vue'
import {
  markRestartRequired,
  parseNonNegInt,
  parseOptionalFloat,
  platformLabel,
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
const platformFilter = ref('all')
const platEditorOpen = ref(false)
const platMode = ref('create')
const platEditorRef = ref(null)
const savingPlatform = ref(false)
const deletingPlatform = ref('')

const platForm = reactive({
  name: '',
  display_name: '',
  platform: 'qqbot',
  self_id: '',
  ws_url: 'ws://127.0.0.1:3001',
  access_token: '',
  clear_access_token: false,
  webui_url: '',
  webui_token: '',
  clear_webui_token: false,
  app_id: '',
  client_secret: '',
  clear_client_secret: false,
  sandbox: false,
})

const qrCreateFormOpen = ref(false)
const qrCreateForm = reactive({
  name: '',
  display_name: '',
  sandbox: false,
})
const qrModalOpen = ref(false)
const qrLoading = ref(false)
const qrSession = ref(null)
const qrError = ref('')
let lastQRAction = null

const filteredPlatformViews = computed(() => {
  if (platformFilter.value === 'all') return platformViews.value
  return platformViews.value.filter(v => v.platform === platformFilter.value)
})

const editingPlatView = computed(() =>
  platMode.value === 'edit' ? platformViews.value.find(v => v.name === platForm.name) || null : null,
)

const platAccessTokenLabel = computed(() => {
  const ob = editingPlatView.value?.onebot
  if (!ob) return '未配置'
  return ob.access_token_set ? (ob.access_token_masked || '已配置') : '未配置'
})

const platWebUITokenLabel = computed(() => {
  const ob = editingPlatView.value?.onebot
  if (!ob) return '未配置'
  return ob.webui_token_set ? (ob.webui_token_masked || '已配置') : '未配置'
})

const platQQSecretLabel = computed(() => {
  const qb = editingPlatView.value?.qqbot
  if (!qb) return '未配置'
  return qb.client_secret_set ? (qb.client_secret_masked || '已配置') : '未配置'
})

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

// 已由 platAccessTokenLabel / platQQSecretLabel 替代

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

function onToggleClearPlatAccessToken() {
  if (platForm.clear_access_token) platForm.access_token = ''
}

function onToggleClearWebUIToken() {
  if (platForm.clear_webui_token) platForm.webui_token = ''
}

function onToggleClearQQSecret() {
  if (platForm.clear_client_secret) platForm.client_secret = ''
}

function startCreatePlatform() {
  qrCreateFormOpen.value = false
  platMode.value = 'create'
  platForm.name = ''
  platForm.display_name = ''
  platForm.platform = 'qqbot'
  platForm.self_id = ''
  platForm.ws_url = 'ws://127.0.0.1:3001'
  platForm.access_token = ''
  platForm.clear_access_token = false
  platForm.webui_url = ''
  platForm.webui_token = ''
  platForm.clear_webui_token = false
  platForm.app_id = ''
  platForm.client_secret = ''
  platForm.clear_client_secret = false
  platForm.sandbox = false
  platEditorOpen.value = true
  nextTick(() => {
    platEditorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

function editPlatform(p) {
  qrCreateFormOpen.value = false
  platMode.value = 'edit'
  platForm.name = p.name || ''
  platForm.display_name = p.display_name || ''
  platForm.platform = p.platform || 'onebot'
  platForm.self_id = p.onebot?.self_id || ''
  platForm.ws_url = p.onebot?.ws_url || 'ws://127.0.0.1:3001'
  platForm.access_token = ''
  platForm.clear_access_token = false
  platForm.webui_url = p.onebot?.webui_url || ''
  platForm.webui_token = ''
  platForm.clear_webui_token = false
  platForm.app_id = p.qqbot?.app_id || ''
  platForm.client_secret = ''
  platForm.clear_client_secret = false
  platForm.sandbox = !!p.qqbot?.sandbox
  platEditorOpen.value = true
  nextTick(() => {
    platEditorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

async function savePlatform() {
  const name = platForm.name.trim()
  if (!name) return flash('请填写配置标识（name）')

  const payload = {
    name,
    display_name: platForm.display_name.trim(),
    platform: platForm.platform,
    self_id: platForm.self_id.trim(),
    ws_url: platForm.ws_url.trim(),
    access_token: platForm.clear_access_token ? '' : platForm.access_token.trim(),
    clear_access_token: !!platForm.clear_access_token,
    webui_url: platForm.webui_url.trim(),
    webui_token: platForm.clear_webui_token ? '' : platForm.webui_token.trim(),
    clear_webui_token: !!platForm.clear_webui_token,
    app_id: platForm.app_id.trim(),
    client_secret: platForm.clear_client_secret ? '' : platForm.client_secret.trim(),
    clear_client_secret: !!platForm.clear_client_secret,
    sandbox: !!platForm.sandbox,
  }

  savingPlatform.value = true
  try {
    if (platMode.value === 'create') {
      await api('/platforms/configs', { method: 'POST', body: payload })
      await loadAll(true)
      platEditorOpen.value = false
      flash(`平台配置「${name}」已创建`, true)
    } else {
      const res = await api('/platforms/configs/' + encodeURIComponent(name), {
        method: 'PUT',
        body: payload,
      })
      await loadAll(true)
      platEditorOpen.value = false
      if (res?.restart_required) {
        markRestartRequired(`修改了平台连接配置「${name}」`)
        flash(`配置「${name}」已保存，请点击顶部「立即优雅重启」使连接器重连生效`, true)
      } else {
        flash(`配置「${name}」已保存`, true)
      }
    }
  } catch (e) {
    flash(e.message)
  } finally {
    savingPlatform.value = false
  }
}

async function deletePlatform(p) {
  if (deletingPlatform.value) return
  if (!window.confirm(`确认删除平台配置「${p.display_name || p.name}」（${p.name}）吗？\n若正被任何智能体引用或运行中，删除将被安全拦截。`)) {
    return
  }
  deletingPlatform.value = p.name
  try {
    await api('/platforms/configs/' + encodeURIComponent(p.name), { method: 'DELETE' })
    if (platEditorOpen.value && platForm.name === p.name) {
      platEditorOpen.value = false
    }
    await loadAll(true)
    flash(`已删除平台配置「${p.name}」`, true)
  } catch (e) {
    flash(e.message)
  } finally {
    deletingPlatform.value = ''
  }
}

function startQRCreate() {
  platEditorOpen.value = false
  qrCreateForm.name = ''
  qrCreateForm.display_name = ''
  qrCreateForm.sandbox = false
  qrCreateFormOpen.value = true
}

async function submitQRCreate() {
  const name = qrCreateForm.name.trim()
  if (!name) return flash('请填写新配置标识（name）')
  await launchQRSession(() => api('/platforms/qr/start', {
    method: 'POST',
    body: {
      mode: 'create',
      name,
      display_name: qrCreateForm.display_name.trim(),
      platform: 'qqbot',
      sandbox: !!qrCreateForm.sandbox,
    },
  }))
}

async function startQRExisting(p) {
  if (p.platform === 'onebot' && !p.onebot?.webui_url) {
    editPlatform(p)
    return flash('请先填写 NapCat WebUI 地址并保存后再发起扫码登录')
  }
  await launchQRSession(() => api('/platforms/configs/' + encodeURIComponent(p.name) + '/qr/start', {
    method: 'POST',
    body: {},
  }))
}

async function launchQRSession(fetcher) {
  lastQRAction = fetcher
  qrModalOpen.value = true
  qrLoading.value = true
  qrSession.value = null
  qrError.value = ''
  try {
    const sess = await fetcher()
    qrSession.value = sess
  } catch (e) {
    qrError.value = e?.message || '发起扫码失败'
  } finally {
    qrLoading.value = false
  }
}

function retryQR() {
  if (lastQRAction) {
    launchQRSession(lastQRAction)
  }
}

function onQRModalClose() {
  qrModalOpen.value = false
  qrSession.value = null
  qrError.value = ''
}

async function onQRSucceeded(res) {
  qrCreateFormOpen.value = false
  await loadAll(true)
  setTimeout(() => {
    qrModalOpen.value = false
    qrSession.value = null
  }, 600)
  if (res?.restart_required) {
    markRestartRequired(`通过扫码更新了运行中配置「${res.config_name}」`)
    flash(`扫码成功，已更新配置「${res.config_name}」；请点击顶部「立即优雅重启」生效`, true)
  } else {
    flash(`扫码成功，配置「${res?.config_name || ''}」已就绪`, true)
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

// 已合并到 savePlatform / startQRExisting

onMounted(() => {
  loadAll(true)
})
</script>
