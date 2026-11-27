# PlumeBot · Seraph scene generator (Blender 5.x, Cycles)
# usage: blender -b --factory-startup -P seraph.py -- <outdir> <preview|final> <hero|avatar>
# 线上 static/seraph*.webp 导出：post.py -- <outdir>/{hero,avatar}_final.exr <prefix> "Khronos PBR Neutral|-0.75|3|0.4" webp:88(头像 90)
# 修改插画后请把 index.html 里的 ?v= 版本号加一（/static 下发 7 天缓存）。
import bpy, bmesh, math, random, sys, os, time
import numpy as np
from mathutils import Vector as V, Matrix

T0 = time.time()
argv = sys.argv[sys.argv.index('--') + 1:] if '--' in sys.argv else []
OUT = argv[0] if argv else '.'
MODE = argv[1] if len(argv) > 1 else 'preview'
SHOT = argv[2] if len(argv) > 2 else 'hero'
PREV = MODE == 'preview'
rng = random.Random(11)
rad = math.radians

for o in list(bpy.data.objects):
    bpy.data.objects.remove(o, do_unlink=True)
scene = bpy.context.scene
COL = scene.collection


def link(ob):
    COL.objects.link(ob)
    return ob


def mesh_obj(name, bm, mat=None, smooth=True, parent=None, recalc=True):
    if recalc:
        bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    me = bpy.data.meshes.new(name)
    bm.to_mesh(me)
    bm.free()
    if smooth:
        me.polygons.foreach_set('use_smooth', [True] * len(me.polygons))
    if mat:
        me.materials.append(mat)
    ob = link(bpy.data.objects.new(name, me))
    if parent:
        ob.parent = parent
    return ob


def empty(name, loc=(0, 0, 0), rot=(0, 0, 0), scale=(1, 1, 1), parent=None):
    ob = link(bpy.data.objects.new(name, None))
    ob.location = loc
    ob.rotation_euler = rot
    ob.scale = scale
    if parent:
        ob.parent = parent
    return ob


# ───────────────────────── materials ─────────────────────────
def new_mat(name):
    m = bpy.data.materials.new(name)
    try:
        m.use_nodes = True
    except Exception:
        pass
    nt = m.node_tree
    nt.nodes.clear()
    out = nt.nodes.new('ShaderNodeOutputMaterial')
    return m, nt, out


def setin(node, **kw):
    for k, v in kw.items():
        node.inputs[k.replace('_', ' ')].default_value = v
    return node


def principled(nt, **kw):
    return setin(nt.nodes.new('ShaderNodeBsdfPrincipled'), **kw)


class G:
    """tiny node-graph helper"""

    def __init__(self, nt):
        self.nt = nt

    def n(self, t, **kw):
        node = self.nt.nodes.new(t)
        for k, v in kw.items():
            setattr(node, k, v)
        return node

    def L(self, a, b):
        self.nt.links.new(a, b)

    def math(self, op, a, b=None, clamp=False):
        nd = self.n('ShaderNodeMath', operation=op, use_clamp=clamp)
        for i, x in enumerate((a, b)):
            if x is None:
                continue
            if isinstance(x, (int, float)):
                nd.inputs[i].default_value = x
            else:
                self.L(x, nd.inputs[i])
        return nd.outputs[0]

    def mrange(self, x, f0, f1, t0, t1, smooth=False):
        nd = self.n('ShaderNodeMapRange', clamp=True)
        if smooth:
            nd.interpolation_type = 'SMOOTHSTEP'
        self.L(x, nd.inputs[0])
        nd.inputs[1].default_value = f0
        nd.inputs[2].default_value = f1
        nd.inputs[3].default_value = t0
        nd.inputs[4].default_value = t1
        return nd.outputs[0]

    def mix_shader(self, fac, a, b):
        nd = self.n('ShaderNodeMixShader')
        if isinstance(fac, (int, float)):
            nd.inputs[0].default_value = fac
        else:
            self.L(fac, nd.inputs[0])
        self.L(a, nd.inputs[1])
        self.L(b, nd.inputs[2])
        return nd.outputs[0]

    def mix_rgb(self, fac, a, b):
        nd = self.n('ShaderNodeMix', data_type='RGBA')
        self.L(fac, nd.inputs['Factor']) if not isinstance(fac, (int, float)) else None
        for sock, val in ((nd.inputs[6], a), (nd.inputs[7], b)):
            if isinstance(val, tuple):
                sock.default_value = val
            else:
                self.L(val, sock)
        return nd.outputs[2]


def mat_simple(name, color, metallic=0.0, rough=0.3, coat=0.0, emit=None, estr=0.0, sss=0.0, sheen=0.0):
    m, nt, out = new_mat(name)
    p = principled(nt, Base_Color=(*color, 1), Metallic=metallic, Roughness=rough)
    p.inputs['Coat Weight'].default_value = coat
    p.inputs['Coat Roughness'].default_value = 0.04
    if sss:
        p.inputs['Subsurface Weight'].default_value = sss
        p.inputs['Subsurface Scale'].default_value = 0.02
    if sheen:
        p.inputs['Sheen Weight'].default_value = sheen
    if emit:
        p.inputs['Emission Color'].default_value = (*emit, 1)
        p.inputs['Emission Strength'].default_value = estr
    nt.links.new(p.outputs[0], out.inputs['Surface'])
    return m


def mat_emit(name, color, strength):
    m, nt, out = new_mat(name)
    e = nt.nodes.new('ShaderNodeEmission')
    e.inputs['Color'].default_value = (*color, 1)
    e.inputs['Strength'].default_value = strength
    nt.links.new(e.outputs[0], out.inputs['Surface'])
    return m


def mat_feather():
    m, nt, out = new_mat('Feather')
    g = G(nt)
    tc = g.n('ShaderNodeTexCoord')
    sep = g.n('ShaderNodeSeparateXYZ')
    g.L(tc.outputs['UV'], sep.inputs[0])
    u, v = sep.outputs[0], sep.outputs[1]
    edge = g.math('MULTIPLY', g.math('ABSOLUTE', g.math('SUBTRACT', u, 0.5)), 2.0)
    nz = g.n('ShaderNodeTexNoise')
    nz.inputs['Scale'].default_value = 38.0
    nz.inputs['Detail'].default_value = 4.0
    g.L(tc.outputs['UV'], nz.inputs['Vector'])
    fray = g.math('ADD', edge, g.math('MULTIPLY', g.math('SUBTRACT', nz.outputs['Fac'], 0.5), 0.35))
    alpha = g.mrange(fray, 0.80, 0.99, 1.0, 0.0, smooth=True)
    # barbs: fine diagonal striations
    barb = g.math('SINE', g.math('ADD', g.math('MULTIPLY', v, 260.0), g.math('MULTIPLY', edge, 70.0)))
    barbv = g.mrange(barb, -1, 1, 0.90, 1.0)
    # base→tip tint (cool lavender at base → warm white)
    tint = g.mix_rgb(g.mrange(v, 0.0, 0.55, 0.0, 1.0, smooth=True), (0.80, 0.83, 0.97, 1), (0.97, 0.96, 0.95, 1))
    col = g.n('ShaderNodeMix', data_type='RGBA', blend_type='MULTIPLY')
    col.inputs['Factor'].default_value = 1.0
    g.L(tint, col.inputs[6])
    bv = g.n('ShaderNodeCombineColor')
    for i in range(3):
        g.L(barbv, bv.inputs[i])
    g.L(bv.outputs[0], col.inputs[7])
    white = principled(nt, Roughness=0.5)
    white.inputs['Sheen Weight'].default_value = 0.6
    white.inputs['Sheen Roughness'].default_value = 0.35
    g.L(col.outputs[2], white.inputs['Base Color'])
    tr = g.n('ShaderNodeBsdfTranslucent')
    tr.inputs['Color'].default_value = (1.0, 0.90, 0.74, 1)
    wmix = g.mix_shader(0.32, white.outputs[0], tr.outputs[0])
    gold = principled(nt, Base_Color=(1.0, 0.74, 0.36, 1), Metallic=1.0, Roughness=0.24)
    attr = g.n('ShaderNodeAttribute', attribute_type='OBJECT', attribute_name='gold')
    tip = g.mrange(v, 0.78, 0.97, 0.0, 1.0, smooth=True)
    rach = g.math('MULTIPLY', g.mrange(g.math('ABSOLUTE', g.math('SUBTRACT', u, 0.5)), 0.0, 0.03, 1.0, 0.0, smooth=True), 0.65)
    rach = g.math('MULTIPLY', rach, g.mrange(v, 0.85, 0.97, 1.0, 0.0))
    goldf = g.math('MAXIMUM', g.math('MULTIPLY', tip, attr.outputs['Fac']), g.math('MULTIPLY', rach, g.math('ADD', attr.outputs['Fac'], 0.35)))
    gmix = g.mix_shader(goldf, wmix, gold.outputs[0])
    tp = g.n('ShaderNodeBsdfTransparent')
    fin = g.mix_shader(alpha, tp.outputs[0], gmix)
    g.L(fin, out.inputs['Surface'])
    return m


def mat_clouds():
    m, nt, out = new_mat('Clouds')
    g = G(nt)
    geo = g.n('ShaderNodeNewGeometry')
    sep = g.n('ShaderNodeSeparateXYZ')
    g.L(geo.outputs['Position'], sep.inputs[0])
    big = g.n('ShaderNodeTexNoise')
    setin(big, Scale=0.09, Detail=3.0, Roughness=0.5)
    g.L(geo.outputs['Position'], big.inputs['Vector'])
    zz = g.math('ADD', sep.outputs[2], g.math('MULTIPLY', g.math('SUBTRACT', big.outputs['Fac'], 0.5), 1.6))
    shape = g.mrange(zz, -0.7, 0.85, 1.0, 0.0, smooth=True)
    fine = g.n('ShaderNodeTexNoise')
    setin(fine, Scale=0.38, Detail=10.0, Roughness=0.6)
    g.L(geo.outputs['Position'], fine.inputs['Vector'])
    val = g.math('ADD', fine.outputs['Fac'], g.math('SUBTRACT', g.math('MULTIPLY', shape, 0.55), 0.55))
    dens = g.math('MULTIPLY', g.mrange(val, 0.05, 0.17, 0.0, 1.0, smooth=True), 10.0)
    pv = g.n('ShaderNodeVolumePrincipled')
    pv.inputs['Color'].default_value = (1.0, 0.985, 0.97, 1)
    pv.inputs['Anisotropy'].default_value = 0.35
    g.L(dens, pv.inputs['Density'])
    g.L(pv.outputs[0], out.inputs['Volume'])
    return m


def mat_atmos(d):
    m, nt, out = new_mat('Atmos')
    pv = nt.nodes.new('ShaderNodeVolumePrincipled')
    pv.inputs['Color'].default_value = (1, 0.93, 0.84, 1)
    pv.inputs['Density'].default_value = d
    pv.inputs['Anisotropy'].default_value = 0.72
    nt.links.new(pv.outputs[0], out.inputs['Volume'])
    return m


M = {
    'porc': mat_simple('Porcelain', (0.90, 0.905, 0.93), rough=0.32, coat=1.0, sss=0.12, sheen=0.2),
    'gold': mat_simple('Gold', (1.0, 0.76, 0.40), metallic=1.0, rough=0.2),
    'goldglow': mat_simple('GoldGlow', (1.0, 0.78, 0.45), metallic=1.0, rough=0.25, emit=(1.0, 0.80, 0.50), estr=2.5),
    'visor': mat_simple('Visor', (0.012, 0.016, 0.04), rough=0.06, coat=1.0),
    'eye': mat_emit('EyeLight', (0.70, 0.88, 1.0), 9.0),
    'gem': mat_emit('Gem', (1.0, 0.86, 0.62), 35.0),
    'ringglow': mat_emit('RingGlow', (1.0, 0.86, 0.6), 6.0),
    'sun': mat_emit('Sun', (1.0, 0.93, 0.80), 30.0),
    'feather': mat_feather(),
    'haloglow': mat_simple('HaloGlow', (1.0, 0.78, 0.45), metallic=1.0, rough=0.25, emit=(1.0, 0.82, 0.52), estr=5.0),
    'cloth': mat_simple('Cloth', (0.93, 0.925, 0.94), rough=0.5, sss=0.06, sheen=1.0),
    'orb': mat_emit('Orb', (1.0, 0.88, 0.66), 45.0),
    'goldfeather': mat_simple('GoldFeather', (1.0, 0.77, 0.42), metallic=1.0, rough=0.22, emit=(1.0, 0.8, 0.5), estr=1.2),
}


# ───────────────────────── geometry helpers ─────────────────────────
def ellipsoid(name, center, radii, mat, rot=(0, 0, 0), deform=None, seg=64, ring=32, parent=None):
    bm = bmesh.new()
    bmesh.ops.create_uvsphere(bm, u_segments=seg, v_segments=ring, radius=1.0)
    for vt in bm.verts:
        x, y, z = vt.co
        if deform:
            x, y, z = deform(x, y, z)
        vt.co = V((x * radii[0], y * radii[1], z * radii[2]))
    ob = mesh_obj(name, bm, mat, parent=parent)
    ob.location = center
    ob.rotation_euler = rot
    return ob


def capsule(name, a, b, r, mat, parent=None):
    a, b = V(a), V(b)
    d = b - a
    ob = ellipsoid(name, (a + b) / 2, (r, r, d.length / 2 + r * 0.4), mat, parent=parent, seg=32, ring=16)
    ob.rotation_euler = d.to_track_quat('Z', 'Y').to_euler()
    return ob


def ring(name, R, r, mat, a0=0.0, a1=2 * math.pi, seg=160, rseg=10, parent=None, loc=(0, 0, 0), rot=(0, 0, 0)):
    closed = abs(a1 - a0 - 2 * math.pi) < 1e-6
    bm = bmesh.new()
    rows = []
    n = seg if closed else seg + 1
    for i in range(n):
        a = a0 + (a1 - a0) * i / seg
        ca, sa = math.cos(a), math.sin(a)
        row = []
        for j in range(rseg):
            b = 2 * math.pi * j / rseg
            rr = R + r * math.cos(b)
            row.append(bm.verts.new((rr * ca, rr * sa, r * math.sin(b))))
        rows.append(row)
    for i in range(len(rows) - (0 if closed else 1)):
        A, B = rows[i], rows[(i + 1) % len(rows)]
        for j in range(rseg):
            bm.faces.new((A[j], B[j], B[(j + 1) % rseg], A[(j + 1) % rseg]))
    if not closed:
        bm.faces.new(rows[0][::-1])
        bm.faces.new(rows[-1])
    ob = mesh_obj(name, bm, mat, parent=parent)
    ob.location = loc
    ob.rotation_euler = rot
    return ob


def tube(name, pts, radius, mat, radii=None, parent=None):
    cu = bpy.data.curves.new(name, 'CURVE')
    cu.dimensions = '3D'
    cu.bevel_depth = radius
    cu.bevel_resolution = 6
    cu.use_fill_caps = True
    cu.resolution_u = 24
    sp = cu.splines.new('BEZIER')
    sp.bezier_points.add(len(pts) - 1)
    for i, p in enumerate(pts):
        bp = sp.bezier_points[i]
        bp.co = p
        bp.handle_left_type = bp.handle_right_type = 'AUTO'
        if radii:
            bp.radius = radii[i]
    cu.materials.append(mat)
    ob = link(bpy.data.objects.new(name, cu))
    if parent:
        ob.parent = parent
    return ob


def feather_mesh(name, width=0.17, asym=0.3, curl=0.10, cup=0.25, segs=18, cols=8, roundtip=0.55):
    bm = bmesh.new()
    uvl = bm.loops.layers.uv.new('UVMap')
    rows = []
    for i in range(segs + 1):
        t = i / segs
        base = 1 - (1 - min(1.0, t / 0.2)) ** 2
        tip = max(0.0, 1 - t ** 2.4) ** roundtip
        w = max(width * base * tip, 0.002)
        lw, rw = w * (1 + asym * 0.5), w * (1 - asym)
        row = []
        for j in range(cols + 1):
            s = j / cols * 2 - 1
            x = s * lw if s < 0 else s * rw
            z = curl * t * t + cup * w * s * s
            row.append((bm.verts.new((x, t, z)), (j / cols, t)))
        rows.append(row)
    for i in range(segs):
        for j in range(cols):
            q = [rows[i][j], rows[i][j + 1], rows[i + 1][j + 1], rows[i + 1][j]]
            f = bm.faces.new([e[0] for e in q])
            for lp, e in zip(f.loops, q):
                lp[uvl].uv = e[1]
    me = bpy.data.meshes.new(name)
    bm.to_mesh(me)
    bm.free()
    me.polygons.foreach_set('use_smooth', [True] * len(me.polygons))
    me.materials.append(M['feather'])
    return me


FM = {
    'prim': feather_mesh('F_prim', width=0.15, asym=0.45, curl=0.12),
    'sec': feather_mesh('F_sec', width=0.17, asym=0.2, curl=0.08, roundtip=0.7),
    'cov': feather_mesh('F_cov', width=0.20, asym=0.05, curl=0.05, roundtip=0.9),
}
NF = [0]


def feather_obj(mesh, parent, M4, gold):
    NF[0] += 1
    ob = link(bpy.data.objects.new('F%d' % NF[0], mesh))
    ob.parent = parent
    ob.matrix_basis = M4
    ob['gold'] = gold
    return ob


def place_feather(mesh, parent, pos, ang, ln, wd, depth, twist, gold, tilt=0.0):
    a = rad(ang)
    d = V((math.sin(a), 0, -math.cos(a)))
    wx = V((math.cos(a), 0, math.sin(a)))
    n = V((0, 1, 0))
    R = Matrix((wx, d, n)).transposed()
    R = R @ Matrix.Rotation(rad(twist), 3, 'Y') @ Matrix.Rotation(rad(tilt), 3, 'X')
    M4 = Matrix.Translation(pos + V((0, depth, 0))) @ R.to_4x4() @ Matrix.Diagonal((wd, ln, ln * 0.6, 1))
    return feather_obj(mesh, parent, M4, gold)


def orient_feather(mesh, parent, pos, d, side_hint, ln, wd, gold, twist=0.0):
    d = V(d).normalized()
    n = d.cross(V(side_hint)).normalized()
    wx = d.cross(n).normalized() * -1
    R = Matrix((wx, d, n)).transposed() @ Matrix.Rotation(rad(twist), 3, 'Y')
    M4 = Matrix.Translation(V(pos)) @ R.to_4x4() @ Matrix.Diagonal((wd, ln, ln * 0.6, 1))
    return feather_obj(mesh, parent, M4, gold)


# ───────────────────────── wing ─────────────────────────
def build_wing(parent, tag, primary_gold=1.0):
    pts = [V((0, 0, 0)), V((0.75, 0, 0.5)), V((1.5, 0, 0.72)), V((2.05, 0, 0.62))]
    sl = [(pts[i + 1] - pts[i]).length for i in range(3)]
    L = sum(sl)

    def at(u):
        d = u * L
        for i in range(3):
            if d <= sl[i] or i == 2:
                return pts[i].lerp(pts[i + 1], min(1.0, d / sl[i]))
            d -= sl[i]

    uW = (sl[0] + sl[1]) / L

    def ang(u):
        return -8 + 40 * (u / uW) if u < uW else 32 + 60 * ((u - uW) / (1 - uW))

    n = 18
    for k in range(n):
        u = 0.03 + (uW - 0.03) * k / (n - 1)
        ln = 0.82 + 0.45 * math.sin(min(1, k / (n - 1) * 1.25) * math.pi / 2)
        place_feather(FM['sec'], parent, at(u), ang(u) + rng.uniform(-2, 2), ln * rng.uniform(.96, 1.04), 1.0,
                      0.004 * k, 12, 0.45 * primary_gold, tilt=rng.uniform(-3, 3))
    prof = [1.35, 1.45, 1.56, 1.66, 1.75, 1.82, 1.86, 1.85, 1.78, 1.64, 1.45]
    for k, ln in enumerate(prof):
        u = uW + (1 - uW) * k / (len(prof) - 1)
        place_feather(FM['prim'], parent, at(u), 32 + 60 * k / (len(prof) - 1) + rng.uniform(-1.5, 1.5), ln, 1.0,
                      0.075 + 0.004 * k, 14, primary_gold, tilt=rng.uniform(-4, 4))
    for (cnt, ln, depth, da, gold) in [(26, 0.52, -0.03, 0, 0.3), (32, 0.32, -0.055, -4, 0.12),
                                       (40, 0.18, -0.075, -8, 0.05), (46, 0.10, -0.09, -12, 0.0)]:
        for k in range(cnt):
            u = 0.02 + 0.98 * k / (cnt - 1)
            lk = ln * (0.85 + 0.3 * u) * rng.uniform(.92, 1.08)
            wd = max(0.35, min(1.0, lk * 1.8))
            place_feather(FM['cov'], parent, at(u), ang(u) + da + rng.uniform(-3, 3), lk, wd, depth + 0.002 * k, 10,
                          gold * primary_gold, tilt=rng.uniform(-5, 5))
    # 机械翼骨：瓷白外壳 + 金色嵌线 + 关节
    if False:
      tube(tag + '_frame', [p + V((0, -0.10, 0.02)) for p in pts], 0.028, M['porc'], radii=[1.0, 0.8, 0.62, 0.3],
         parent=parent)
      tube(tag + '_inlay', [p + V((0, -0.126, 0.03)) for p in pts], 0.0055, M['goldglow'], radii=[1, 1, 0.9, 0.5],
         parent=parent)
      ellipsoid(tag + '_root', V((0, -0.10, 0.02)), (0.04, 0.04, 0.04), M['porc'], parent=parent, seg=32, ring=16)


# ───────────────────────── figure ─────────────────────────
# 造型：兜帽披风的炽天使机体——瓷白兜帽 / 闭目面甲 / 钟形披风 / 褶皱长袍 / 胸前悬浮的灵羽之光
FIG = empty('Seraph', loc=(0, 0, -0.10), rot=(0, 0, rad(14)))


def catmull(prof, steps=6):
    pts = [V((r, z, 0)) for r, z in prof]
    pts = [pts[0]] + pts + [pts[-1]]
    out = []
    for i in range(1, len(pts) - 2):
        p0, p1, p2, p3 = pts[i - 1], pts[i], pts[i + 1], pts[i + 2]
        for s in range(steps):
            t = s / steps
            q = 0.5 * ((2 * p1) + (-p0 + p2) * t + (2 * p0 - 5 * p1 + 4 * p2 - p3) * t * t + (-p0 + 3 * p1 - 3 * p2 + p3) * t ** 3)
            out.append((q.x, q.y))
    out.append(prof[-1])
    return out


def lathe(name, prof, mat, segs=160, folds=0, famp=0.0, yscale=0.8, parent=None, phase=0.0):
    prof = catmull(prof)
    bm = bmesh.new()
    rows = []
    n = len(prof)
    for i, (r, z) in enumerate(prof):
        t = i / (n - 1)
        row = []
        for j in range(segs):
            th = 2 * math.pi * j / segs
            rr = r * (1 + famp * t * t * math.sin(th * folds + phase + 0.9 * math.sin(th * 3 + phase)))
            row.append(bm.verts.new((rr * math.sin(th), -rr * math.cos(th) * yscale, z)))
        rows.append(row)
    for i in range(n - 1):
        for j in range(segs):
            bm.faces.new((rows[i][j], rows[i][(j + 1) % segs], rows[i + 1][(j + 1) % segs], rows[i + 1][j]))
    hem = [vt.co.copy() for vt in rows[-1]]
    ob = mesh_obj(name, bm, mat, parent=parent)
    return ob, hem


def loop_tube(name, pts, radius, mat, parent=None, step=4):
    cu = bpy.data.curves.new(name, 'CURVE')
    cu.dimensions = '3D'
    cu.bevel_depth = radius
    cu.bevel_resolution = 4
    sp = cu.splines.new('POLY')
    sel = pts[::step]
    sp.points.add(len(sel) - 1)
    for i, p in enumerate(sel):
        sp.points[i].co = (p.x, p.y, p.z, 1)
    sp.use_cyclic_u = True
    cu.materials.append(mat)
    ob = link(bpy.data.objects.new(name, cu))
    ob.parent = parent
    return ob


def head_def(x, y, z):
    if y > 0:
        y *= 1.18
    if z < 0:
        k = (-z) ** 1.5
        x *= 1 - 0.34 * k
        y *= 1 - 0.10 * k
    if y < 0:
        f = -y
        y -= 0.07 * math.exp(-(x / 0.16) ** 2) * math.exp(-((z + 0.05) / 0.32) ** 2) * f
        y += 0.05 * math.exp(-((abs(x) - 0.38) / 0.16) ** 2) * math.exp(-((z - 0.12) / 0.12) ** 2) * f
    return x, y, z


HC = V((0, 0, 1.86))
HR = (0.094, 0.108, 0.126)
ellipsoid('Head', HC, HR, M['porc'], deform=head_def, parent=FIG, seg=96, ring=64)


def head_pt(ux, uz, push=1.0):
    uy = -math.sqrt(max(0.0, 1 - ux * ux - uz * uz))
    x, y, z = head_def(ux, uy, uz)
    return HC + V((x * HR[0] * push, y * HR[1] * push, z * HR[2] * push))


for sx in (1, -1):
    p = head_pt(sx * 0.40, 0.08, 1.0) + V((0, -0.002, 0))
    ring('Eye', 0.025, 0.0022, M['eye'], a0=rad(205), a1=rad(335), seg=32, rseg=8,
         loc=p, rot=(rad(90), 0, sx * rad(24)), parent=FIG)
pts = []
for i in range(41):
    phi = rad(-110 + 220 * i / 40)
    uz = 0.38 - 0.13 * math.exp(-(phi / 0.38) ** 2)
    r = math.sqrt(1 - uz * uz)
    x, y, z = head_def(r * math.sin(phi), -r * math.cos(phi), uz)
    pts.append(HC + V((x * HR[0] * 1.03, y * HR[1] * 1.03, z * HR[2] * 1.03)))
tube('Circlet', pts, 0.005, M['gold'], parent=FIG)
bm = bmesh.new()
bmesh.ops.create_icosphere(bm, subdivisions=1, radius=1.0)
cg = mesh_obj('CircletGem', bm, M['gem'], smooth=False, parent=FIG)
cg.location = head_pt(0.0, 0.26, 1.06)
cg.scale = (0.008, 0.006, 0.012)
capsule('Neck', (0, 0.0, 1.62), (0, 0.005, 1.745), 0.044, M['porc'], parent=FIG)
for z, R in ((1.70, 0.047), (1.725, 0.046)):
    ring('NeckRing', R, 0.004, M['gold'], loc=(0, 0, z), parent=FIG)

# 兜帽：在单位球上挖出椭圆面孔开口与底口，再变形出后掠尖顶与外展的帽披
HOODC = HC + V((0, 0.018, 0.012))
HOODR = (0.138, 0.152, 0.19)


def hood_def(x, y, z):
    if y > 0:
        y *= 1.12
    if z > 0.25:
        k = (z - 0.25)
        y += 0.42 * k * k
        z += 0.10 * k * k
    if z < 0:
        k = (-z) ** 2
        x *= 1 + 0.75 * k
        y *= 1 + 0.35 * k
    return x, y, z


bm = bmesh.new()
bmesh.ops.create_uvsphere(bm, u_segments=128, v_segments=72, radius=1.0)


def in_open(c):
    return c.y < -0.05 and (c.x / 0.60) ** 2 + ((c.z + 0.16) / 0.74) ** 2 < 1.0


kill = [f for f in bm.faces if any(in_open(vv.co) for vv in f.verts) or any(vv.co.z < -0.86 for vv in f.verts)]
bmesh.ops.delete(bm, geom=kill, context='FACES')
for vt in bm.verts:
    x, y, z = hood_def(*vt.co)
    vt.co = V((x * HOODR[0], y * HOODR[1], z * HOODR[2]))
bmesh.ops.solidify(bm, geom=bm.faces[:], thickness=0.008)
hood = mesh_obj('Hood', bm, M['cloth'], parent=FIG)
hood.location = HOODC
trim = []
for i in range(73):
    a = rad(-60 + 300 * i / 72)  # 自左下绕过头顶到右下
    ux, uz = 0.60 * math.cos(a), -0.16 + 0.74 * math.sin(a)
    if ux * ux + uz * uz >= 0.995:
        continue
    uy = -math.sqrt(1 - ux * ux - uz * uz)
    x, y, z = hood_def(ux, uy, uz)
    trim.append(HOODC + V((x * HOODR[0] * 1.012, y * HOODR[1] * 1.012, z * HOODR[2] * 1.012)))
tube('HoodTrim', trim, 0.0065, M['gold'], parent=FIG)
gf = feather_mesh('F_brooch', width=0.2, asym=0.2, curl=0.05, roundtip=0.6)
gf.materials[0] = M['goldfeather']
top = trim[len(trim) // 2]
pass  # orient_feather(gf, FIG, top + V((0, -0.006, 0.004)), (0, 0.25, 1), (1, 0, 0), 0.09, 0.32, 1.0)

# 钟形披风（覆盖肩臂）+ 金色下摆 + 领扣
mantle, hem = lathe('Mantle', [(0.075, 1.73), (0.11, 1.685), (0.18, 1.62), (0.228, 1.55), (0.25, 1.46),
                               (0.265, 1.34), (0.28, 1.20), (0.295, 1.06), (0.305, 0.98)], M['cloth'], folds=11, famp=0.09,
                    yscale=0.74, parent=FIG)
loop_tube('MantleHem', [p * 1.006 for p in hem], 0.0075, M['gold'], parent=FIG)
loop_tube('MantleHem2', [V((p.x * 0.985, p.y * 0.985, p.z + 0.022)) for p in hem], 0.0028, M['goldglow'], parent=FIG)
ring('Clasp', 0.022, 0.006, M['gold'], loc=(0, -0.104, 1.655), rot=(rad(80), 0, 0), parent=FIG)
bm = bmesh.new()
bmesh.ops.create_icosphere(bm, subdivisions=1, radius=1.0)
cl = mesh_obj('ClaspGem', bm, M['gem'], smooth=False, parent=FIG)
cl.location = (0, -0.109, 1.655)
cl.scale = (0.012, 0.008, 0.015)

# 褶皱长袍 + 前襟金色圣带
robe, rhem = lathe('Robe', [(0.20, 1.20), (0.19, 1.02), (0.215, 0.82), (0.275, 0.52), (0.37, 0.12)], M['cloth'],
                   folds=14, famp=0.10, yscale=0.80, parent=FIG, phase=0.8)
for sx in (1, -1):
    pts = []
    for i in range(12):
        z = 1.10 - 0.85 * i / 11
        r = 0.19 + (0.29 - 0.19) * max(0, (1.0 - z) / 0.6) ** 1.4
        pts.append(V((sx * 0.045, -r * 0.80 - 0.006, z)))
    tube('Stole', pts, 0.0045, M['gold'], parent=FIG)

# 胸前悬浮的「灵羽之光」
ORB = V((0.0, -0.31, 1.34))
bm = bmesh.new()
bmesh.ops.create_icosphere(bm, subdivisions=3, radius=0.045)
orb = mesh_obj('Orb', bm, M['orb'], parent=FIG)
orb.location = ORB
ring('OrbRing', 0.056, 0.0018, M['ringglow'], loc=ORB, rot=(rad(70), rad(20), 0), parent=FIG)
ring('OrbRing2', 0.066, 0.0014, M['ringglow'], loc=ORB, rot=(rad(112), rad(-28), 0), parent=FIG)
ol = bpy.data.lights.new('OrbLight', 'POINT')
ol.energy = 14.0
ol.shadow_soft_size = 0.035
ol.color = (1.0, 0.85, 0.6)
olo = link(bpy.data.objects.new('OrbLight', ol))
olo.parent = FIG
olo.location = ORB

# 头后光环（曼陀罗环）
HALO = empty('Halo', loc=(0, 0.235, 1.92), rot=(rad(90), 0, 0), scale=(1.12, 1.12, 1.12), parent=FIG)
ring('HaloMain', 0.30, 0.011, M['haloglow'], parent=HALO)
ring('HaloInner', 0.258, 0.0038, M['haloglow'], parent=HALO)
ring('HaloOuter', 0.335, 0.0025, M['ringglow'], parent=HALO)
for i in range(48):
    a = 2 * math.pi * i / 48
    L_ = 0.026 if i % 4 == 0 else 0.012
    bm = bmesh.new()
    bmesh.ops.create_cube(bm, size=1.0)
    tick = mesh_obj('Tick', bm, M['goldglow'], smooth=False, parent=HALO)
    rr = 0.279
    tick.location = (rr * math.cos(a), rr * math.sin(a), 0)
    tick.rotation_euler = (0, 0, a)
    tick.scale = (L_, 0.0035 if i % 4 == 0 else 0.002, 0.003)
for i in range(12):
    a0 = 2 * math.pi * i / 12 + 0.06
    ring('HaloArc', 0.37, 0.0045, M['goldglow'], a0=a0, a1=a0 + 2 * math.pi / 12 - 0.12, seg=24, parent=HALO)
# 环绕的轨道环（宏大感）
# ring('Orbit1', 0.62, 0.0045, M['ringglow'], loc=(0, 0.02, 1.32), rot=(rad(78), rad(-14), 0), parent=FIG)
# ring('Orbit2', 0.78, 0.003, M['ringglow'], loc=(0, 0.02, 1.38), rot=(rad(72), rad(18), 0), parent=FIG)
# 背后巨大的圣环
ring('Mandorla', 2.35, 0.012, M['ringglow'], loc=(0, 1.2, 1.75), rot=(rad(90), 0, 0), parent=FIG)
for i in range(36):
    a0 = 2 * math.pi * i / 36
    ring('MandArc', 2.55, 0.008, M['ringglow'], a0=a0, a1=a0 + 2 * math.pi / 36 * 0.55, seg=12,
         loc=(0, 1.2, 1.75), rot=(rad(90), 0, 0), parent=FIG)

# 六翼（炽天使）
for sx in (1, -1):
    side = empty('Side%d' % sx, scale=(sx, 1, 1), parent=FIG)
    for tag, loc, rot, sc, g in (
            ('up', (0.08, 0.28, 1.53), (rad(-6), rad(-42), rad(20)), 0.66, 1.0),
            ('main', (0.11, 0.30, 1.46), (rad(0), rad(-8), rad(14)), 0.86, 1.0),
            ('low', (0.09, 0.28, 1.36), (rad(8), rad(38), rad(24)), 0.54, 0.6)):
        root = empty('Wing_%s_%d' % (tag, sx), loc=loc, rot=rot, scale=(sc, sc, sc), parent=side)
        build_wing(root, 'W%s%d' % (tag, sx), primary_gold=g)

# 飘落的羽毛
for i in range(0):
    y = rng.uniform(0.6, 9)
    z = rng.uniform(0.9, 3.6)
    x = rng.uniform(-4.5, 6.5) * (1 + y * 0.08)
    d = V((rng.uniform(-1, 1), rng.uniform(-1, 1), rng.uniform(-1, 1)))
    orient_feather(FM['cov'] if i % 3 else FM['sec'], None, (x, y, z), d, (0.3, 0.1, 1), rng.uniform(0.14, 0.3),
                   rng.uniform(0.7, 1.0), rng.uniform(0.0, 0.6), twist=rng.uniform(-40, 40))

# ───────────────────────── environment ─────────────────────────
cam_d = bpy.data.cameras.new('Cam')
cam = link(bpy.data.objects.new('Cam', cam_d))
scene.camera = cam
if SHOT == 'hero':
    cam_d.lens = 50
    cam.location = (0, -5.6, 1.14)
    cam.rotation_euler = (rad(91.5), 0, 0)
    cam_d.shift_x = 0.17
    cam_d.shift_y = 0.045
    cam_d.dof.use_dof = True
    cam_d.dof.focus_distance = 5.6
    cam_d.dof.aperture_fstop = 3.2
    RES = (960, 540) if PREV else (1920, 1080)
else:
    cam_d.lens = 85
    target = V((0.02, 0.0, 1.72))
    cam.location = (0.25, -2.2, 1.74)
    cam.rotation_euler = (target - V(cam.location)).to_track_quat('-Z', 'Y').to_euler()
    cam_d.dof.use_dof = True
    cam_d.dof.focus_distance = 2.2
    cam_d.dof.aperture_fstop = 2.2
    RES = (320, 320) if PREV else (384, 384)

# 光源：身后的「荣光之日」+ 太阳边缘光 + 前方柔光
camp = V(cam.location)
head_w = FIG.matrix_world @ V((0, 0, 1.90)) if False else V((0, 0, 1.90))
dirv = (head_w - camp).normalized()
sunpos = V((1.2, 18.0, 8.8))
bm = bmesh.new()
bmesh.ops.create_circle(bm, cap_ends=True, segments=64, radius=1.5)
disc = mesh_obj('SunDisc', bm, M['sun'], smooth=False)
disc.location = sunpos
disc.rotation_euler = (rad(90), 0, 0)
pl = bpy.data.lights.new('Glory', 'POINT')
pl.energy = 30000
pl.shadow_soft_size = 1.0
pl.color = (1.0, 0.9, 0.75)
plo = link(bpy.data.objects.new('Glory', pl))
plo.location = sunpos + V((0, 0.6, 0))

sun = bpy.data.lights.new('Rim', 'SUN')
sun.energy = 4.5
sun.angle = rad(3)
sun.color = (1.0, 0.86, 0.66)
so = link(bpy.data.objects.new('Rim', sun))
so.rotation_euler = V((0.45, 0.75, -0.55)).normalized().to_track_quat('-Z', 'Y').to_euler()
bk = bpy.data.lights.new('BackRim', 'SUN')
bk.energy = 4.0
bk.angle = rad(4)
bk.color = (1.0, 0.93, 0.82)
bko = link(bpy.data.objects.new('BackRim', bk))
bko.rotation_euler = V((-0.25, -0.8, -0.5)).normalized().to_track_quat('-Z', 'Y').to_euler()

key = bpy.data.lights.new('Key', 'AREA')
key.energy = 450
key.size = 4.0
key.color = (1.0, 0.95, 0.88)
ko = link(bpy.data.objects.new('Key', key))
ko.location = (-3.5, -5.0, 4.0)
ko.rotation_euler = (V((0, 0, 1.6)) - V(ko.location)).to_track_quat('-Z', 'Y').to_euler()
fill = bpy.data.lights.new('Fill', 'AREA')
fill.energy = 90
fill.size = 5.0
fill.color = (0.85, 0.87, 1.0)
fo = link(bpy.data.objects.new('Fill', fill))
fo.location = (4.0, -4.0, 1.2)
fo.rotation_euler = (V((0, 0, 1.5)) - V(fo.location)).to_track_quat('-Z', 'Y').to_euler()

# 云海 + 大气
bm = bmesh.new()
bmesh.ops.create_cube(bm, size=2.0)
clouds = mesh_obj('Clouds', bm, mat_clouds(), smooth=False)
clouds.location = (0, 17, -0.35)
clouds.scale = (34, 21, 1.25)
bm = bmesh.new()
bmesh.ops.create_cube(bm, size=2.0)
atm = mesh_obj('Atmos', bm, mat_atmos(0.0016 if SHOT == 'hero' else 0.0012), smooth=False)
atm.location = (0, 10, 4.5)
atm.scale = (30, 22, 5.6)

# 天空：地平线暖奶白 → 天顶淡长春花蓝
world = bpy.data.worlds.new('Sky')
scene.world = world
try:
    world.use_nodes = True
except Exception:
    pass
wn = world.node_tree
wn.nodes.clear()
g = G(wn)
wo = g.n('ShaderNodeOutputWorld')
tc = g.n('ShaderNodeTexCoord')
sp_ = g.n('ShaderNodeSeparateXYZ')
g.L(tc.outputs['Generated'], sp_.inputs[0])
ramp = g.n('ShaderNodeValToRGB')
cr = ramp.color_ramp
cr.elements[0].position = 0.0
cr.elements[0].color = (1.0, 0.80, 0.58, 1)
cr.elements[1].position = 0.62
cr.elements[1].color = (0.36, 0.52, 1.0, 1)
e = cr.elements.new(0.18)
e.color = (0.98, 0.90, 0.88, 1)
g.L(g.mrange(sp_.outputs[2], -0.05, 0.75, 0.0, 1.0), ramp.inputs[0])
bg = g.n('ShaderNodeBackground')
bg.inputs['Strength'].default_value = 0.8
g.L(ramp.outputs[0], bg.inputs['Color'])
bg2 = g.n('ShaderNodeBackground')
bg2.inputs['Strength'].default_value = 2.1
g.L(ramp.outputs[0], bg2.inputs['Color'])
lp = g.n('ShaderNodeLightPath')
g.L(g.mix_shader(lp.outputs['Is Camera Ray'], bg.outputs[0], bg2.outputs[0]), wo.inputs['Surface'])

# ───────────────────────── render ─────────────────────────
scene.render.engine = 'CYCLES'
prefs = bpy.context.preferences.addons['cycles'].preferences
prefs.compute_device_type = 'OPTIX'
prefs.refresh_devices()
for d in prefs.devices:
    d.use = d.type == 'OPTIX'
cy = scene.cycles
cy.device = 'GPU'
cy.samples = 64 if PREV else (256 if SHOT == 'hero' else 512)
try:
    cy.adaptive_threshold = 0.015
except Exception:
    pass
cy.use_denoising = True
try:
    cy.denoiser = 'OPTIX'
except Exception:
    pass
cy.max_bounces = 8
cy.transparent_max_bounces = 32
cy.volume_bounces = 1
for k, v in (('volume_step_rate', 2.0 if PREV else 1.0), ('volume_max_steps', 256)):
    try:
        setattr(cy, k, v)
    except Exception:
        pass
scene.render.resolution_x, scene.render.resolution_y = RES
scene.render.resolution_percentage = 100
scene.render.film_transparent = False
try:
    scene.view_settings.view_transform = 'Khronos PBR Neutral'
except Exception:
    scene.view_settings.view_transform = 'AgX'
scene.view_settings.exposure = -1.0
try:
    scene.view_settings.look = 'AgX - Medium High Contrast'
except Exception:
    pass

isf = scene.render.image_settings
isf.file_format = 'OPEN_EXR'
isf.color_depth = '16'
exr = os.path.join(OUT, '%s_%s.exr' % (SHOT, MODE))
scene.render.filepath = exr
print('BUILD %.1fs, feathers=%d' % (time.time() - T0, NF[0]), flush=True)
bpy.ops.render.render(write_still=True)
print('RENDER %.1fs' % (time.time() - T0), flush=True)


# ───────────────────────── post: bloom → WebP ─────────────────────────
def gblur(img, sigma):
    H, W, C = img.shape
    pad = int(min(3 * sigma, min(H, W) - 1))
    p = np.pad(img, ((pad, pad), (pad, pad), (0, 0)), mode='reflect')
    fy = np.fft.fftfreq(p.shape[0])[:, None]
    fx = np.fft.rfftfreq(p.shape[1])[None, :]
    Gk = np.exp(-2 * (np.pi ** 2) * (sigma ** 2) * (fx ** 2 + fy ** 2))
    out = np.empty_like(p)
    for c in range(C):
        out[..., c] = np.fft.irfft2(np.fft.rfft2(p[..., c]) * Gk, s=p.shape[:2])
    return out[pad:pad + H, pad:pad + W]


img = bpy.data.images.load(exr)
w, h = img.size
arr = np.empty(w * h * 4, np.float32)
img.pixels.foreach_get(arr)
arr = arr.reshape(h, w, 4)
rgb = arr[..., :3].astype(np.float64)
lum = rgb @ np.array([0.2126, 0.7152, 0.0722])
thr = 3.0
bright = rgb * (np.clip(lum - thr, 0, None) / (lum + 1e-6))[..., None]
W_ = float(w)
bloom = 0.45 * gblur(bright, W_ * 0.004) + 0.35 * gblur(bright, W_ * 0.016) + 0.30 * gblur(bright, W_ * 0.05)
rgb = rgb + bloom * 0.35
arr[..., :3] = rgb.astype(np.float32)
arr[..., 3] = 1.0
img.pixels.foreach_set(arr.ravel())
img.update()
isf.file_format = 'PNG'
isf.color_mode = 'RGB'
isf.color_depth = '8'
img.save_render(os.path.join(OUT, '%s_%s.png' % (SHOT, MODE)), scene=scene)
if not PREV:
    isf.file_format = 'WEBP'
    isf.color_mode = 'RGB'
    isf.quality = 80
    img.save_render(os.path.join(OUT, '%s.webp' % SHOT), scene=scene)
print('DONE %.1fs' % (time.time() - T0), flush=True)
