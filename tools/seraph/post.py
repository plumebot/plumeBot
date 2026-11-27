# post-only: load EXR, bloom, save PNG/WebP variants under different view transforms / exposures
# blender -b --factory-startup -P post.py -- <exr> <outprefix> <vt|exp|thr|str|look> [...]  [webp:<quality>]
import bpy, sys, os
import numpy as np

argv = sys.argv[sys.argv.index('--') + 1:]
EXR, PREFIX = argv[0], argv[1]
cfgs = [a for a in argv[2:] if not a.startswith('webp:')]
webq = [int(a[5:]) for a in argv[2:] if a.startswith('webp:')]
scene = bpy.context.scene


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


src = bpy.data.images.load(EXR)
w, h = src.size
base = np.empty(w * h * 4, np.float32)
src.pixels.foreach_get(base)
base = base.reshape(h, w, 4)
rgb0 = base[..., :3].astype(np.float64)
lum = rgb0 @ np.array([0.2126, 0.7152, 0.0722])
cache = {}
for i, c in enumerate(cfgs):
    vt, exp, thr, st, look = (c.split('|') + ['None'])[:5]
    exp, thr, st = float(exp), float(thr), float(st)
    key = (thr,)
    if key not in cache:
        bright = rgb0 * (np.clip(lum - thr, 0, None) / (lum + 1e-6))[..., None]
        W_ = float(w)
        cache[key] = 0.45 * gblur(bright, W_ * 0.004) + 0.35 * gblur(bright, W_ * 0.016) + 0.30 * gblur(bright, W_ * 0.05)
    out = base.copy()
    out[..., :3] = (rgb0 + cache[key] * st).astype(np.float32)
    out[..., 3] = 1.0
    img = bpy.data.images.new('o%d' % i, w, h, float_buffer=True)
    img.pixels.foreach_set(out.ravel())
    img.update()
    scene.view_settings.view_transform = vt
    scene.view_settings.look = look if look != 'None' else 'None'
    scene.view_settings.exposure = exp
    isf = scene.render.image_settings
    isf.file_format = 'PNG'
    isf.color_mode = 'RGB'
    isf.color_depth = '8'
    img.save_render('%s_%d.png' % (PREFIX, i), scene=scene)
    for q in webq:
        isf.file_format = 'WEBP'
        isf.quality = q
        img.save_render('%s_%d_q%d.webp' % (PREFIX, i, q), scene=scene)
    print('OUT', i, c, flush=True)
