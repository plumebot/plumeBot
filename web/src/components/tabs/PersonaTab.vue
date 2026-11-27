<template>
  <section id="tab-persona">
    <div class="card">
      <h2>人格模板</h2>
      <button class="gray" @click="loadPersonas">刷新列表</button>
      <div class="tbl-wrap">
        <table id="persona-table">
          <thead>
            <tr><th>agent</th><th>名称</th><th>system_prompt</th><th></th></tr>
          </thead>
          <tbody>
            <tr v-for="it in items" :key="it.agent">
              <td>{{ it.agent }}</td>
              <td>{{ it.name }}</td>
              <td style="max-width:380px;word-break:break-all">{{ (it.system_prompt || '').slice(0, 60) }}</td>
              <td><button class="gray" @click="editPersona(it)">编辑</button></td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div id="persona-editor" class="card">
      <h2>编辑人格</h2>
      <div class="row">
        <div><label>agent（不可修改）</label><input v-model="agent"></div>
        <div><label>名称</label><input v-model="name"></div>
      </div>
      <label>system_prompt</label>
      <textarea v-model="systemPrompt" rows="10"></textarea>
      <button @click="upsertPersona">保存（下一条消息生效）</button>
    </div>
  </section>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

const items = ref([])
const agent = ref('')
const name = ref('')
const systemPrompt = ref('')

async function loadPersonas() {
  try {
    const d = await api('/personas')
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

function editPersona(it) {
  agent.value = it.agent || ''
  name.value = it.name || ''
  systemPrompt.value = it.system_prompt || ''
}

async function upsertPersona() {
  const a = agent.value.trim()
  if (!a) return flash('请填写 agent')
  try {
    await api('/personas/' + encodeURIComponent(a), {
      method: 'PUT',
      body: { name: name.value, system_prompt: systemPrompt.value },
    })
    flash('人格已保存（下一条消息生效）', true)
    loadPersonas()
  } catch (e) {
    flash(e.message)
  }
}

onMounted(() => {
  loadPersonas()
})
</script>
