<template>
  <section id="tab-pwd">
    <div class="card" style="max-width:520px">
      <h2>修改密码</h2>
      <label>旧密码</label>
      <input v-model="oldPassword" type="password" autocomplete="current-password">
      <label>新密码（至少 8 位）</label>
      <input v-model="newPassword" type="password" autocomplete="new-password" @keydown.enter="changePassword">
      <button @click="changePassword">提交</button>
    </div>
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { api, flash } from '../../composables/useApi.js'

const oldPassword = ref('')
const newPassword = ref('')

async function changePassword() {
  try {
    await api('/auth/password', {
      method: 'PUT',
      body: { old_password: oldPassword.value, new_password: newPassword.value },
    })
    flash('密码已修改', true)
    oldPassword.value = ''
    newPassword.value = ''
  } catch (e) {
    flash(e.message)
  }
}
</script>
