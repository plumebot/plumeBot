<template>
  <div class="mon-chart-body">
    <div class="orrery-pie">
      <svg viewBox="0 0 192 192" aria-hidden="true">
        <circle class="op-orbit" cx="96" cy="96" r="88" />
        <line
          v-for="tk in TICKS"
          :key="tk.i"
          class="op-tick"
          :x1="tk.x1"
          :y1="tk.y1"
          :x2="tk.x2"
          :y2="tk.y2"
        />
        <circle class="op-track" cx="96" cy="96" :r="RADIUS" />
        <template v-if="!unavailable">
          <circle
            v-for="arc in arcs"
            :key="arc.key"
            class="op-seg"
            :class="{ 'is-active': activeKey === arc.key, 'is-dim': activeKey !== null && activeKey !== arc.key }"
            cx="96"
            cy="96"
            :r="RADIUS"
            :stroke="arc.color"
            :style="{ '--seg-glow': arc.color }"
            :stroke-dasharray="arc.dashArray"
            :stroke-dashoffset="arc.dashOffset"
            transform="rotate(-90 96 96)"
            @mouseenter="activeKey = arc.key"
            @mouseleave="activeKey = null"
          />
        </template>
        <circle class="op-inner-ring" cx="96" cy="96" r="49" />
      </svg>
      <div class="op-center">
        <div class="op-val">{{ displayCenter.val }}</div>
        <div v-if="displayCenter.sub" class="op-sub" :title="displayCenter.sub">{{ displayCenter.sub }}</div>
        <div class="op-lbl">{{ displayCenter.lbl }}</div>
      </div>
    </div>

    <div class="mon-legend">
      <div v-if="unavailable" class="mon-legend-empty">{{ unavailableText || '暂不可用' }}</div>
      <template v-else>
        <div
          v-for="seg in renderedSegments"
          :key="seg.key"
          class="lg-item"
          :class="{ 'is-active': activeKey === seg.key }"
          tabindex="0"
          @mouseenter="activeKey = seg.key"
          @mouseleave="activeKey = null"
          @focus="activeKey = seg.key"
          @blur="activeKey = null"
        >
          <span class="lg-dot" :style="{ background: seg.color }"></span>
          <span class="lg-name" :title="seg.label">{{ seg.label }}</span>
          <span class="lg-val">{{ seg.displayVal }}</span>
          <span class="lg-pct">{{ seg.pctText }}</span>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'

const props = defineProps({
  segments: {
    type: Array,
    default: () => [],
  },
  centerVal: {
    type: String,
    default: '—',
  },
  centerSub: {
    type: String,
    default: '',
  },
  centerLbl: {
    type: String,
    default: '',
  },
  unavailable: {
    type: Boolean,
    default: false,
  },
  unavailableText: {
    type: String,
    default: '暂不可用',
  },
})

const RADIUS = 64
const CIRCUMFERENCE = 2 * Math.PI * RADIUS

const TICKS = Array.from({ length: 12 }, (_, i) => {
  const a = (i / 12) * Math.PI * 2
  const r1 = i % 3 === 0 ? 85 : 87
  const r2 = 91
  return {
    i,
    x1: (96 + Math.cos(a) * r1).toFixed(1),
    y1: (96 + Math.sin(a) * r1).toFixed(1),
    x2: (96 + Math.cos(a) * r2).toFixed(1),
    y2: (96 + Math.sin(a) * r2).toFixed(1),
  }
})

const activeKey = ref(null)

const safeTotal = computed(() => {
  const sum = props.segments.reduce((acc, s) => acc + Math.max(0, Number(s?.value || 0)), 0)
  return Number.isFinite(sum) && sum > 0 ? sum : 0
})

const renderedSegments = computed(() => {
  const total = safeTotal.value
  return props.segments.map((s) => {
    const v = Math.max(0, Number(s?.value || 0))
    const pct = total > 0 ? (v / total) * 100 : 0
    return {
      ...s,
      numericValue: v,
      pct,
      pctText: total > 0 ? `${pct.toFixed(1)}%` : '0.0%',
    }
  })
})

const arcs = computed(() => {
  const total = safeTotal.value
  if (total <= 0) return []
  const nonZero = renderedSegments.value.filter(seg => seg.numericValue > 0)
  const gap = nonZero.length > 1 ? 2.4 : 0
  let offset = 0
  return nonZero.map((seg) => {
    const frac = seg.numericValue / total
    const len = Math.max(0, frac * CIRCUMFERENCE - (frac > 0.015 ? gap : 0))
    const dashOffset = -offset
    offset += frac * CIRCUMFERENCE
    return {
      key: seg.key,
      color: seg.color,
      dashArray: `${len.toFixed(2)} ${(CIRCUMFERENCE - len).toFixed(2)}`,
      dashOffset: dashOffset.toFixed(2),
    }
  })
})

const displayCenter = computed(() => {
  if (props.unavailable) {
    return { val: '—', sub: '', lbl: props.unavailableText || '暂不可用' }
  }
  const key = activeKey.value
  if (key !== null) {
    const seg = renderedSegments.value.find(s => s.key === key)
    if (seg) {
      return {
        val: seg.pctText,
        sub: seg.displayVal || '',
        lbl: seg.shortLabel || seg.label,
      }
    }
  }
  return {
    val: props.centerVal,
    sub: props.centerSub,
    lbl: props.centerLbl,
  }
})
</script>
