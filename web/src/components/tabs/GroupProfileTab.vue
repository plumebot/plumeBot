<template>
  <section id="tab-profile">
    <div class="card">
      <h2>群画像</h2>
      <div class="row">
        <div>
          <label>群 ID</label>
          <input v-model="gid" placeholder="如 123456789" @keydown.enter="loadProfile">
        </div>
      </div>
      <button class="gray" @click="loadProfile">查看</button>

      <div id="profile-editor" class="subpanel">
        <div class="row">
          <div><label>culture（群文化）</label><input v-model="culture"></div>
          <div><label>active_hours（活跃时段）</label><input v-model="activeHours"></div>
          <div><label>topics（话题，逗号分隔）</label><input v-model="topics"></div>
          <div><label>rules（群规，逗号分隔）</label><input v-model="rules"></div>
          <div><label>atmosphere（氛围，逗号分隔）</label><input v-model="atmosphere"></div>
        </div>
        <div class="actions">
          <button @click="saveProfile">保存（写后失效缓存）</button>
          <button class="danger" @click="deleteProfile">删除画像</button>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

const gid = ref('')
const culture = ref('')
const activeHours = ref('')
const topics = ref('')
const rules = ref('')
const atmosphere = ref('')

function splitCSV(s) {
  return s.split(',').map(x => x.trim()).filter(Boolean)
}

async function loadProfile() {
  const id = gid.value.trim()
  if (!id) return flash('请填写群 ID')
  try {
    const it = await api('/groups/' + encodeURIComponent(id) + '/profile')
    culture.value = it.culture || ''
    activeHours.value = it.active_hours || ''
    topics.value = (it.topics || []).join(',')
    rules.value = (it.rules || []).join(',')
    atmosphere.value = (it.atmosphere || []).join(',')
    flash(it.configured ? '已加载画像' : '该群无画像（走无画像态），可直接填写保存', true)
  } catch (e) {
    flash(e.message)
  }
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
    flash('画像已保存（缓存已失效）', true)
  } catch (e) {
    flash(e.message)
  }
}

async function deleteProfile() {
  const id = gid.value.trim()
  if (!id) return flash('请填写群 ID')
  try {
    await api('/groups/' + encodeURIComponent(id) + '/profile', { method: 'DELETE' })
    flash('画像已删除', true)
  } catch (e) {
    flash(e.message)
  }
}
</script>
