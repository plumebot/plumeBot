<template>
  <section id="tab-state">
    <div class="card">
      <h2>运行态（只读）</h2>
      <div class="row">
        <div>
          <label>会话键（群 ID 或 private:QQ）</label>
          <input v-model="sessionKey" @keydown.enter="loadState">
        </div>
      </div>
      <button @click="loadState">查看</button>

      <div id="state-summary">
        <template v-if="status === 'idle'">
          群 ID 形如 <code>123456789</code>，私聊形如 <code>private:10001</code>。运行态在 bot 于该会话产生 auto 回复后才首次落库。
        </template>
        <template v-else-if="status === 'ok'">
          <b>查询成功</b>：会话 {{ queriedKey }}
          ｜ 精力 {{ summary.energy }}
          ｜ 连续回复 {{ summary.consecutive }}
          ｜ 上次回复 {{ summary.lastReply }}
          ｜ 休息至 {{ summary.restUntil }}{{ summary.restRemain > 0 ? `（剩余 ${summary.restRemain}s）` : '' }}
        </template>
        <span v-else style="color:#a33"><b>查询失败</b>：{{ errMsg }}</span>
      </div>

      <pre id="state-view">{{ rawJson }}</pre>
    </div>
  </section>
</template>

<script setup>
import { reactive, ref } from 'vue'
import { api, flash, fmtTime } from '../../composables/useApi.js'

const sessionKey = ref('')
const status = ref('idle')
const queriedKey = ref('')
const errMsg = ref('')
const rawJson = ref('')
const summary = reactive({
  energy: '—',
  consecutive: '—',
  lastReply: '—',
  restUntil: '—',
  restRemain: 0,
})

async function loadState() {
  const key = sessionKey.value.trim()
  if (!key) return flash('请填写会话键（群 ID 或 private:QQ）')
  try {
    const d = await api('/sessions/' + encodeURIComponent(key) + '/state')
    const raw = d.state ?? d
    rawJson.value = JSON.stringify(raw, null, 2)
    const s = raw && typeof raw === 'object' ? raw : {}
    const now = Math.floor(Date.now() / 1000)
    summary.energy = s.energy ?? '—'
    summary.consecutive = s.consecutive_count ?? '—'
    summary.lastReply = fmtTime(s.last_reply_at)
    summary.restUntil = fmtTime(s.rest_until)
    summary.restRemain = s.rest_until ? Math.max(0, s.rest_until - now) : 0
    queriedKey.value = key
    status.value = 'ok'
    flash('运行态查询成功：' + key, true)
  } catch (e) {
    rawJson.value = ''
    errMsg.value = e.message
    status.value = 'err'
    flash(e.message)
  }
}
</script>
