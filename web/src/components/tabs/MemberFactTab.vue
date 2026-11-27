<template>
  <section id="tab-facts">
    <div class="card">
      <h2>成员事实</h2>
      <div class="row">
        <div><label>群 ID（私聊留空）</label><input v-model="gid"></div>
        <div><label>用户 QQ</label><input v-model="uid" @keydown.enter="loadFacts"></div>
        <div><label>补记事实</label><input v-model="newFact" @keydown.enter="addFact"></div>
      </div>
      <div class="actions">
        <button class="gray" @click="loadFacts">查询</button>
        <button @click="addFact">补记</button>
      </div>
      <div class="tbl-wrap">
        <table id="fact-table">
          <thead>
            <tr><th>事实</th><th></th></tr>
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
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

const gid = ref('')
const uid = ref('')
const newFact = ref('')
const items = ref([])

async function loadFacts() {
  try {
    const d = await api('/member-facts?group_id=' + encodeURIComponent(gid.value.trim()) + '&user_id=' + encodeURIComponent(uid.value.trim()))
    items.value = d.items || []
  } catch (e) {
    flash(e.message)
  }
}

async function addFact() {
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
    loadFacts()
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
    loadFacts()
  } catch (e) {
    flash(e.message)
  }
}
</script>
