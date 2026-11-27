<template>
  <section id="tab-jargon">
    <div class="card">
      <h2>群黑话</h2>
      <div class="row">
        <div>
          <label>群 ID</label>
          <input v-model="gid" placeholder="如 123456789" @keydown.enter="loadJargons">
        </div>
        <div>
          <label>新增黑话（默认已确认）</label>
          <input v-model="newJargon" @keydown.enter="addJargon">
        </div>
      </div>
      <div class="actions">
        <button class="gray" @click="loadJargons">列出</button>
        <button @click="addJargon">添加</button>
      </div>
      <div class="tbl-wrap">
        <table id="jargon-table">
          <thead>
            <tr><th>黑话</th><th>状态</th><th></th></tr>
          </thead>
          <tbody>
            <tr v-for="it in items" :key="it.jargon">
              <td>{{ it.jargon }}</td>
              <td>{{ it.status }}</td>
              <td>
                <button v-if="it.status === 'pending'" @click="confirmJargon(it.jargon)">确认</button>
                <button class="danger" @click="delJargon(it.jargon)">删除</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

const gid = ref('')
const newJargon = ref('')
const items = ref([])

async function loadJargons() {
  const id = gid.value.trim()
  if (!id) return flash('请填写群 ID')
  try {
    const d = await api('/groups/' + encodeURIComponent(id) + '/jargons?status=all')
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

async function addJargon() {
  const j = newJargon.value.trim()
  if (!j) return flash('请填写黑话')
  try {
    await api('/groups/' + encodeURIComponent(gid.value.trim()) + '/jargons', {
      method: 'POST',
      body: { jargon: j },
    })
    flash('已添加（默认已确认）', true)
    newJargon.value = ''
    loadJargons()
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
    loadJargons()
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
    loadJargons()
  } catch (e) {
    flash(e.message)
  }
}
</script>
