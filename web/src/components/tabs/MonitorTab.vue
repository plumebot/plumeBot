<template>
  <section id="tab-monitor">
    <!-- 顶部单行极简控制条 -->
    <div class="mon-toolbar">
      <div class="mon-status">
        <span class="mon-live-pill" :class="{ paused: !isPollingActive && !loadErr, err: !!loadErr }" :title="loadErr || ''">
          <span class="mon-live-dot" aria-hidden="true"></span>
          <span>{{ liveLabel }}</span>
        </span>
        <span v-if="metrics?.collected_at" class="muted">采样 {{ fmtLogTS(metrics.collected_at) }}</span>
      </div>
      <div class="mon-ops">
        <select v-model.number="intervalMs" class="mon-sel" aria-label="刷新间隔">
          <option :value="3000">3s</option>
          <option :value="5000">5s</option>
          <option :value="10000">10s</option>
          <option :value="0">暂停</option>
        </select>
        <button class="gray mini-btn" type="button" :disabled="loading" @click="fetchMetrics(false, false)">刷新</button>
        <button class="mini-btn" type="button" :disabled="loading" @click="fetchMetrics(true, false)">重扫外存</button>
      </div>
    </div>

    <div v-if="loadErr && !metrics" class="card">
      <div class="msg err" style="display:block;margin:0">{{ loadErr }}</div>
    </div>

    <!-- 核心 2×2 星盘环形饼图网格（置顶） -->
    <div class="mon-grid">
      <!-- 1. 主机 CPU -->
      <article class="card mon-card">
        <div class="mon-card-head">
          <h2>主机 CPU</h2>
          <span class="ag-badge" :class="cpuBadge.cls">{{ cpuBadge.text }}</span>
        </div>
        <OrreryPieChart
          :segments="cpuSegments"
          :center-val="cpuCenterVal"
          :center-sub="cpuCoresText"
          center-lbl="总负载"
          :unavailable="!cpuAvailable"
          unavailable-text="采样准备中"
        />
        <div class="mon-stats">
          <div class="mon-st"><div class="k">逻辑核心</div><div class="v">{{ cpuCoresText }}</div></div>
          <div class="mon-st"><div class="k">进程 CPU</div><div class="v">{{ cpuProcText }}</div></div>
          <div class="mon-st"><div class="k">LoadAvg</div><div class="v">{{ loadAvgText }}</div></div>
        </div>
      </article>

      <!-- 2. 主机内存 -->
      <article class="card mon-card">
        <div class="mon-card-head">
          <h2>主机内存</h2>
          <span class="ag-badge" :class="memBadge.cls">{{ memBadge.text }}</span>
        </div>
        <OrreryPieChart
          :segments="memSegments"
          :center-val="memCenterVal"
          :center-sub="memCenterSub"
          center-lbl="已用内存"
          :unavailable="!hostMemAvailable"
          unavailable-text="暂不可用"
        />
        <div class="mon-stats">
          <div class="mon-st"><div class="k">总内存</div><div class="v">{{ hostMemAvailable ? fmtBytes(hostMem.total_bytes) : '—' }}</div></div>
          <div class="mon-st"><div class="k">程序占比</div><div class="v">{{ procMemPctText }}</div></div>
          <div class="mon-st"><div class="k">可用</div><div class="v">{{ hostMemAvailable ? fmtBytes(hostMem.available_bytes) : '—' }}</div></div>
        </div>
      </article>

      <!-- 3. 程序内存 -->
      <article class="card mon-card">
        <div class="mon-card-head">
          <h2>程序内存</h2>
          <span class="ag-badge is-active">Go Runtime</span>
        </div>
        <OrreryPieChart
          :segments="procSegments"
          :center-val="procCenterVal"
          :center-sub="procCenterSub"
          :center-lbl="procCenterLbl"
          :unavailable="!metrics"
        />
        <div class="mon-stats cols-4">
          <div class="mon-st"><div class="k">RSS</div><div class="v">{{ procMem.rss_available ? fmtBytes(procMem.rss_bytes) : '—' }}</div></div>
          <div class="mon-st"><div class="k">Go Sys</div><div class="v">{{ metrics ? fmtBytes(procMem.go_sys_bytes) : '—' }}</div></div>
          <div class="mon-st"><div class="k">Goroutine</div><div class="v">{{ metrics ? procMem.goroutines : '—' }}</div></div>
          <div class="mon-st"><div class="k">GC 次数</div><div class="v">{{ metrics ? procMem.num_gc : '—' }}</div></div>
        </div>
      </article>

      <!-- 4. 外存存储 -->
      <article class="card mon-card">
        <div class="mon-card-head">
          <h2>外存存储</h2>
          <div class="mon-seg-tabs" role="tablist" aria-label="外存视角">
            <button class="mon-seg-tab" :class="{ on: storTab === 'disk' }" type="button" role="tab" :aria-selected="String(storTab === 'disk')" @click="storTab = 'disk'">磁盘分区</button>
            <button class="mon-seg-tab" :class="{ on: storTab === 'app' }" type="button" role="tab" :aria-selected="String(storTab === 'app')" @click="storTab = 'app'">程序数据</button>
          </div>
        </div>

        <template v-if="storTab === 'disk'">
          <div v-if="disks.length > 0" class="mon-disk-picker">
            <span class="muted">分区</span>
            <div class="mon-disk-pills">
              <button
                v-for="dk in disks"
                :key="dk.id"
                type="button"
                class="mon-disk-pill"
                :class="{ on: activeDisk && activeDisk.id === dk.id }"
                :title="dk.file_system ? `${dk.mount_point} (${dk.file_system})` : dk.mount_point"
                @click="selectedDiskId = dk.id"
              >{{ dk.mount_point }}</button>
            </div>
          </div>
          <OrreryPieChart
            :segments="diskSegments"
            :center-val="activeDisk ? `${activeDisk.used_percent.toFixed(1)}%` : '—'"
            :center-sub="activeDisk ? (activeDisk.file_system ? `${activeDisk.id} · ${activeDisk.file_system}` : activeDisk.id) : ''"
            center-lbl="分区占用"
            :unavailable="!activeDisk"
            unavailable-text="无可用分区"
          />
          <div class="mon-stats">
            <div class="mon-st"><div class="k">总容量</div><div class="v">{{ activeDisk ? fmtBytes(activeDisk.total_bytes) : '—' }}</div></div>
            <div class="mon-st"><div class="k">已用</div><div class="v">{{ activeDisk ? fmtBytes(activeDisk.used_bytes) : '—' }}</div></div>
            <div class="mon-st"><div class="k">可用</div><div class="v">{{ activeDisk ? fmtBytes(activeDisk.free_bytes) : '—' }}</div></div>
          </div>
        </template>

        <template v-else>
          <OrreryPieChart
            :segments="appStorageSegments"
            :center-val="metrics ? fmtBytes(storage.app_total_bytes) : '—'"
            center-sub="本地目录合计"
            center-lbl="程序数据"
            :unavailable="!metrics"
          />
          <div class="mon-stats">
            <div class="mon-st"><div class="k">数据总计</div><div class="v">{{ metrics ? fmtBytes(storage.app_total_bytes) : '—' }}</div></div>
            <div class="mon-st"><div class="k">数据库占比</div><div class="v">{{ dbShareText }}</div></div>
            <div class="mon-st"><div class="k">扫描时间</div><div class="v">{{ storage.app_cached_at ? fmtLogTS(storage.app_cached_at) : '—' }}</div></div>
          </div>
        </template>
      </article>
    </div>

    <!-- 底部紧凑版：节点与进程概览 -->
    <section class="card mon-overview-compact">
      <div class="mon-ov-head">节点与进程概览</div>
      <div class="mon-ov-grid">
        <div class="mon-ov-item"><span class="k">主机名</span><span class="v">{{ host.hostname || '—' }}</span></div>
        <div class="mon-ov-item"><span class="k">系统 / 架构</span><span class="v">{{ metrics ? `${host.os}/${host.arch}` : '—' }}</span></div>
        <div class="mon-ov-item"><span class="k">主机运行</span><span class="v">{{ host.uptime_available ? fmtDuration(host.uptime_seconds) : '—' }}</span></div>
        <div class="mon-ov-item"><span class="k">进程运行</span><span class="v">{{ metrics ? fmtDuration(host.process_uptime_seconds) : '—' }}</span></div>
      </div>
    </section>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import OrreryPieChart from '../OrreryPieChart.vue'
import { api, flash, fmtBytes, fmtDuration, fmtLogTS } from '../../composables/useApi.js'

const metrics = ref(null)
const loading = ref(false)
const loadErr = ref('')
const intervalMs = ref(5000)
const storTab = ref('disk')
const selectedDiskId = ref('')
const pageVisible = ref(typeof document !== 'undefined' ? !document.hidden : true)

let timer = null
let activeController = null
let unmounted = false

const host = computed(() => metrics.value?.host || {})
const cpu = computed(() => metrics.value?.cpu || {})
const hostMem = computed(() => metrics.value?.host_memory || {})
const procMem = computed(() => metrics.value?.process_memory || {})
const storage = computed(() => metrics.value?.storage || {})
const disks = computed(() => storage.value.disks || [])
const appItems = computed(() => storage.value.app_items || [])

const cpuAvailable = computed(() => !!cpu.value.available)
const hostMemAvailable = computed(() => !!hostMem.value.available && Number(hostMem.value.total_bytes || 0) > 0)

const isPollingActive = computed(() => intervalMs.value > 0 && pageVisible.value)
const liveLabel = computed(() => {
  if (loadErr.value) return '刷新失败'
  if (!pageVisible.value) return '后台已暂停'
  if (intervalMs.value <= 0) return '已暂停'
  return `自动 · ${intervalMs.value / 1000}s`
})

function levelMeta(pct, okText = '平稳', warnText = '偏高', dangerText = '偏满') {
  if (pct >= 85) return { cls: 'is-warn', text: dangerText, color: 'var(--rose)' }
  if (pct >= 70) return { cls: 'is-active', text: warnText, color: 'var(--amber)' }
  return { cls: 'is-ok', text: okText, color: 'var(--pri)' }
}

// 1. CPU
const cpuUsed = computed(() => Math.min(100, Math.max(0, Number(cpu.value.used_percent || 0))))
const cpuProc = computed(() => Math.min(cpuUsed.value, Math.max(0, Number(cpu.value.process_percent || 0))))
const cpuBadge = computed(() => {
  if (!cpuAvailable.value) return { cls: 'is-muted', text: '采样中' }
  return levelMeta(cpuUsed.value, '平稳', '偏高', '高负载')
})
const cpuSegments = computed(() => {
  if (!cpuAvailable.value) return []
  const proc = cpuProc.value
  const other = Math.max(0, cpuUsed.value - proc)
  const idle = Math.max(0, 100 - cpuUsed.value)
  return [
    { key: 'proc', label: 'PlumeBot', shortLabel: 'PLUMEBOT', value: proc, color: 'var(--gold)', displayVal: `${proc.toFixed(1)}%` },
    { key: 'other', label: '其他负载', shortLabel: 'OTHER', value: other, color: cpuBadge.value.color, displayVal: `${other.toFixed(1)}%` },
    { key: 'idle', label: '空闲', shortLabel: 'IDLE', value: idle, color: 'var(--mon-track)', displayVal: `${idle.toFixed(1)}%` },
  ]
})
const cpuCenterVal = computed(() => (cpuAvailable.value ? `${cpuUsed.value.toFixed(1)}%` : '—'))
const cpuCoresText = computed(() => (cpu.value.cores ? `${cpu.value.cores} 核` : '—'))
const cpuProcText = computed(() => (cpuAvailable.value ? `${cpuProc.value.toFixed(1)}%` : '—'))
const loadAvgText = computed(() => {
  if (!cpu.value.load_available) return '—'
  return `${Number(cpu.value.load_1 || 0).toFixed(2)} / ${Number(cpu.value.load_5 || 0).toFixed(2)}`
})

// 2. 主机内存
const memUsedPct = computed(() => Math.min(100, Math.max(0, Number(hostMem.value.used_percent || 0))))
const memBadge = computed(() => {
  if (!hostMemAvailable.value) return { cls: 'is-muted', text: '—' }
  return levelMeta(memUsedPct.value, '充足', '偏高', '紧张')
})
const memSegments = computed(() => {
  if (!hostMemAvailable.value) return []
  const total = Number(hostMem.value.total_bytes || 0)
  const used = Number(hostMem.value.used_bytes || 0)
  const avail = Number(hostMem.value.available_bytes || 0)
  const rss = procMem.value.rss_available ? Math.min(used, Math.max(0, Number(procMem.value.rss_bytes || 0))) : 0
  const other = Math.max(0, used - rss)
  const list = []
  if (procMem.value.rss_available) {
    list.push({ key: 'proc', label: 'PlumeBot (RSS)', shortLabel: 'PLUMEBOT', value: rss, color: 'var(--gold)', displayVal: fmtBytes(rss) })
  }
  list.push(
    { key: 'other', label: '其他占用', shortLabel: 'OTHER', value: other, color: 'var(--pri)', displayVal: fmtBytes(other) },
    { key: 'avail', label: '可用', shortLabel: 'FREE', value: Math.max(0, Math.min(total, avail)), color: 'var(--ok)', displayVal: fmtBytes(avail) },
  )
  return list
})
const memCenterVal = computed(() => (hostMemAvailable.value ? `${memUsedPct.value.toFixed(1)}%` : '—'))
const memCenterSub = computed(() => (hostMemAvailable.value ? `${fmtBytes(hostMem.value.used_bytes)} / ${fmtBytes(hostMem.value.total_bytes)}` : ''))
const procMemPctText = computed(() => {
  if (!hostMemAvailable.value || !procMem.value.rss_available) return '—'
  return `${Number(procMem.value.host_percent || 0).toFixed(2)}%`
})

// 3. 程序内存结构
const procSegments = computed(() => {
  if (!metrics.value) return []
  const m = procMem.value
  const heapAlloc = Number(m.go_heap_alloc_bytes || 0)
  const heapInuse = Number(m.go_heap_inuse_bytes || 0)
  const heapIdle = Number(m.go_heap_idle_bytes || 0)
  const heapReleased = Number(m.go_heap_released_bytes || 0)
  const heapRetained = Math.max(0, heapInuse - heapAlloc) + Math.max(0, heapIdle - heapReleased)
  const stack = Number(m.go_stack_inuse_bytes || 0)
  const baseTotal = m.rss_available ? Number(m.rss_bytes || 0) : Number(m.go_sys_bytes || 0)
  const other = Math.max(0, baseTotal - heapAlloc - heapRetained - stack)
  return [
    { key: 'heap', label: 'Go 堆活跃', shortLabel: 'HEAP', value: heapAlloc, color: 'var(--gold)', displayVal: fmtBytes(heapAlloc) },
    { key: 'idle', label: 'Go 堆保留', shortLabel: 'RETAIN', value: heapRetained, color: 'var(--pri)', displayVal: fmtBytes(heapRetained) },
    { key: 'stack', label: '栈内存', shortLabel: 'STACK', value: stack, color: 'var(--pri-2)', displayVal: fmtBytes(stack) },
    { key: 'other', label: m.rss_available ? '其他 RSS' : '运行时 Sys', shortLabel: 'OTHER', value: other, color: '#5cc3f0', displayVal: fmtBytes(other) },
  ]
})
const procCenterVal = computed(() => {
  if (!metrics.value) return '—'
  return procMem.value.rss_available ? fmtBytes(procMem.value.rss_bytes) : fmtBytes(procMem.value.go_sys_bytes)
})
const procCenterSub = computed(() => (metrics.value ? `堆 ${fmtBytes(procMem.value.go_heap_alloc_bytes)}` : ''))
const procCenterLbl = computed(() => (procMem.value.rss_available ? '进程 RSS' : 'Go Sys'))

// 4. 外存存储
const activeDisk = computed(() => {
  if (!disks.value.length) return null
  if (selectedDiskId.value) {
    const found = disks.value.find(d => d.id === selectedDiskId.value)
    if (found) return found
  }
  const def = disks.value.find(d => d.id === storage.value.default_disk)
  return def || disks.value[0]
})

const diskSegments = computed(() => {
  const dk = activeDisk.value
  if (!dk) return []
  const usedPct = Number(dk.used_percent || 0)
  const color = usedPct >= 85 ? 'var(--rose)' : usedPct >= 70 ? 'var(--amber)' : 'var(--pri)'
  return [
    { key: 'used', label: '已用', shortLabel: 'USED', value: dk.used_bytes, color, displayVal: fmtBytes(dk.used_bytes) },
    { key: 'free', label: '可用', shortLabel: 'FREE', value: dk.free_bytes, color: 'var(--ok)', displayVal: fmtBytes(dk.free_bytes) },
  ]
})

const APP_COLOR_MAP = {
  database: 'var(--gold)',
  image_cache: 'var(--pri)',
  logs: '#5cc3f0',
  plugins: 'var(--ok)',
}
const APP_SHORT_MAP = {
  database: 'SQLITE',
  image_cache: 'CACHE',
  logs: 'LOGS',
  plugins: 'PLUGINS',
}

const appStorageSegments = computed(() => {
  return appItems.value.map((it) => ({
    key: it.key,
    label: it.label,
    shortLabel: APP_SHORT_MAP[it.key] || it.key.toUpperCase(),
    value: it.bytes,
    color: APP_COLOR_MAP[it.key] || 'var(--pri-2)',
    displayVal: fmtBytes(it.bytes),
  }))
})

const dbShareText = computed(() => {
  const total = Number(storage.value.app_total_bytes || 0)
  if (!total) return '0.0%'
  const db = appItems.value.find(it => it.key === 'database')
  return `${(((db?.bytes || 0) / total) * 100).toFixed(1)}%`
})

function stopTimer() {
  if (timer) {
    clearTimeout(timer)
    timer = null
  }
}

function abortInFlight() {
  if (activeController) {
    activeController.abort()
    activeController = null
  }
}

function scheduleNext() {
  stopTimer()
  if (unmounted || !isPollingActive.value) return
  timer = setTimeout(() => {
    fetchMetrics(false, true)
  }, intervalMs.value)
}

async function fetchMetrics(refreshStorage = false, quiet = true) {
  stopTimer()
  abortInFlight()
  const controller = new AbortController()
  activeController = controller
  if (!quiet) loading.value = true
  try {
    const query = refreshStorage ? '?refresh_storage=true' : ''
    const data = await api('/system/metrics' + query, { quiet, signal: controller.signal })
    if (unmounted || controller.signal.aborted) return
    metrics.value = data
    loadErr.value = ''
    if (!selectedDiskId.value && data?.storage?.default_disk) {
      selectedDiskId.value = data.storage.default_disk
    } else if (selectedDiskId.value && data?.storage?.disks?.length) {
      const stillExists = data.storage.disks.some(d => d.id === selectedDiskId.value)
      if (!stillExists) {
        selectedDiskId.value = data.storage.default_disk || data.storage.disks[0].id
      }
    }
    if (!quiet) {
      flash(refreshStorage ? '已重扫外存目录' : '已刷新监控数据', true)
    }
  } catch (e) {
    if (e?.name === 'AbortError' || unmounted) return
    loadErr.value = e.message || '获取监控数据失败'
    if (!quiet) flash(loadErr.value)
  } finally {
    if (!quiet) loading.value = false
    if (activeController === controller) {
      activeController = null
      scheduleNext()
    }
  }
}

function onVisibilityChange() {
  pageVisible.value = !document.hidden
  if (pageVisible.value) {
    if (intervalMs.value > 0) {
      fetchMetrics(false, true)
    }
  } else {
    stopTimer()
    abortInFlight()
  }
}

watch(intervalMs, () => {
  scheduleNext()
})

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  fetchMetrics(false, true)
})

onUnmounted(() => {
  unmounted = true
  document.removeEventListener('visibilitychange', onVisibilityChange)
  stopTimer()
  abortInFlight()
})
</script>
