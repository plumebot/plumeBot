<template>
  <div class="remark-inline">
    <template v-if="!editing">
      <button class="gray mini-btn" type="button" :disabled="disabled" @click="startEdit">
        {{ modelValue ? '改备注' : '+ 备注' }}
      </button>
    </template>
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
        v-if="modelValue"
        class="danger mini-btn"
        type="button"
        :disabled="saving"
        @click="clearRemark"
      >清空</button>
      <button class="gray mini-btn" type="button" :disabled="saving" @click="cancel">取消</button>
    </div>
  </div>
</template>

<script setup>
import { nextTick, ref, watch } from 'vue'

const props = defineProps({
  modelValue: {
    type: String,
    default: '',
  },
  placeholder: {
    type: String,
    default: '输入备注名（最多 64 字）',
  },
  saving: {
    type: Boolean,
    default: false,
  },
  disabled: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['save'])

const editing = ref(false)
const draft = ref(props.modelValue || '')
const inputRef = ref(null)

watch(() => props.modelValue, (val) => {
  if (!editing.value) {
    draft.value = val || ''
  }
})

async function startEdit() {
  draft.value = props.modelValue || ''
  editing.value = true
  await nextTick()
  inputRef.value?.focus()
}

function cancel() {
  editing.value = false
  draft.value = props.modelValue || ''
}

function submit() {
  emit('save', draft.value.trim(), () => {
    editing.value = false
  })
}

function clearRemark() {
  emit('save', '', () => {
    editing.value = false
  })
}
</script>
