<template>
  <button class="clock" type="button" :title="tip" @click="cyclePhase">
    <svg viewBox="0 0 120 54" class="clock-arc" aria-hidden="true">
      <defs>
        <linearGradient id="clk-g" x1="0" x2="1">
          <stop offset="0" stop-color="var(--gold)" stop-opacity=".1" />
          <stop offset=".5" stop-color="var(--gold)" stop-opacity=".9" />
          <stop offset="1" stop-color="var(--gold)" stop-opacity=".1" />
        </linearGradient>
      </defs>
      <path d="M8 48 A52 52 0 0 1 112 48" fill="none" stroke="url(#clk-g)" stroke-width="1.4" stroke-dasharray="2 3" />
      <line x1="2" y1="48" x2="118" y2="48" stroke="var(--line-2)" stroke-width="1" />
      <g :transform="`translate(${body.x} ${body.y})`">
        <circle r="9" class="clk-glow" />
        <circle v-if="!isNight" r="4.6" class="clk-sun" />
        <path v-else d="M2.6-4.8A5.4 5.4 0 1 0 4.9 3.1 4.4 4.4 0 0 1 2.6-4.8z" class="clk-moon" />
      </g>
    </svg>
    <span class="clock-text">
      <b>{{ hhmm }}</b>
      <small>{{ meta.latin }} · {{ meta.name }}{{ override === 'auto' ? '' : ' ·定' }}</small>
    </span>
  </button>
</template>

<script setup>
// 天穹钟：日/月沿弧线随真实时间行进；点击在 自动 → 晨曦 → 白昼 → 黄昏 → 夜幕 间切换。
import { computed } from 'vue'
import { PHASE_META, useCelestial } from '../composables/useCelestial.js'

const { phase, isNight, override, now, cyclePhase } = useCelestial()

const meta = computed(() => PHASE_META[phase.value])
const hhmm = computed(() => {
  const d = now.value
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0')
})
const body = computed(() => {
  const d = now.value
  const h = d.getHours() + d.getMinutes() / 60
  // 白天 6→18 太阳走一遍；夜里 18→6 月亮走一遍
  let k = isNight.value ? ((h + 6) % 24) / 12 : (h - 6) / 12
  k = Math.min(1, Math.max(0, k))
  const a = Math.PI * (1 - k)
  return { x: 60 + Math.cos(a) * 52, y: 48 - Math.sin(a) * 40 }
})
const tip = computed(() => '天穹相位：' + (override.value === 'auto' ? '自动（随本地时间）' : PHASE_META[override.value].name) + ' · 点击切换')
</script>
