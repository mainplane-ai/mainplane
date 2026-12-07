// FIT: the stage-3 swarm's fit to decoded iOS 27.2 fields, merged by the gate in phase2/src/gate (what was tried and
// dropped: phase2/TRIED.md). The core's only number set. Another set (research: glisse.ts) registers in NUMBERS with its
// own impl (floats, tier C rim and look, shadow, reach) and WGSL hooks (shaders.ts EXT).
export type Variant = "regular" | "clear";
export type Scheme = "light" | "dark";
type Bend = { depthShare: number; maxDepth: number; rimPull: number; mT: number; radial: number; radialMinHeight: number };
type Rim = Record<"Ab" | "pb" | "wb" | "At" | "pt" | "lam" | "As" | "ps" | "lams" | "g0" | "g1" | "O" | "po" | "O2" | "po2" | "L" | "h" | "m" | "n", number>;
type Frost = { side: number[]; tight: number[]; broad: number[]; wBroad: number[]; depthRamp?: { side: number[]; depth: [number, number]; delta: number[][] } };

// Tables are per "<scheme>-<variant>" (frost: or per variant; tier C first reads frost "<scheme>-<variant>-c") over the short side (pt).
// bend (per variant): Snell bezel (exponent bezelA, index ior, height term bezelH), pull rimPull at the rim for a half
//   short side >= mT; corner radius of the pull direction min(turnMul * radius, half side); radial pull on tall glass.
// frost: tight (bent, mip read) and broad (unbent, a true Gaussian) sigma pt, broad weight; depthRamp moves the rim
//   values toward the centre ones over a depth band (pt).
// colour: luma map [a, b, c, t, u] (shaders.ts col), knee [W, K] soft-caps the luma at W.
// rim: fitted rim light + outside line + continuous corner (shaders.ts r1..r6). shadow: CSS box-shadow 0 dy 2 sigma.
// css (tier C): [saturate, contrast, brightness, invert, contrast2, brightness2, multiply opacity] (lg.ts styleC);
//   "<key>-1" = one-layer table for non-WebKit browsers.
export const FIT = {"bezelA": 2.9144, "ior": 3.1938, "bezelH": 2.4077, "turnMul": 1.528, "bend": {"clear": {"depthShare": 0.3587, "maxDepth": 19.9272, "rimPull": 38.966, "mT": 46.6171, "radial": 0, "radialMinHeight": 0}, "regular": {"depthShare": 0.2531, "maxDepth": 19.7415, "rimPull": 35.545, "mT": 55.3011, "radial": 0.4912, "radialMinHeight": 68}}, "frost": {"dark-regular-c": {"side": [44, 64, 80, 115, 200], "tight": [0.88, 0.93, 1.31, 3.83, 6.22], "broad": [14.5, 13.8, 13.1, 17.58, 19.05], "wBroad": [0.728, 0.74, 0.745, 0.635, 0.626]}, "clear": {"side": [44, 80, 120, 200], "tight": [1.31, 1.25, 1.21, 1.17], "broad": [0, 0, 0, 0], "wBroad": [0, 0, 0, 0]}, "regular": {"side": [64, 80, 115, 200], "tight": [1.6, 1.97, 3.83, 6.22], "broad": [15.8, 16.45, 17.58, 19.05], "wBroad": [0.677, 0.661, 0.635, 0.626]}, "light-regular": {"side": [64, 80, 115, 120, 125, 130, 135, 140, 145, 150, 200], "tight": [1.6, 1.97, 3.83, 3.9705882352941178, 4.111176470588235, 4.251764705882353, 4.95, 5.253, 5.197, 5.531, 6.22], "broad": [15.8, 16.45, 17.58, 17.666470588235292, 17.752941176470586, 17.839411764705883, 18.779, 19.056, 18.97, 19.075, 19.05], "wBroad": [0.677, 0.661, 0.635, 0.6344705882352941, 0.6339411764705882, 0.6334117647058823, 0.637, 0.628, 0.64, 0.631, 0.626], "depthRamp": {"side": [130, 135, 140], "depth": [16, 62], "delta": [[0, 0, 0, 0], [-0.61, 0.028, 0.23, 0.019], [0, 0, 0, 0]]}}, "dark-regular": {"side": [64, 80, 115, 120, 125, 130, 135, 140, 145, 150, 200], "tight": [1.6, 1.97, 3.83, 3.9705882352941178, 4.211, 4.439, 5.319, 5.456, 5.463, 5.432, 6.22], "broad": [15.8, 16.45, 17.58, 17.666470588235292, 17.27, 18.073, 19.232, 19.397, 19.436, 19.442, 19.05], "wBroad": [0.677, 0.661, 0.635, 0.6344705882352941, 0.615, 0.615, 0.55, 0.55, 0.565, 0.576, 0.626], "depthRamp": {"side": [125, 130, 135], "depth": [13, 67], "delta": [[0, 0, 0, 0], [-0.68, -0.012, 0.68, 0.003], [0, 0, 0, 0]]}}}, "colour": {"light-clear": {"side": [0], "k": [[0.12458, 0.95652, -0.00095, 1.06169, -0.00252]]}, "dark-clear": {"side": [0], "k": [[0.12458, 0.95652, -0.00095, 1.06169, -0.00252]]}, "light-regular": {"knee": [0.996078, 0.004], "side": [64, 80, 115, 200], "k": [[0.51966, 0.50454, -0.03141, 0.95806, -0.0402], [0.52042, 0.52257, -0.04784, 0.95344, -0.01398], [0.52476, 0.55183, -0.07899, 0.94777, 0.03422], [0.52841, 0.59775, -0.12676, 0.93429, 0.10157]]}, "dark-regular": {"side": [64, 80, 115, 200], "k": [[0.12465, 0.99876, -0.39858, 1.31616, -0.4363], [0.12459, 0.99012, -0.4903, 1.32257, -0.55569], [0.12153, 0.98271, -0.62748, 1.33171, -0.75054], [0.11811, 0.96735, -0.60663, 1.32224, -0.73203]]}}, "shadow": {"light-regular": {"side": [30, 44, 60, 80, 100, 120, 200], "alpha": [0.011, 0.01, 0.011, 0.02, 0.05, 0.072, 0.119], "sigma": [2.5, 2.7, 2.6, 5.4, 8.5, 13.0, 17.0], "dy": [8, 8, 8, 8, 8, 8, 8]}, "dark-regular": {"side": [30, 44, 60, 80, 100, 120, 200], "alpha": [0.011, 0.01, 0.01, 0.027, 0.07, 0.11, 0.178], "sigma": [2.5, 2.7, 2.6, 5.4, 8.5, 13.0, 17.0], "dy": [8, 8, 8, 8, 8, 8, 8]}}, "rim": {"light-clear": {"Ab": 1.2278, "pb": 2.027, "wb": 0.7846, "At": 0.4802, "pt": 17.9188, "lam": 2.1719, "As": 0.2468, "ps": 5.0307, "lams": 0.1, "g0": 0.1715, "g1": 0.3125, "O": 0.8868, "po": 2.5469, "h": 0.6771, "O2": -0.0013, "po2": 8.6699, "L": 0.5183, "m": 0.0071, "n": -0.0011}, "dark-clear": {"Ab": 1.2278, "pb": 2.027, "wb": 0.7846, "At": 0.4802, "pt": 17.9188, "lam": 2.1719, "As": 0.2468, "ps": 5.0307, "lams": 0.1, "g0": 0.1715, "g1": 0.3125, "O": 0.8868, "po": 2.5469, "h": 0.6771, "O2": -0.0013, "po2": 8.6699, "L": 0.5183, "m": 0.0071, "n": -0.0011}, "light-regular": {"Ab": 0.6136, "pb": 2.9397, "wb": 0.794, "At": 0.2169, "pt": 17.0103, "lam": 2.4645, "As": -0.0608, "ps": 3.5206, "lams": 10.0, "g0": -0.0691, "g1": 0.3552, "O": 0.872, "po": 2.0603, "h": 0.6634, "O2": 0.2981, "po2": 3.178, "L": 0.5248, "m": 0.0151, "n": 0.0019}, "dark-regular": {"Ab": 1.1671, "pb": 1.0509, "wb": 0.7533, "At": 0.6008, "pt": 16.7756, "lam": 1.9702, "As": -0.0697, "ps": 2.854, "lams": 9.9891, "g0": 0.0652, "g1": 0.0512, "O": 1.2285, "po": 1.9992, "h": 0.0134, "O2": 0.017, "po2": 3.6374, "L": 0.5206, "m": 0.5134, "n": 0.2242}}, "css": {"light-regular": {"side": [44, 56, 64, 80, 110, 120, 200], "f": [[1.9711, 0.3131, 1.5183, 0.0, 1.0, 1.0, 0.0], [1.9749, 0.3124, 1.5226, 0.0, 1.0, 1.0, 0.0], [1.9675, 0.3133, 1.524, 0.0, 1.0, 1.0, 0.0], [1.9784, 0.3137, 1.5327, 0.0, 1.0, 1.0, 0.0], [2.0161, 0.3114, 1.5466, 0.0, 1.0, 1.0, 0.0], [2.0416, 0.3081, 1.5539, 0.0, 1.0, 1.0, 0.0], [2.051, 0.3079, 1.5744, 0.0, 1.0, 1.0, 0.0]]}, "dark-regular": {"side": [44, 56, 64, 80, 110, 120, 200], "f": [[1.3583, 0.7742, 1.108, 0.9635, 0.6118, 1.8354, 0.4346], [1.362, 0.774, 1.1103, 0.9635, 0.6118, 1.8354, 0.4317], [1.3635, 0.772, 1.1121, 0.9635, 0.6118, 1.8354, 0.4311], [1.3813, 0.7655, 1.0702, 0.9635, 0.6118, 1.8354, 0.602], [1.4238, 0.7493, 1.0011, 0.9635, 0.6118, 1.8354, 0.9517], [1.4191, 0.7492, 1.0009, 0.9635, 0.6118, 1.8354, 0.9519], [1.4626, 0.7435, 0.979, 0.9635, 0.6118, 1.8354, 0.9472]]}, "light-clear": {"side": [0], "f": [[1.1149, 0.7916, 1.2041, 0.0, 1.0, 1.0, 0.0]]}, "dark-clear": {"side": [0], "f": [[1.1149, 0.7916, 1.2041, 0.0, 1.0, 1.0, 0.0]]}, "dark-regular-1": {"side": [44, 56, 64, 80, 110, 120, 200], "f": [[1.9119, 0.5777, 0.9788, 0, 1, 1, 0], [1.907, 0.579, 0.9809, 0, 1, 1, 0], [1.9022, 0.5799, 0.9815, 0, 1, 1, 0], [2.2855, 0.4995, 0.9083, 0, 1, 1, 0], [3.4602, 0.3555, 0.7911, 0, 1, 1, 0], [3.4613, 0.3554, 0.7911, 0, 1, 1, 0], [3.399, 0.3693, 0.7785, 0, 1, 1, 0]]}}} as {
  bezelA: number; ior: number; bezelH: number; turnMul: number; bend: Record<Variant, Bend>; frost: Record<string, Frost>;
  colour: Record<string, { side: number[]; k: number[][]; knee?: [number, number] }>; rim: Record<string, Rim>;
  shadow: Record<string, { side: number[]; alpha: number[]; sigma: number[]; dy: number[] }>; css: Record<string, { side: number[]; f: number[][] }>;
};
export interface Look { w: number; h: number; radius: number; variant: Variant; scheme: Scheme; P: Numbers }
/** What another number set brings in place of the FIT code (glisse.ts); a missing one keeps the FIT code. */
export interface Impl {
  glassFloats: typeof fitFloats; drawRim: typeof fitRim; shadowCss: (look: Look) => string; reach: (P: Numbers) => number; frostReach: (P: Numbers, v: Variant) => number;
  styleC: (el: HTMLElement, look: Look) => void; // tier C frost and tint
}
export type Numbers = typeof FIT & { impl?: Partial<Impl> };
export const NUMBERS: Record<string, Numbers> = { fit: FIT };
export const DEFAULT = { numbers: "fit" };

/** CSS box-shadow of a glass. */
export const shadowCss = (l: Look) => {
  if (l.P.impl?.shadowCss) return l.P.impl.shadowCss(l);
  const t = l.P.shadow[`${l.scheme}-${l.variant}`];
  if (!t) return "none";
  const at = (k: "alpha" | "sigma" | "dy") => lerpAt(t.side, t[k], Math.min(l.w, l.h));
  return `0 ${at("dy")}px ${2 * at("sigma")}px rgb(0 0 0 / ${at("alpha")})`;
};
/** Largest inward pull in CSS px (mip margin). */
export const reach = (P: Numbers) => P.impl?.reach ? P.impl.reach(P) : Math.max(...Object.values(P.bend).map((b) => b.rimPull)) * (1 + P.bezelH);
/** Frost footprint in CSS px (mip margin). */
export const frostReach = (P: Numbers, v: Variant) => P.impl?.frostReach ? P.impl.frostReach(P, v) : 3 * Math.max(...Object.values(P.frost).flatMap((f) => [...f.broad, ...f.tight]));
/** Piecewise-linear lookup, clamped at the ends. */
export function lerpAt(xs: number[], ys: number[], x: number) {
  if (x <= xs[0]! || xs.length === 1) return ys[0]!;
  for (let i = 1; i < xs.length; i++) if (x <= xs[i]!) { const f = (x - xs[i - 1]!) / (xs[i]! - xs[i - 1]!); return ys[i - 1]! + f * (ys[i]! - ys[i - 1]!); }
  return ys[ys.length - 1]!;
}
// Effective Gaussian sigma (texels) of media() at mip levels 0, 0.5, ... 7 (phase2/src/gate/mipsim.py, box mips + 9-tap tent).
const SIGMA_AT = [0.48, 0.86, 0.84, 1.26, 1.71, 2.55, 3.49, 5.13, 7.06, 10.47, 15.15, 20.74, 29.2, 45, 56.5];
const LOG_SIGMA = SIGMA_AT.map(Math.log2), LEVELS = SIGMA_AT.map((_, i) => i / 2);
LOG_SIGMA[2] = (LOG_SIGMA[1]! + LOG_SIGMA[3]!) / 2; // level 1 adds no blur over 0.5 (tent at level 0): keep it monotone
const mipLevel = (sigmaPx: number) => lerpAt(LOG_SIGMA, LEVELS, Math.log2(Math.max(sigmaPx, 1e-3)));

export const FLOATS = 72, SB = 17; // floats per glass; index of the broad sigma (extra.y)


/** The floats of one glass (shaders.ts struct G). */
export const glassFloats = (...a: Parameters<typeof fitFloats>) => (a[4].P.impl?.glassFloats ?? fitFloats)(...a);

// The floats of one glass, in canvas px for a glass at x, y (CSS px) and density d. Slots of another set's shader (tint,
// edge, rim.xyz, saturate) are 0 here.
function fitFloats(out: Float32Array, o: number, x: number, y: number, look: Look, d: number, map: [number, number, number, number], finest: number) {
  const { w, h, variant, scheme, P } = look;
  const B = P.bend[variant], key = `${scheme}-${variant}`, side = Math.min(w, h), m = side / 2;
  const radius = Math.min(look.radius, m);
  const depth = Math.min(B.depthShare * side, B.maxDepth);
  const bend = B.rimPull * Math.min(1, m / B.mT);
  const turn = Math.min(P.turnMul * radius, m);
  const f = P.frost[key] ?? P.frost[variant], cm = P.colour[key], r = P.rim[key];
  if (!f || !cm || !r) throw new Error(`no fitted frost, colour or rim for ${key}`);
  const tt = lerpAt(f.side, f.tight, side), sb = lerpAt(f.side, f.broad, side) * d;
  let soft = mipLevel(tt * d), w2 = lerpAt(f.side, f.wBroad, side), fr2: number[] | null = null;
  const dr = f.depthRamp; // [rim dtight pt, rim dwBroad, centre dtight pt, centre dwBroad] by short side, mixed by depth (pt)
  if (dr) {
    const D = [0, 1, 2, 3].map((j) => lerpAt(dr.side, dr.delta.map((q) => q[j]!), side));
    const c01 = (v: number) => Math.max(0, Math.min(1, v));
    fr2 = [mipLevel((tt + D[2]!) * d), c01(w2 + D[3]!), dr.depth[0] * d, dr.depth[1] * d];
    soft = mipLevel((tt + D[0]!) * d); w2 = c01(w2 + D[1]!);
  }
  const k = [0, 1, 2, 3, 4].map((j) => lerpAt(cm.side, cm.k.map((q) => q[j]!), side));
  const g = (s: number) => Math.max(0, Math.min(1, (2 * (s / 2 - radius)) / Math.max(radius, 1e-3))); // continuous-corner weights
  out.set([
    x * d, y * d, w * d, h * d,
    radius * d, turn * d, depth * d, bend * d,
    soft, w2, finest, 0,
    2, P.bezelA, P.ior, P.bezelH,
    h >= B.radialMinHeight ? B.radial : 0, w2 > 0 ? sb : 0, 1.5 * d + 1, d,
    0, 0, 0, 0,
    0, 0, 0, 0,
    0, 0, 0, 1,
    ...map,
    k[0]!, k[1]!, k[2]!, k[3]!,
    k[4]!, 0, cm.knee?.[0] ?? 0, cm.knee?.[1] ?? 0,
    ...(fr2 ?? [soft, w2, 0, 0]),
    r.Ab, r.pb, r.wb, r.At, r.pt, r.lam, r.As, r.ps, r.lams, r.g0, r.g1, r.O,
    r.po, r.L, r.h, r.m, r.O2, r.po2, r.n, 0, g(w), g(h), 0, 0,
  ], o);
}

/** Tier C: the rim drawn once per size into a 2D canvas over the frost layers. */
export const drawRim = (ctx: CanvasRenderingContext2D, look: Look, d: number) => (look.P.impl?.drawRim ?? fitRim)(ctx, look, d);

// The fitted rim light (shaders.ts fs_glass, r1..r3) as an overlay: the shader adds W min(g0 + g1 c, 1 - c) to the glass
// colour c; with no backdrop to read, the overlay is white at alpha W mW (black at -W mB for W < 0), least squares over the
// glass greys c of page lumas 0..1: mW = sum m (1 - c) / sum (1 - c)^2, mB = sum m c / sum c^2, m = min(g0 + g1 c, 1 - c).
// Circular corner (CSS border-radius). The outside line (r3.w..r5.z) is drawn in a margin of RIM_PAD pt around the
// element, for a page of luma B (light 0.9, dark 0.1: pages are mostly white or black) and c0 = the glass grey of luma 0.5:
// grey v at alpha a with bgc (1 - a) + a v = bgc - Db (bgc (1 - h B - m c0) - n c0).
export const RIM_PAD = 2;
function fitRim(ctx: CanvasRenderingContext2D, look: Look, d: number) {
  const { w, h, scheme, variant, P } = look, key = `${scheme}-${variant}`, side = Math.min(w, h);
  const r = P.rim[key], cm = P.colour[key];
  const cols = Math.max(1, Math.round((w + 2 * RIM_PAD) * d)), rows = Math.max(1, Math.round((h + 2 * RIM_PAD) * d));
  ctx.canvas.width = cols; ctx.canvas.height = rows;
  if (!r || !cm) return;
  const [a, b, c] = [0, 1, 2].map((j) => lerpAt(cm.side, cm.k.map((q) => q[j]!), side)) as [number, number, number];
  const c0 = Math.max(0.02, Math.min(0.98, a + 0.5 * (b + c * 0.5)));
  const cg = Array.from({ length: 11 }, (_, j) => Math.max(0, Math.min(1, a + (j / 10) * (b + (c * j) / 10))));
  const sum = (f: (x: number) => number) => cg.reduce((t, x) => t + f(x), 0), m = (x: number) => Math.min(r.g0 + r.g1 * x, 1 - x);
  const mW = sum((x) => m(x) * (1 - x)) / sum((x) => (1 - x) ** 2), mB = sum((x) => m(x) * x) / sum((x) => x * x);
  const img = ctx.createImageData(cols, rows), data = img.data;
  const hw = w / 2, hh = h / 2, rad = Math.min(look.radius, hw, hh), turn = Math.min(P.turnMul * rad, hw, hh), half = 0.5 / d;
  for (let row = 0; row < rows; row++) {
    const y = ((row + 0.5) / rows) * (h + 2 * RIM_PAD) - hh - RIM_PAD;
    for (let col = 0; col < cols; col++) {
      const x = ((col + 0.5) / cols) * (w + 2 * RIM_PAD) - hw - RIM_PAD;
      const qx = Math.abs(x) - hw + rad, qy = Math.abs(y) - hh + rad;
      const dist = Math.hypot(Math.max(qx, 0), Math.max(qy, 0)) + Math.min(Math.max(qx, qy), 0) - rad;
      const k = Math.min(1, Math.max(0, (half - dist) * d)), i = (row * cols + col) * 4;
      if (k < 1) {
        const ox = Math.abs(x) - hw + turn, oy = Math.abs(y) - hh + turn; // outside line (shaders.ts Db, outer)
        let mx = ox > oy ? 1 : 0, my = ox > oy ? 0 : 1;
        if (ox > 0 && oy > 0) { const l = Math.hypot(ox, oy); mx = ox / l; my = oy / l; }
        const Db = (r.O * Math.max(mx, 1e-6) ** r.po + r.O2 * Math.max(my, 1e-6) ** r.po2) * Math.min(1, Math.max(0, 0.5 + (r.L - dist) * d)) * (1 - k);
        const a = Math.max(0, Math.min(1, Db * (1 - (scheme === "light" ? 0.9 : 0.1) * r.h - r.m * c0)));
        if (a >= 1 / 255) { data[i] = data[i + 1] = data[i + 2] = Math.round(255 * Math.min(1, (Db * r.n * c0) / a)); data[i + 3] = Math.round(255 * a); }
      }
      if (dist > half) continue;
      const ux = Math.abs(x) - hw + turn, uy = Math.abs(y) - hh + turn; // pull direction (shaders.ts out_)
      let nx = ux > uy ? 1 : 0, ny = ux > uy ? 0 : 1;
      if (ux > 0 && uy > 0) { const l = Math.hypot(ux, uy); nx = ux / l; ny = uy / l; }
      nx = Math.max(nx, 1e-6); ny = Math.max(ny, 1e-6);
      const s = Math.max(-dist, 0);
      const W = r.Ab * ny ** r.pb * Math.exp(-((s / r.wb) ** 2)) + r.At * ny ** r.pt * Math.exp(-s / r.lam) + r.As * nx ** r.ps * Math.exp(-s / r.lams);
      const al = Math.min(1, W >= 0 ? W * mW : -W * mB) * k;
      if (al < 1 / 255) continue;
      const v = W >= 0 ? 255 : 0;
      data[i] = data[i + 1] = data[i + 2] = v; data[i + 3] = Math.round(255 * al);
    }
  }
  ctx.putImageData(img, 0, 0);
}
