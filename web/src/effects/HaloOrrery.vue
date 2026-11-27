<template>
  <div ref="wrapRef" class="orrery" :class="['v-' + variant, { ready, ascending }]" @pointerdown="onTap">
    <span class="orrery-fallback halo-sprite" aria-hidden="true"></span>
    <canvas ref="canvasRef" aria-hidden="true"></canvas>
  </div>
</template>

<script setup>
// 圣环机关：实时渲染 Blender 导出的 /static/3d/halo.glb（three.js 按需懒加载）。
// variant:
//   crest —— 完整机关（外环/断弧/双陀螺仪/棱晶核/羽冠），登录卡冠冕
//   halo  —— 仅外环与断弧，叠在主视觉天使头顶，让画里的光环“活”过来
//   mini  —— 顶栏小号，30fps
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { burst, useCelestial } from '../composables/useCelestial.js'

const props = defineProps({
  variant: { type: String, default: 'crest' },
})

const wrapRef = ref(null)
const canvasRef = ref(null)
const ready = ref(false)
const ascending = ref(false)
const { fx, isNight } = useCelestial()

let gltfPromise = null
let THREE = null
let renderer = null
let scene = null
let camera = null
let root = null
let parts = {}
let glowCore = null
let glowHalo = null
let dust = null
let pmrem = null
let raf = 0
let last = 0
let th = 0
let clock = 0
let boost = 0
let pulse = 0
let lift = 0
let visible = true
let io = null
let ro = null
let disposed = false
const tilt = { x: 0, y: 0, tx: 0, ty: 0 }

const CAM_Z = { crest: 6.7, halo: 5.0, mini: 6.7 }
const GAP = { crest: 0, halo: 16, mini: 33 }

// 模块级缓存，多实例共享一次下载
const shared = globalThis.__plumeHalo || (globalThis.__plumeHalo = {})

function glowTexture() {
  if (shared.glowTex) return shared.glowTex
  const c = document.createElement('canvas')
  c.width = c.height = 128
  const g = c.getContext('2d')
  const gr = g.createRadialGradient(64, 64, 0, 64, 64, 64)
  gr.addColorStop(0, 'rgba(255,255,255,1)')
  gr.addColorStop(0.18, 'rgba(255,240,210,.75)')
  gr.addColorStop(0.45, 'rgba(255,214,150,.22)')
  gr.addColorStop(1, 'rgba(255,214,150,0)')
  g.fillStyle = gr
  g.fillRect(0, 0, 128, 128)
  shared.glowTex = new THREE.CanvasTexture(c)
  shared.glowTex.colorSpace = THREE.SRGBColorSpace
  return shared.glowTex
}

function upgradeMaterials(scn) {
  const M = {
    Crystal: new THREE.MeshPhysicalMaterial({
      color: 0xf4f0ff, roughness: 0.06, metalness: 0.1, clearcoat: 1, clearcoatRoughness: 0.05,
      iridescence: 1, iridescenceIOR: 1.7, iridescenceThicknessRange: [180, 620],
      emissive: 0xffd9a0, emissiveIntensity: 0.22, flatShading: true,
    }),
    Pearl: new THREE.MeshPhysicalMaterial({
      color: 0xf6f2ee, roughness: 0.32, metalness: 0, sheen: 1, sheenColor: 0xffe7c4, sheenRoughness: 0.4,
      clearcoat: 0.7, iridescence: 0.35, side: THREE.DoubleSide,
    }),
    CoreGlow: new THREE.MeshBasicMaterial({ color: 0xfff1d0 }),
  }
  scn.traverse((o) => {
    if (!o.isMesh) return
    const name = o.material && o.material.name
    if (M[name]) {
      o.material = M[name]
    } else if (name === 'Gold') {
      o.material.envMapIntensity = 1.25
      o.material.roughness = 0.18
    } else if (name === 'GoldLight') {
      o.material.envMapIntensity = 1.4
      o.material.emissiveIntensity = 1.4
    }
  })
  shared.goldLight = M
}

async function loadKit() {
  const [three, { GLTFLoader }, { RoomEnvironment }] = await Promise.all([
    import('three'),
    import('three/examples/jsm/loaders/GLTFLoader.js'),
    import('three/examples/jsm/environments/RoomEnvironment.js'),
  ])
  THREE = three
  if (!shared.gltf) {
    shared.gltf = new GLTFLoader().loadAsync('/static/3d/halo.glb').then((g) => {
      upgradeMaterials(g.scene)
      return g
    })
  }
  return { gltf: await shared.gltf, RoomEnvironment }
}

function makeDust(count, rMin, rMax) {
  const pos = new Float32Array(count * 3)
  for (let i = 0; i < count; i++) {
    const a = Math.random() * Math.PI * 2
    const r = rMin + Math.pow(Math.random(), 0.7) * (rMax - rMin)
    pos[i * 3] = Math.cos(a) * r
    pos[i * 3 + 1] = Math.sin(a) * r
    pos[i * 3 + 2] = (Math.random() - 0.5) * 0.5
  }
  const geo = new THREE.BufferGeometry()
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3))
  const mat = new THREE.PointsMaterial({
    size: 0.06, map: glowTexture(), color: 0xffd78a, transparent: true, opacity: 0.85,
    depthWrite: false, blending: THREE.AdditiveBlending, sizeAttenuation: true,
  })
  return new THREE.Points(geo, mat)
}

function makeGlow(scale, opacity, color = 0xffe2a8) {
  const s = new THREE.Sprite(new THREE.SpriteMaterial({
    map: glowTexture(), color, transparent: true, opacity, depthWrite: false, blending: THREE.AdditiveBlending,
  }))
  s.scale.setScalar(scale)
  return s
}

async function boot() {
  let kit
  try {
    kit = await loadKit()
  } catch (e) {
    console.warn('[orrery] load failed', e)
    return
  }
  if (disposed) return
  const cv = canvasRef.value
  try {
    renderer = new THREE.WebGLRenderer({ canvas: cv, alpha: true, antialias: true, powerPreference: 'low-power', premultipliedAlpha: true })
  } catch {
    return
  }
  renderer.setClearColor(0x000000, 0)
  renderer.outputColorSpace = THREE.SRGBColorSpace
  renderer.toneMapping = THREE.ACESFilmicToneMapping
  renderer.toneMappingExposure = 1.05
  scene = new THREE.Scene()
  pmrem = new THREE.PMREMGenerator(renderer)
  scene.environment = pmrem.fromScene(new kit.RoomEnvironment(), 0.04).texture
  camera = new THREE.PerspectiveCamera(30, 1, 0.1, 50)
  camera.position.set(0, 0, CAM_Z[props.variant] || 6.7)

  const key = new THREE.DirectionalLight(0xfff0d8, 2.2)
  key.position.set(-3, 4, 5)
  const rim = new THREE.DirectionalLight(0xc8ccff, 1.6)
  rim.position.set(3, -2, -4)
  scene.add(key, rim, new THREE.AmbientLight(0xffffff, 0.35))

  root = new THREE.Group()
  const model = kit.gltf.scene.clone(true)
  root.add(model)
  for (const n of ['Halo_Outer', 'Halo_Arcs', 'Halo_Gimbal1', 'Halo_Gimbal2', 'Halo_Core', 'Halo_CoreGlow', 'Halo_Feathers']) {
    parts[n] = model.getObjectByName(n)
  }
  if (props.variant === 'halo') {
    for (const n of ['Halo_Gimbal1', 'Halo_Gimbal2', 'Halo_Core', 'Halo_CoreGlow', 'Halo_Feathers']) {
      if (parts[n]) parts[n].visible = false
    }
    dust = makeDust(140, 0.95, 1.35)
    root.add(dust)
  } else {
    glowCore = makeGlow(1.4, 0.9)
    glowHalo = makeGlow(4.6, 0.28, 0xffe9c4)
    glowHalo.position.z = -0.4
    dust = makeDust(props.variant === 'mini' ? 120 : 260, 0.6, 1.75)
    root.add(glowHalo, glowCore, dust)
  }
  scene.add(root)

  resize()
  ro = new ResizeObserver(resize)
  ro.observe(wrapRef.value)
  io = new IntersectionObserver((es) => {
    visible = es[0].isIntersecting
    visible ? start() : stop()
  })
  io.observe(wrapRef.value)
  ready.value = true
  start()
  if (fx.value === 'off') render(0.016)
}

function resize() {
  if (!renderer || !wrapRef.value) return
  const r = wrapRef.value.getBoundingClientRect()
  const w = Math.max(2, Math.round(r.width))
  const h = Math.max(2, Math.round(r.height))
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, props.variant === 'mini' ? 1.5 : 2))
  renderer.setSize(w, h, false)
  camera.aspect = w / h
  camera.updateProjectionMatrix()
  if (!raf) render(0)
}

const _qa = { q: null, q2: null }
function render(dt) {
  if (!renderer) return
  const X = _qa.X || (_qa.X = new THREE.Vector3(1, 0, 0))
  const Y = _qa.Y || (_qa.Y = new THREE.Vector3(0, 1, 0))
  const qa = _qa.q || (_qa.q = new THREE.Quaternion())
  const qb = _qa.q2 || (_qa.q2 = new THREE.Quaternion())
  clock += dt
  boost *= Math.exp(-dt * 1.4)
  pulse *= Math.exp(-dt * 3)
  th += dt * (0.55 + boost)

  const P = parts
  if (P.Halo_Outer) P.Halo_Outer.rotation.z = th * 0.12
  if (P.Halo_Arcs) P.Halo_Arcs.rotation.z = -th * 0.36
  if (P.Halo_Gimbal1) {
    qa.setFromAxisAngle(Y, th * 0.9)
    qb.setFromAxisAngle(X, 1.12)
    P.Halo_Gimbal1.quaternion.copy(qa).multiply(qb)
  }
  if (P.Halo_Gimbal2) {
    qa.setFromAxisAngle(X, th * 0.7 + 0.6)
    qb.setFromAxisAngle(Y, 0.42)
    P.Halo_Gimbal2.quaternion.copy(qa).multiply(qb)
  }
  if (P.Halo_Core) {
    P.Halo_Core.rotation.y = th * 0.6
    P.Halo_Core.position.y = Math.sin(clock * 1.3) * 0.035
  }
  if (P.Halo_Feathers) {
    P.Halo_Feathers.rotation.z = Math.sin(clock * 0.45) * 0.035
    const s = 1 + Math.sin(clock * 0.9) * 0.012 + pulse * 0.08
    P.Halo_Feathers.scale.setScalar(s)
  }
  if (dust) dust.rotation.z += dt * (0.06 + boost * 0.2)
  const nightBoost = isNight.value ? 1.25 : 1
  if (glowCore) {
    glowCore.scale.setScalar((1.25 + Math.sin(clock * 2.2) * 0.1 + pulse * 0.9 + lift * 1.5) * nightBoost)
    glowCore.material.opacity = Math.min(1, 0.85 + lift)
  }
  if (glowHalo) glowHalo.material.opacity = (0.22 + pulse * 0.3 + lift * 0.5) * nightBoost

  tilt.x += (tilt.tx - tilt.x) * (1 - Math.exp(-dt * 4))
  tilt.y += (tilt.ty - tilt.y) * (1 - Math.exp(-dt * 4))
  root.rotation.x = tilt.y * 0.38
  root.rotation.y = tilt.x * 0.5
  root.position.y = Math.sin(clock * 0.8) * 0.05
  root.scale.setScalar(1 + pulse * 0.06 + lift * 0.45)
  renderer.render(scene, camera)
}

function frame(t) {
  raf = requestAnimationFrame(frame)
  const gap = fx.value === 'soft' ? Math.max(33, GAP[props.variant] || 0) : (GAP[props.variant] || 0)
  if (t - last < gap) return
  const dt = Math.min(0.05, (t - last) / 1000)
  last = t
  render(dt)
}

function start() {
  if (raf || !renderer || !visible || document.hidden || fx.value === 'off') return
  last = performance.now()
  raf = requestAnimationFrame(frame)
}

function stop() {
  if (raf) cancelAnimationFrame(raf)
  raf = 0
}

function onMove(e) {
  const el = wrapRef.value
  if (!el) return
  const r = el.getBoundingClientRect()
  const cx = r.left + r.width / 2
  const cy = r.top + r.height / 2
  const span = Math.max(window.innerWidth, window.innerHeight) * 0.5
  tilt.tx = Math.max(-1, Math.min(1, (e.clientX - cx) / span))
  tilt.ty = Math.max(-1, Math.min(1, (e.clientY - cy) / span))
}

function onTap(e) {
  boost = Math.min(9, boost + 4)
  pulse = 1
  burst(e.clientX, e.clientY, 8)
}

function onVis() { document.hidden ? stop() : start() }

// 登录时的“升天”：机关急速旋转、放大、光核爆亮
function ascend() {
  ascending.value = true
  boost = 14
  const t0 = performance.now()
  return new Promise((resolve) => {
    const tick = (t) => {
      const k = Math.min(1, (t - t0) / 1100)
      lift = k * k
      if (k < 1 && !disposed) requestAnimationFrame(tick)
      else resolve()
    }
    requestAnimationFrame(tick)
  })
}
defineExpose({ ascend })

onMounted(() => {
  boot()
  window.addEventListener('pointermove', onMove, { passive: true })
  document.addEventListener('visibilitychange', onVis)
})

watch(fx, (v) => {
  stop()
  if (v === 'off') render(0.016)
  else start()
})

onUnmounted(() => {
  disposed = true
  stop()
  window.removeEventListener('pointermove', onMove)
  document.removeEventListener('visibilitychange', onVis)
  if (ro) ro.disconnect()
  if (io) io.disconnect()
  if (dust) { dust.geometry.dispose(); dust.material.dispose() }
  if (pmrem) pmrem.dispose()
  if (scene && scene.environment) scene.environment.dispose()
  if (renderer) {
    renderer.dispose()
    renderer.forceContextLoss()
  }
})
</script>
