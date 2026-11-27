<template>
  <span class="split" :aria-label="text">
    <span
      v-for="(ch, i) in chars"
      :key="text + i"
      class="ch"
      :style="{ '--i': i }"
      aria-hidden="true"
    >{{ ch === ' ' ? '\u00a0' : ch }}</span>
  </span>
</template>

<script setup>
// 逐字浮现标题：每个字符依次从光中升起；text 变化时 key 变化 → 重播动画。
import { computed } from 'vue'

const props = defineProps({ text: { type: String, default: '' } })
const chars = computed(() => Array.from(props.text || ''))
</script>
