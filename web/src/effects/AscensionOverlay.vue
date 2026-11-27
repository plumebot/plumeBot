<template>
  <div v-if="active" class="ascension" :class="stage" :style="{ '--ox': ox + 'px', '--oy': oy + 'px' }" aria-hidden="true">
    <div class="asc-veil"></div>
    <div class="asc-beam"></div>
    <div class="asc-ring r1"></div>
    <div class="asc-ring r2"></div>
    <div class="asc-ring r3"></div>
    <div class="asc-rays"></div>
    <div class="asc-glyph halo-sprite"></div>
    <div class="asc-flash"></div>
    <div class="asc-words">
      <small>ASCENSIO</small>
      <span>{{ words }}</span>
    </div>
  </div>
</template>

<script setup>
// 升天转场：光柱自天而降 → 三重圣环冲击波 → 白光爆闪（此刻切换到管理台）→ 光散。
import { ref } from 'vue'
import { burst, useCelestial } from '../composables/useCelestial.js'

const { fx } = useCelestial()
const active = ref(false)
const stage = ref('')
const ox = ref(0)
const oy = ref(0)
const words = ref('')

const wait = ms => new Promise(r => setTimeout(r, ms))

async function play(x, y, onPeak, text = '欢迎回来，守护者') {
  if (fx.value === 'off') {
    await onPeak?.()
    return
  }
  ox.value = x ?? window.innerWidth / 2
  oy.value = y ?? window.innerHeight / 2
  words.value = text
  active.value = true
  stage.value = 'rise'
  burst(ox.value, oy.value, 16)
  await wait(820)
  stage.value = 'peak'
  await wait(240)
  await onPeak?.()
  burst(window.innerWidth / 2, window.innerHeight * 0.35, 14)
  await wait(380)
  stage.value = 'fade'
  await wait(900)
  active.value = false
  stage.value = ''
}

defineExpose({ play })
</script>
