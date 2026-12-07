// The glass shader (WGSL): the FIT path, the stage-3 fit to decoded iOS 27.2 fields (Snell bezel, two-lobe frost, luma
// colour map, fitted rim + outside line). Ported from Glisse 1.0.2 (github.com/0kzh/glisse, MIT, Copyright 2026 Kelvin
// Zhang, src/internal/optics.ts): media() (9-tap tent one mip level finer), the uv map (origin + point) / span with
// finest = log2 texels per px, and the pull direction out_ (normal of the rounded rect of radius turn) with
// x = -edge / depth (also in params.ts fitRim, the tier C rim). Another number set adds its code through EXT (research: glisse.ts).
//
// One glass = one instance, 18 vec4 (params.ts glassFloats). Lengths in canvas px.
//   rect   x, y, w, h
//   shape  radius, turn, depth, bend      turn = corner radius of the pull direction, bend = pull at the rim
//   optics soft, w2, finest, saturate     soft = frost mip level (log2 texels), w2 = weight of the broad lobe,
//                                         finest = log2(texels per canvas px)
//   snell  profile, a, n, bezelH          profile 2 = superellipse bezel (a) + Snell (n); other profiles: EXT
//   extra  radial, sb, margin, density    radial mixes the pull toward the centre ray; sb = broad sigma px (> 0: broadT)
//   tint, edge  rgba (EXT only)
//   rim    -, -, -, fitted (1 = fitted colour, rim, outside line and continuous corner; xyz and 0: EXT)
//   map    origin x, y, span w, h        uv = (origin + point) / span
//   col    a, b, c, t;  col2  u, -, W, K     out = a + L (b + c L) + (rgb - L)(t + u L), luma soft-capped at W (knee K)
//   fr2    centre soft, centre w2, ramp depth 0, 1   frost level and w2 move from optics.xy at the rim to fr2.xy
//   r1..r6 fitted rim: Ab pb wb At | pt lam As ps | lams g0 g1 O | po L h m | O2 po2 n - | gt gs - -

/** Hooks for another number set: extra functions; the pull at depth fraction x; code run first in colour(g, c0) and
 * before the fitted rim in fs_glass (may return). */
export const EXT = { fns: "", pull: "snell(x, g.snell.y, g.snell.z, g.snell.w)", colour: "", rim: "" };
export const wgsl = () => /* wgsl */ `
struct G { rect: vec4f, shape: vec4f, optics: vec4f, snell: vec4f, extra: vec4f, tint: vec4f, edge: vec4f, rim: vec4f, map: vec4f,
  col: vec4f, col2: vec4f, fr2: vec4f, r1: vec4f, r2: vec4f, r3: vec4f, r4: vec4f, r5: vec4f, r6: vec4f };
@group(0) @binding(0) var<storage, read> gs: array<G>;
@group(0) @binding(1) var src: texture_2d<f32>;
@group(0) @binding(2) var smp: sampler;
@group(0) @binding(3) var<uniform> view: vec4f;
@group(0) @binding(4) var broadT: texture_2d<f32>; // the broad frost lobe, a true Gaussian at 1/8 res

struct VO { @builtin(position) pos: vec4f, @location(0) @interpolate(flat) i: u32 };

@vertex fn vs_glass(@builtin(vertex_index) v: u32, @builtin(instance_index) i: u32) -> VO {
  let g = gs[i];
  let c = vec2f(f32(v & 1u), f32((v >> 1u) & 1u));
  let p = g.rect.xy - g.extra.z + c * (g.rect.zw + 2.0 * g.extra.z);
  return VO(vec4f(p.x / view.x * 2.0 - 1.0, 1.0 - p.y / view.y * 2.0, 0.0, 1.0), i);
}

@vertex fn vs_full(@builtin(vertex_index) v: u32) -> @builtin(position) vec4f {
  let c = vec2f(f32(v & 1u), f32((v >> 1u) & 1u)) * 4.0 - 1.0;
  return vec4f(c, 0.0, 1.0);
}

// The page as it is: the content texture, one texel per canvas pixel.
@fragment fn fs_copy(@builtin(position) pos: vec4f) -> @location(0) vec4f {
  return textureLoad(src, vec2i(pos.xy), 0);
}

// Level 0 of the padded mip texture from the raw content, edges repeated into the padding.
@fragment fn fs_pad(@builtin(position) pos: vec4f) -> @location(0) vec4f {
  return textureLoad(src, min(vec2i(pos.xy), vec2i(textureDimensions(src, 0)) - 1), 0);
}

// Next mip level (2x2 box, four loads: one bilinear read moved the decoded blur by 0.14 pt, gate g4).
@fragment fn fs_down(@builtin(position) pos: vec4f) -> @location(0) vec4f {
  let p = vec2i(pos.xy) * 2;
  let m = vec2i(textureDimensions(src, 0)) - 1;
  return (textureLoad(src, min(p, m), 0) + textureLoad(src, min(p + vec2i(1, 0), m), 0) +
          textureLoad(src, min(p + vec2i(0, 1), m), 0) + textureLoad(src, min(p + vec2i(1, 1), m), 0)) * 0.25;
}

// Frost read: a 9-tap tent one level finer (smooth, no mip lattice).
fn media(g: G, point: vec2f, level: f32) -> vec3f {
  let uv = (g.map.xy + point) / g.map.zw;
  if (level < 0.5) { return textureSampleLevel(src, smp, uv, level).rgb; }
  let finer = max(level - 1.0, 0.0);
  let st = exp2(finer) / vec2f(textureDimensions(src, 0));
  var sum = textureSampleLevel(src, smp, uv, finer).rgb * 4.0;
  sum += (textureSampleLevel(src, smp, uv + vec2f(st.x, 0.0), finer).rgb + textureSampleLevel(src, smp, uv - vec2f(st.x, 0.0), finer).rgb +
          textureSampleLevel(src, smp, uv + vec2f(0.0, st.y), finer).rgb + textureSampleLevel(src, smp, uv - vec2f(0.0, st.y), finer).rgb) * 2.0;
  sum += textureSampleLevel(src, smp, uv + st, finer).rgb + textureSampleLevel(src, smp, uv - st, finer).rgb +
         textureSampleLevel(src, smp, uv + vec2f(st.x, -st.y), finer).rgb + textureSampleLevel(src, smp, uv + vec2f(-st.x, st.y), finer).rgb;
  return sum / 16.0;
}

// Superellipse bezel (exponent a) + Snell (index n): 1 at the rim, 0 at x = 1.
fn snell(x: f32, a: f32, n: f32, h: f32) -> f32 {
  let v = max(1.0 - x, 1e-4); let y = pow(max(1.0 - pow(v, a), 1e-6), 1.0 / a);
  if (x >= 1.0) { return 0.0; }
  let th = atan(pow(v, a - 1.0) * pow(y, 1.0 - a));
  return tan(th - asin(sin(th) / n)) / sqrt(n * n - 1.0) * (1.0 + h * y);
}

// Broad frost lobe: separable Gaussian of mip level 3 (1/8 res), per glass (instance i), sigma = extra.y canvas px.
struct VB { @builtin(position) pos: vec4f, @location(0) @interpolate(flat) i: u32 };
@vertex fn vs_blur(@builtin(vertex_index) v: u32, @builtin(instance_index) i: u32) -> VB {
  return VB(vec4f(vec2f(f32(v & 1u), f32((v >> 1u) & 1u)) * 4.0 - 1.0, 0.0, 1.0), i);
}
fn blur1(vin: VB, dir: vec2i) -> vec4f {
  let sg = max(gs[vin.i].extra.y / 8.0, 0.5); // texels of mip level 3
  let n = i32(ceil(3.0 * sg));
  let p = vec2i(vin.pos.xy); let m = vec2i(textureDimensions(src, 0)) - 1;
  var sum = vec4f(0.0); var ws = 0.0;
  for (var t = -n; t <= n; t++) { let w = exp(-0.5 * f32(t * t) / (sg * sg)); sum += w * textureLoad(src, clamp(p + dir * t, vec2i(0), m), 0); ws += w; }
  return sum / ws;
}
@fragment fn fs_blurH(vin: VB) -> @location(0) vec4f { return blur1(vin, vec2i(1, 0)); }
@fragment fn fs_blurV(vin: VB) -> @location(0) vec4f { return blur1(vin, vec2i(0, 1)); }

// Colour: fitted luma map, luma soft-capped by the white knee. Encoded sRGB.
fn colour(g: G, c0: vec3f) -> vec3f {
  ${EXT.colour}
  let L = dot(c0, vec3f(0.2126, 0.7152, 0.0722));
  var Y = g.col.x + L * (g.col.y + g.col.z * L);
  if (g.col2.z > 0.0) { let d = clamp(Y - g.col2.z + g.col2.w, 0.0, 2.0 * g.col2.w); Y = min(Y - d * d / (4.0 * g.col2.w), g.col2.z); } // white knee
  return clamp(vec3f(Y) + (c0 - vec3f(L)) * (g.col.w + g.col2.x * L), vec3f(0.0), vec3f(1.0));
}
${EXT.fns}
// Inset of the Apple continuous corner over the circular one, in r (rimlight insetPoly, Horner).
fn inset(x: f32) -> f32 {
  if (x <= -0.62 || x >= 0.5) { return 0.0; }
  return ((((((-0.69445 * x - 0.72775) * x + 0.30037) * x + 0.30103) * x - 0.0895) * x - 0.03439) * x + 0.01381);
}

@fragment fn fs_glass(vin: VO) -> @location(0) vec4f {
  let g = gs[vin.i];
  let size = g.rect.zw;
  let fr = vin.pos.xy - g.rect.xy - size * 0.5;
  let radius = g.shape.x;
  let q = abs(fr) - size * 0.5 + radius;
  let edge = length(max(q, vec2f(0.0))) + min(max(q.x, q.y), 0.0) - radius; // rounded rectangle, < 0 inside
  var edgeN = edge; // continuous corner (fitted): the circular outline inset by r * f along the corner and 0.5 r of the flats
  if (g.rim.w > 0.5 && radius > 0.0) {
    let phi = atan2(max(q.y, 0.0), max(q.x, 0.0));
    let xt = select(-q.x / radius, select(-1.0, phi - 1.5707963, q.y >= 0.0), q.x > 0.0);
    let xs = select(-q.y / radius, select(-1.0, -phi, q.x >= 0.0), q.y > 0.0);
    edgeN = edge + radius * (g.r6.x * inset(xt) + g.r6.y * inset(xs));
  }
  if (edgeN > g.extra.z) { discard; }

  // Bend: the page is read from further in, by pull along the outward direction.
  let rnd = abs(fr) - size * 0.5 + g.shape.y;
  var out_ = select(vec2f(0.0, sign(fr.y)), vec2f(sign(fr.x), 0.0), rnd.x > rnd.y);
  if (rnd.x > 0.0 && rnd.y > 0.0) { out_ = sign(fr) * normalize(rnd); }
  let dirn = abs(out_);
  if (g.extra.x > 0.0) { out_ = normalize(mix(out_, normalize(fr / (size * 0.5) + 1e-6), g.extra.x)); }
  let x = clamp(-edge / max(g.shape.z, 0.001), 0.0, 1.0);
  let pull = g.shape.w * ${EXT.pull};

  // Frost: tight lobe at the bent point, broad lobe (Gaussian) at the unbent point, both ramped by depth.
  let tr = select(0.0, smoothstep(g.fr2.z, g.fr2.w, max(-edgeN, 0.0)), g.fr2.w > g.fr2.z);
  var c = media(g, size * 0.5 + fr - out_ * pull, max(0.0, g.optics.z + mix(g.optics.x, g.fr2.x, tr)));
  let w = mix(g.optics.y, g.fr2.y, tr);
  if (w > 0.0) { c = mix(c, textureSampleLevel(broadT, smp, (g.map.xy + size * 0.5 + fr) / g.map.zw, 0.0).rgb, w); }
  c = colour(g, c);
  let k = clamp(0.5 - edgeN, 0.0, 1.0);
  let dens = g.extra.w;

  ${EXT.rim}
  // Fitted rim light; s = depth inside the outline, pt.
  let c0 = c;
  let si = max(-edgeN / dens, 0.0);
  let nx = max(dirn.x, 1e-6); let ny = max(dirn.y, 1e-6);
  let W = g.r1.x * pow(ny, g.r1.y) * exp(-(si / g.r1.z) * (si / g.r1.z)) + g.r1.w * pow(ny, g.r2.x) * exp(-si / g.r2.y) +
          g.r2.z * pow(nx, g.r2.w) * exp(-si / g.r3.x);
  c = c + W * min(vec3f(g.r3.y) + g.r3.z * c, vec3f(1.0) - c);
  // Outside line (AA box of width L pt), per channel from the page's own pixel (level 0 = the page copy).
  let Db = (g.r3.w * pow(nx, g.r4.x) + g.r5.x * pow(ny, g.r5.y)) * clamp(0.5 + g.r4.y * dens - edgeN, 0.0, 1.0);
  if (Db < 1e-3 || k >= 1.0) { return vec4f(c * k, k); }
  let bgc = textureSampleLevel(src, smp, (g.map.xy + size * 0.5 + fr) / g.map.zw, 0.0).rgb; // A: the page copy (holds the CSS box-shadow); M: the media
  let outer = clamp(bgc - Db * (bgc * (vec3f(1.0) - g.r4.z * bgc - g.r4.w * c0) - g.r5.z * c0), vec3f(0.0), vec3f(1.0));
  return vec4f(k * c + (1.0 - k) * outer, 1.0);
}
`;
