<template>
  <div class="remark-inline">
    <div v-if="!editing" class="name-ops-inline">
      <button
        class="gray mini-btn"
        type="button"
        :disabled="disabled || saving || syncing"
        @click="startEdit"
      >更改</button>
      <button
        class="gray mini-btn"
        type="button"
        :disabled="disabled || saving || syncing"
        @click="openConfirm"
      >{{ syncing ? '同步中…' : '同步' }}</button>
    </div>

    <div v-else class="remark-edit-bar">
      <input
        ref="inputRef"
        v-model="draft"
        maxlength="64"
        :placeholder="placeholder"
        @keydown.enter.prevent="submit"
        @keydown.esc.prevent="cancel"
      >
      <button class="mini-btn" type="button" :disabled="saving" @click="submit">保存</button>
      <button
        v-if="manualName"
        class="danger mini-btn"
        type="button"
        :disabled="saving"
        @click="clearManual"
      >清空</button>
      <button class="gray mini-btn" type="button" :disabled="saving" @click="cancel">取消</button>
    </div>

    <Teleport to="body">
      <div v-if="confirmOpen" class="qr-modal-scrim" @click.self="closeConfirm">
        <div class="confirm-modal" role="dialog" aria-modal="true" aria-labelledby="sync-confirm-title">
          <div class="confirm-modal-head">
            <div>
              <h3 id="sync-confirm-title">同步实际名称</h3>
              <p class="muted">目标：{{ targetLabel }} <code v-if="targetId">{{ targetId }}</code></p>
            </div>
            <button class="gray mini-btn" type="button" :disabled="syncing" @click="closeConfirm">关闭</button>
          </div>

          <div class="confirm-modal-body">
            <p>确认向当前已连接的平台拉取最新实际名称并写入数据库吗？</p>
            <div v-if="manualName" class="confirm-modal-warn">
              当前已手动更改名称为「<b>{{ manualName }}</b>」，同步成功后将被平台实际名称覆盖。
            </div>
            <p v-else-if="platformName" class="muted">
              当前已入库名称：{{ platformName }}
            </p>
          </div>

          <div class="confirm-modal-foot">
            <button class="gray mini-btn" type="button" :disabled="syncing" @click="closeConfirm">取消</button>
            <button class="mini-btn" type="button" :disabled="syncing" @click="confirmSync">
              {{ syncing ? '同步中…' : '确认同步' }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup>
import { nextTick, onUnmounted, ref, watch } from 'vue'

const props = defineProps({
  manualName: {
    type: String,
    default: '',
  },
  platformName: {
    type: String,
    default: '',
  },
  targetLabel: {
    type: String,
    default: '对象',
  },
  targetId: {
    type: String,
    default: '',
  },
  placeholder: {
    type: String,
    default: '输入自定义名称（最多 64 字）',
  },
  saving: {
    type: Boolean,
    default: false,
  },
  syncing: {
    type: Boolean,
    default: false,
  },
  disabled: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['save', 'sync'])

const editing = ref(false)
const confirmOpen = ref(false)
const draft = ref(props.manualName || props.platformName || '')
const inputRef = ref(null)

watch(() => [props.manualName, props.platformName], ([manual, plat]) => {
  if (!editing.value) {
    draft.value = manual || plat || ''
  }
})

function onWindowKeydown(e) {
  if (e.key === 'Escape' && confirmOpen.value && !props.syncing) {
    closeConfirm()
  }
}

watch(confirmOpen, (open) => {
  if (open) {
    window.addEventListener('keydown', onWindowKeydown)
  } else {
    window.removeEventListener('keydown', onWindowKeydown)
  }
})

onUnmounted(() => {
  window.removeEventListener('keydown', onWindowKeydown)
})

async function startEdit() {
  draft.value = props.manualName || props.platformName || ''
  editing.value = true
  await nextTick()
  inputRef.value?.focus()
}

function cancel() {
  editing.value = false
  draft.value = props.manualName || props.platformName || ''
}

function submit() {
  emit('save', draft.value.trim(), () => {
    editing.value = false
  })
}

function clearManual() {
  emit('save', '', () => {
    editing.value = false
  })
}

function openConfirm() {
  confirmOpen.value = true
}

function closeConfirm() {
  if (props.syncing) return
  confirmOpen.value = false
}

function confirmSync() {
  emit('sync', () => {
    confirmOpen.value = false
  })
}
</script>
