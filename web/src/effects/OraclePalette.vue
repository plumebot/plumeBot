<template>
  <Transition name="oracle">
    <div v-if="open" class="oracle-scrim" @mousedown.self="close">
      <div class="oracle" role="dialog" aria-label="神谕">
        <div class="oracle-head">
          <span class="halo-sprite oracle-glyph" aria-hidden="true"></span>
          <input
            ref="inputRef"
            v-model="q"
            placeholder="向神谕询问… 输入页面或指令"
            @keydown.down.prevent="move(1)"
            @keydown.up.prevent="move(-1)"
            @keydown.enter.prevent="pick(list[cur])"
            @keydown.esc.prevent="close"
          >
          <kbd>ESC</kbd>
        </div>
        <div class="oracle-list">
          <template v-for="(it, i) in list" :key="it.id">
            <div v-if="i === 0 || list[i - 1].group !== it.group" class="oracle-group">{{ it.group }}</div>
            <div
              class="oracle-item"
              :class="{ on: i === cur }"
              :style="{ '--i': i }"
              @mouseenter="cur = i"
              @click="pick(it)"
            >
              <svg v-if="it.icon" class="ico"><use :href="'#' + it.icon" /></svg>
              <span class="o-t">{{ it.title }}</span>
              <span class="o-s">{{ it.sub }}</span>
            </div>
          </template>
          <div v-if="!list.length" class="oracle-empty">神谕沉默不语 —— 没有匹配项</div>
        </div>
        <div class="oracle-foot"><span><kbd>↑</kbd><kbd>↓</kbd> 选择</span><span><kbd>↵</kbd> 执行</span><span><kbd>Ctrl</kbd><kbd>K</kbd> 随时召唤</span></div>
      </div>
    </div>
  </Transition>
</template>

<script setup>
// 神谕：Ctrl/⌘+K 唤起的命令面板。跳转页面、切换昼夜、调整特效、召唤羽落风暴。
import { computed, nextTick, ref, watch } from 'vue'

const props = defineProps({
  open: { type: Boolean, default: false },
  items: { type: Array, default: () => [] },
})
const emit = defineEmits(['update:open', 'run'])

const q = ref('')
const cur = ref(0)
const inputRef = ref(null)

const list = computed(() => {
  const s = q.value.trim().toLowerCase()
  if (!s) return props.items
  return props.items.filter(it => (it.title + ' ' + (it.sub || '') + ' ' + (it.keys || '')).toLowerCase().includes(s))
})

watch(() => props.open, async (v) => {
  if (!v) return
  q.value = ''
  cur.value = 0
  await nextTick()
  inputRef.value && inputRef.value.focus()
})
watch(q, () => { cur.value = 0 })

function move(d) {
  const n = list.value.length
  if (n) cur.value = (cur.value + d + n) % n
}
function close() { emit('update:open', false) }
function pick(it) {
  if (!it) return
  close()
  emit('run', it)
}
</script>
