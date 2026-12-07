// Glass: elements of class "glass" inside one <mp-glass-host>, no framework.
//
//   <mp-glass-host>                        content + glass. Picks M for a single media child, else A, else C:
//     ...content...                          A  WebGPU + HTML-in-canvas: content is real DOM drawn into a texture each paint.
//     <div class="glass">  (.clear)          M  WebGPU over a single <img>/<canvas>/<video> content (any WebGPU browser).
//   </mp-glass-host>                        C  CSS: backdrop-filter frost + colour map + rim drawn once (no bend).
// Children that are or hold a .glass stay outside the drawn content, except one marked data-content: its glasses stay CSS.
// Scheme: the glass's computed color-scheme.
// Reduce Transparency and Increase Contrast: the host does nothing (the page's CSS gives the solid fill).
// Force a tier with tier="a|m|c". The page adds CSS (below). Build with --define LG_STATS=true|false: true adds
// window.LG (stats, report), GPU timestamps and the ?skip= / ?nomips switches (perf and gate pages).
import { wgsl } from "./shaders";
import { NUMBERS, DEFAULT, FLOATS, SB, lerpAt, reach, frostReach, glassFloats, drawRim, shadowCss, RIM_PAD, type Look, type Scheme, type Variant } from "./params";

type Tier = "a" | "m" | "c";
const stats = { tier: "", frames: [] as number[], cpu: [] as number[], gpu: [] as number[], copy: [] as number[], paints: 0, err: "", hv: { paints: 0, runs: 0, content: 0, mips: 0, key: 0, lastKey: "" } };
declare const LG_STATS: boolean;
if (LG_STATS) (globalThis as any).LG = { stats };

let devP: Promise<{ dev: GPUDevice; ts: boolean } | null> | null = null;
function device() {
  return (devP ??= (async () => {
    const a = await navigator.gpu?.requestAdapter();
    if (!a) return null;
    const ts = LG_STATS && a.features.has("timestamp-query");
    const dev = await a.requestDevice({ requiredFeatures: ts ? ["timestamp-query"] : [] });
    dev.onuncapturederror = (e: any) => { stats.err += " GPU: " + e.error?.message; };
    if (LG_STATS) (globalThis as any).LG.adapter = a.info?.vendor || a.info?.architecture ? { vendor: a.info.vendor, arch: a.info.architecture } : null; // Firefox: info with empty strings
    return { dev, ts };
  })());
}

// CSS: glass.css.

const HOST = "mp-glass-host";

export function look(el: HTMLElement): Look {
  const st = getComputedStyle(el);
  return {
    w: el.offsetWidth, h: el.offsetHeight, radius: parseFloat(st.borderTopLeftRadius) || 0,
    variant: el.classList.contains("clear") ? "clear" : "regular",
    scheme: st.colorScheme === "dark" ? "dark" : "light",
    P: NUMBERS[el.closest(HOST)?.getAttribute("numbers") || DEFAULT.numbers]!,
  };
}
  // Tier C, rim drawn once per size. FIT: no tint; sibling layers under the rim, each a backdrop-filter:
  //   1 blur(tight) contrast brightness saturate   (the colour map, linear part)
  //   2 blur(sqrt(broad^2 - tight^2)), opacity wBroad   (broad lobe; blurs layer 1, which commutes with the affine map)
  //   3 grayscale invert contrast brightness, mix-blend-mode multiply, opacity o   (luma-dependent gain: quadratic terms)
function styleC(el: HTMLElement) {
    const l = look(el), P = l.P;
    el.dataset.tier = "c";
    // The multiply layer renders right only in WebKit (Safari, every iOS browser); Chromium and Gecko get the one-layer
    // table "<scheme>-<variant>-1" where there is one.
    const key = `${l.scheme}-${l.variant}`, cm = (!navigator.vendor.startsWith("Apple") && P.css[key + "-1"]) || P.css[key];
    let blend = false;
    const layer = (i: number, f: string, extra = "") => {
      let e = el.querySelector<HTMLElement>(`:scope>i.lg-c${i}`);
      if (!f) return e?.remove();
      if (!e) { e = document.createElement("i"); e.className = `lg-c${i}`; el.prepend(e); }
      e.style.cssText = `position:absolute;inset:0;border-radius:inherit;pointer-events:none;${blend ? "" : "z-index:-2;"}-webkit-backdrop-filter:${f};backdrop-filter:${f};${extra}`;
    };
    if (P.impl?.styleC) P.impl.styleC(el, l);
    else {
      if (!cm) throw new Error(`no tier C table for ${key}`);
      const side = Math.min(l.w, l.h), fr = (P.frost[key + "-c"] ?? P.frost[l.variant] ?? P.frost.regular)!, at = (ys: number[]) => lerpAt(fr.side, ys, side);
      const [s, c, k, i, c2, k2, o] = [0, 1, 2, 3, 4, 5, 6].map((j) => lerpAt(cm.side, cm.f.map((r) => r[j]!), side)) as number[];
      const t = at(fr.tight), b = at(fr.broad), w = at(fr.wBroad);
      blend = o! > 0.005;
      el.style.removeProperty("--lg-frost"); el.style.backgroundColor = "transparent";
      // DOM order = paint order: 1, 2, 3 (prepend in reverse)
      layer(3, o! > 0.005 ? `grayscale(1) invert(${i}) contrast(${c2}) brightness(${k2})` : "", `mix-blend-mode:multiply;opacity:${o}`);
      layer(2, w > 0.005 && b > t ? `blur(${Math.sqrt(b * b - t * t).toFixed(3)}px)` : "", `opacity:${w}`);
      layer(1, `blur(${t.toFixed(3)}px) contrast(${c}) brightness(${k}) saturate(${s})`);
      el.dataset.css = blend ? "blend" : "fit";
      // No stacking context: Chrome makes the isolated group of a stacking context with a blended child a backdrop
      // boundary (layers 1-2 then frost nothing). Paint order is DOM order instead: layers, rim, content.
      el.style.zIndex = blend ? "auto" : ""; el.style.isolation = blend ? "auto" : "";
    }
    let cv = el.querySelector<HTMLCanvasElement>(":scope>canvas.lg-rim");
    if (!cv) { cv = document.createElement("canvas"); cv.className = "lg-rim"; }
    const pad = P.impl?.drawRim ? 0 : RIM_PAD; // FIT draws the outside line in a margin
    cv.style.cssText = `inset:-${pad}px;width:calc(100% + ${2 * pad}px);height:calc(100% + ${2 * pad}px);border-radius:${pad ? 0 : "inherit"}`;
    if (blend) { cv.style.zIndex = "auto"; [...el.querySelectorAll(":scope>i")].at(-1)!.after(cv); } else if (!cv.isConnected) el.prepend(cv);
    drawRim(cv.getContext("2d")!, l, Math.min(devicePixelRatio || 1, 3));
  }

export class GlassHost extends HTMLElement {
  tier: Tier = "c";
  canvas?: HTMLCanvasElement;
  content?: HTMLElement;
  private draw?: () => void;
  private dy = 0;
  ready: Promise<void> = Promise.resolve();

  connectedCallback() { this.ready = this.setup().catch((e) => { console.error(e); stats.err = String(e) + " @ " + String(e?.stack); this.fallback(); }); }
  glasses() { return [...this.querySelectorAll<HTMLElement>(".glass")].filter((g) => !this.content?.contains(g)); }
  fallback() { this.tier = "c"; stats.tier = "c"; this.querySelector(":scope > canvas.lg-over")?.remove(); for (const g of this.glasses()) { styleC(g); g.style.boxShadow = shadowCss(look(g)); } }
  /** Tier A and M: hands the glasses back to the page's CSS, before they leave the host (tier C: nothing). A glass in the host is taken again at the next draw. */
  release() { if (this.tier !== "c") for (const g of this.glasses()) { delete g.dataset.tier; g.style.boxShadow = ""; } }
  /** Ask for a redraw (glass moved without the content changing). */
  /** Content changed: tier M re-uploads its <canvas>; tier A repaints; tier C needs nothing. */
  refresh() { this.invalidate(); }
  /** Tier A: the content has moved up dy px since it was drawn (a scroll the page has not drawn again): the glass reads it there.
   *  It draws from the texture it has, with no paint of the content; with copy, the content has changed and is painted again. */
  shift(dy: number, copy = false) { this.dy = dy; if (copy) this.invalidate(); else this.redraw?.(); }
  private redraw?: () => void;
  invalidate() { if (this.tier === "a") (this.canvas as any).requestPaint(); else this.draw?.(); }

  async setup() {
    await null; // children upgrade after the stage connects
    const want = this.getAttribute("tier") as Tier | null;
    if (matchMedia("(prefers-reduced-transparency: reduce), (prefers-contrast: more)").matches || this.closest("[data-transparency=reduced], [data-contrast=more]")) return;
    const kids = [...this.children].filter((k) => k.matches("[data-content]") || (!k.matches(".glass") && !k.querySelector(".glass"))) as HTMLElement[];
    const media = kids.length === 1 && /^(IMG|CANVAS|VIDEO)$/.test(kids[0]!.tagName) ? kids[0]! : null;
    const hic = typeof GPUQueue !== "undefined" && "drawElementImageToTexture" in GPUQueue.prototype;
    const tier: Tier = want ?? (media && navigator.gpu ? "m" : hic ? "a" : "c"); // one media child: direct upload beats a DOM capture
    if (tier === "c") return this.fallback();
    const g = await device();
    if (!g) return this.fallback();
    if (tier === "m" && !media) return this.fallback();
    this.tier = tier; stats.tier = tier;
    const { dev, ts } = g;
    const canvas = (this.canvas = document.createElement("canvas"));
    canvas.className = "lg-gpu" + (tier === "m" ? " lg-over" : "");
    if (tier === "a") {
      canvas.setAttribute("content", "drawable");
      const wrap = (this.content = document.createElement("div"));
      wrap.setAttribute("drawable", "");
      wrap.append(...kids);
      canvas.append(wrap);
      this.prepend(canvas);
    } else {
      media!.after(canvas);
      if (media instanceof HTMLImageElement) await media.decode();
    }
    const fmt = navigator.gpu.getPreferredCanvasFormat();
    const ctx = canvas.getContext("webgpu")!;
    // Configure only at a non-zero size: Firefox fails configure with "Dimension X is zero" when the canvas is 0 wide or high
    // (stage not laid out yet) and the glass stays blank. frame() configures on the first non-zero size and after a zero one.
    let configured = false;
    const mod = dev.createShaderModule({ code: wgsl() });
    const V = GPUShaderStage.VERTEX | GPUShaderStage.FRAGMENT;
    const bgl = dev.createBindGroupLayout({ entries: [
      { binding: 0, visibility: V, buffer: { type: "read-only-storage" } },
      { binding: 1, visibility: GPUShaderStage.FRAGMENT, texture: {} },
      { binding: 2, visibility: GPUShaderStage.FRAGMENT, sampler: {} },
      { binding: 3, visibility: V, buffer: {} },
      { binding: 4, visibility: GPUShaderStage.FRAGMENT, texture: {} },
    ] });
    const layout = dev.createPipelineLayout({ bindGroupLayouts: [bgl] });
    const blend: GPUBlendState = { color: { srcFactor: "one", dstFactor: "one-minus-src-alpha" }, alpha: { srcFactor: "one", dstFactor: "one-minus-src-alpha" } };
    const pipe = (vs: string, fs: string, format: GPUTextureFormat, b?: GPUBlendState) => dev.createRenderPipeline({ layout,
      vertex: { module: mod, entryPoint: vs }, fragment: { module: mod, entryPoint: fs, targets: [{ format, blend: b }] }, primitive: { topology: "triangle-strip" } });
    const pGlass = pipe("vs_glass", "fs_glass", fmt, blend);
    const pCopy = tier === "a" ? pipe("vs_full", "fs_copy", fmt) : null;
    const pDown = pipe("vs_full", "fs_down", "rgba8unorm");
    const pPad = pipe("vs_full", "fs_pad", "rgba8unorm");
    const pBlurH = pipe("vs_blur", "fs_blurH", "rgba8unorm"), pBlurV = pipe("vs_blur", "fs_blurV", "rgba8unorm");
    const dummy = dev.createTexture({ size: [1, 1], format: "rgba8unorm", usage: GPUTextureUsage.TEXTURE_BINDING }).createView();
    const sampler = dev.createSampler({ magFilter: "linear", minFilter: "linear", mipmapFilter: "linear", addressModeU: "clamp-to-edge", addressModeV: "clamp-to-edge" });
    const viewBuf = dev.createBuffer({ size: 16, usage: GPUBufferUsage.UNIFORM | GPUBufferUsage.COPY_DST });
    let glassBuf = dev.createBuffer({ size: FLOATS * 4 * 8, usage: GPUBufferUsage.STORAGE | GPUBufferUsage.COPY_DST });
    let floats = new Float32Array(FLOATS * 8);
    const qs = ts ? dev.createQuerySet({ type: "timestamp", count: 3 }) : null;
    const qRes = ts ? dev.createBuffer({ size: 24, usage: GPUBufferUsage.QUERY_RESOLVE | GPUBufferUsage.COPY_SRC }) : null;
    const qRead = ts ? dev.createBuffer({ size: 24, usage: GPUBufferUsage.COPY_DST | GPUBufferUsage.MAP_READ }) : null;
    let qBusy = false;

    // raw: the content (tier A: canvas-sized, refilled each paint; tier M: the media, once). tex: raw padded to a multiple
    // of 2^8 texels (edges repeated), with its mips. Without the padding a mip level of a size that is not a multiple of
    // 2^level covers less than the content, and the frost read at that level is scaled toward the top-left (4.5% at level 6).
    const PAD = 256;
    let tex: GPUTexture | null = null, raw: GPUTexture | null = null, levels = 1, W = 0, H = 0, Wp = 1, Hp = 1;
    let bgMain: GPUBindGroup, bgRaw: GPUBindGroup, bgDown: GPUBindGroup[] = [], levelViews: GPUTextureView[] = [];
    let tmpB: GPUTexture | null = null, broadB: GPUTexture | null = null, bgBlurH: GPUBindGroup, bgBlurV: GPUBindGroup;
    const bg = (v: GPUTextureView, b4: GPUTextureView = dummy) => dev.createBindGroup({ layout: bgl, entries: [
      { binding: 0, resource: { buffer: glassBuf } }, { binding: 1, resource: v }, { binding: 2, resource: sampler }, { binding: 3, resource: { buffer: viewBuf } }, { binding: 4, resource: b4 }] });
    const makeTex = (w: number, h: number) => {
      tex?.destroy(); raw?.destroy();
      Wp = Math.ceil(w / PAD) * PAD; Hp = Math.ceil(h / PAD) * PAD;
      levels = Math.floor(Math.log2(Math.max(Wp, Hp))) + 1;
      const usage = GPUTextureUsage.COPY_DST | GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.TEXTURE_BINDING;
      raw = dev.createTexture({ size: [w, h], format: "rgba8unorm", usage });
      tex = dev.createTexture({ size: [Wp, Hp], mipLevelCount: levels, format: "rgba8unorm", usage });
      levelViews = [...Array(levels)].map((_, i) => tex!.createView({ baseMipLevel: i, mipLevelCount: 1 }));
      tmpB?.destroy(); broadB?.destroy();
      tmpB = dev.createTexture({ size: [Wp >> 3, Hp >> 3], format: "rgba8unorm", usage });
      broadB = dev.createTexture({ size: [Wp >> 3, Hp >> 3], format: "rgba8unorm", usage });
      bgDown = levelViews.slice(0, -1).map((v) => bg(v));
      bgRaw = bg(raw.createView());
      bgMain = bg(tex.createView(), broadB.createView());
      bgBlurH = bg(levelViews[3]!); bgBlurV = bg(tmpB.createView());
    };
    let region = [0, 0, 1e9, 1e9], mipped = [0, 0, 0, 0], lastBlur = "", top = 1, mippedTop = 0; // top: the coarsest mip level any glass reads
    const mips = (enc: GPUCommandEncoder, first: boolean) => {
      for (let i = 1; i <= top; i++) {
        const lw = Math.max(1, Wp >> i), lh = Math.max(1, Hp >> i);
        const x0 = Math.max(0, Math.floor(region[0]! / 2 ** i)), y0 = Math.max(0, Math.floor(region[1]! / 2 ** i));
        const x1 = Math.min(lw, Math.ceil(region[2]! / 2 ** i) + 1), y1 = Math.min(lh, Math.ceil(region[3]! / 2 ** i) + 1);
        if (x1 <= x0 || y1 <= y0) continue;
        const p = enc.beginRenderPass({ colorAttachments: [{ view: levelViews[i]!, loadOp: "load", storeOp: "store" }],
          ...(qs && first && i === 1 ? { timestampWrites: { querySet: qs, beginningOfPassWriteIndex: 1 } } : {}) });
        p.setPipeline(pDown); p.setBindGroup(0, bgDown[i - 1]!); p.setScissorRect(x0, y0, x1 - x0, y1 - y0); p.draw(4); p.end();
      }
    };

    let pending = false; // content change seen while the stage had zero size
    const frame = (contentChanged: boolean) => {
      const t0 = performance.now();
      const d = devicePixelRatio || 1;
      const cw = Math.round(this.clientWidth * d), ch = Math.round(this.clientHeight * d);
      if (!cw || !ch) { pending ||= contentChanged; configured = false; return; } // the ResizeObserver draws again at a real size
      contentChanged ||= pending; pending = false;
      if (canvas.width !== cw || canvas.height !== ch) { canvas.width = cw; canvas.height = ch; }
      if (!configured) { ctx.configure({ device: dev, format: fmt, alphaMode: "premultiplied" }); configured = true; }
      const gl = this.glasses();
      for (const g of gl) if (!g.dataset.tier) { g.dataset.tier = tier; g.style.boxShadow = shadowCss(look(g)); }
      if (tier === "a" && (W !== cw || H !== ch)) { W = cw; H = ch; makeTex(W, H); contentChanged = true; }
      if (gl.length * FLOATS > floats.length) {
        floats = new Float32Array(gl.length * FLOATS * 2);
        glassBuf.destroy(); glassBuf = dev.createBuffer({ size: floats.byteLength, usage: GPUBufferUsage.STORAGE | GPUBufferUsage.COPY_DST });
        makeTex(W, H); contentChanged = true;
      }
      const sr = this.getBoundingClientRect();
      region = [1e9, 1e9, -1e9, -1e9];
      const blurs: number[][] = [];
      const k = tier === "a" ? 1 : W / (this.clientWidth * d); // texels per canvas px (tier M media may be finer or coarser)
      gl.forEach((el, i) => {
        const r = el.getBoundingClientRect(), dy = this.dy; // the content under the glass is dy below where it was drawn
        // Mips are needed only under the glass, plus the bend and the frost footprint (2^level texels).
        const lk = look(el), m = (reach(lk.P) + frostReach(lk.P, lk.variant)) * d;
        region = [Math.min(region[0]!, ((r.left - sr.left) * d - m) * k), Math.min(region[1]!, ((r.top - sr.top + dy) * d - m) * k), Math.max(region[2]!, ((r.right - sr.left) * d + m) * k), Math.max(region[3]!, ((r.bottom - sr.top + dy) * d + m) * k)];
        // map: uv = (origin + point) / span, in canvas px; the content spans the stage (A) or the media box (M), and
        // the padded texture is Wp / W times wider than the content.
        const ox = (r.left - sr.left) * d, oy = (r.top - sr.top + dy) * d;
        glassFloats(floats, i * FLOATS, r.left - sr.left, r.top - sr.top, lk, d,
          [ox, oy, cw * Wp / W, ch * Hp / H], Math.log2(k));
        const sb = floats[i * FLOATS + SB]!; // broad sigma px, > 0 when the glass has a broad lobe
        // The glass reads the broad lobe only inside its own outline (+ the outside line, + 2 texels of filtering);
        // the H pass also fills 3 sigma above and below for the V taps.
        if (sb > 0) { const e = 1.5 * d + 2 + 16 / k; blurs.push([i, sb, ((ox - e) * k) / 8, ((oy - e) * k) / 8, ((ox + r.width * d + e) * k) / 8, ((oy + r.height * d + e) * k) / 8, 3 * Math.max(sb / 8, 0.5)]); } // V tap reach in level-3 texels, as blur1 computes it
      });
      // media() reads levels floor(l - 1) and the next one (l = finest + frost level); the broad lobe reads level 3.
      top = 1;
      for (let i = 0; i < gl.length; i++) { const o = i * FLOATS; top = Math.max(top, Math.ceil(floats[o + 10]! + Math.max(floats[o + 8]!, floats[o + 44]!) - 1), floats[o + SB]! > 0 ? 3 : 0); }
      top = Math.min(top, levels - 1);
      dev.queue.writeBuffer(glassBuf, 0, floats, 0, gl.length * FLOATS);
      dev.queue.writeBuffer(viewBuf, 0, new Float32Array([cw, ch, 0, 0]));
      const timed = qs && !qBusy;
      if (timed) { const e = dev.createCommandEncoder(); const p = e.beginRenderPass({ colorAttachments: [{ view: levelViews[levels - 1]!, loadOp: "load", storeOp: "store" }], timestampWrites: { querySet: qs!, endOfPassWriteIndex: 0 } }); p.end(); dev.queue.submit([e.finish()]); }
      let tc = 0;
      if (tier === "a" && contentChanged) {
        const c0 = performance.now();
        (dev.queue as any).drawElementImageToTexture({ source: this.content }, { texture: raw });
        tc = performance.now() - c0;
        (canvas as any).updateElementGeometry?.(this.content, new DOMMatrix());
      }
      const enc = dev.createCommandEncoder();
      // Mips under the glass: all of them when the content changed, else only if the glass left the mipped area.
      const inside = top <= mippedTop && region[0]! >= mipped[0]! && region[1]! >= mipped[1]! && region[2]! <= mipped[2]! && region[3]! <= mipped[3]!;
      const doMips = (contentChanged || !inside) && !(LG_STATS && location.search.includes("nomips"));
      if (contentChanged || doMips) { // level 0 under the mipped area (all of it when the glass left the mipped area)
        const all = !contentChanged; const x0 = all ? 0 : Math.max(0, Math.floor(region[0]!) - 16), y0 = all ? 0 : Math.max(0, Math.floor(region[1]!) - 16);
        const x1 = all ? Wp : Math.min(Wp, Math.ceil(region[2]!) + 16), y1 = all ? Hp : Math.min(Hp, Math.ceil(region[3]!) + 16);
        if (x1 > x0 && y1 > y0) {
          const p = enc.beginRenderPass({ colorAttachments: [{ view: levelViews[0]!, loadOp: "load", storeOp: "store" }] });
          p.setPipeline(pPad); p.setBindGroup(0, bgRaw); p.setScissorRect(x0, y0, x1 - x0, y1 - y0); p.draw(4); p.end();
        }
      }
      if (doMips) { if (!contentChanged) region = [-1e9, -1e9, 1e9, 1e9]; mipped = region.slice(); mippedTop = top; mips(enc, !!timed); } // full redo covers any region, also one that starts left of / above the texture (glass near the edge)
      // Broad lobe at 1/8 res: one H pass (level 3 -> tmp) and one V pass (tmp -> broad), a scissored draw per glass.
      // Skipped when neither the page nor any blur rect changed: broadB still holds the result.
      const rects = blurs.map(([i, sb, a, b, c, e, v]) => [i!, sb!, Math.max(0, Math.floor(a!)), Math.max(0, Math.floor(b!)), Math.min(Wp >> 3, Math.ceil(c!)), Math.min(Hp >> 3, Math.ceil(e!)), Math.ceil(v!)]).filter((q) => q[4]! > q[2]! && q[5]! > q[3]!);
      const blurKey = rects.join(";"), doBlur = rects.length > 0 && (contentChanged || doMips || blurKey !== lastBlur);
      const hv = stats.hv; if (LG_STATS) hv.paints++;
      if (doBlur) { // why the H/V frost passes ran (perf: static redraws should not count here)
        if (LG_STATS) { hv.runs++; if (contentChanged) hv.content++; else if (doMips) hv.mips++; else { hv.key++; hv.lastKey = lastBlur + " -> " + blurKey; } }
        lastBlur = blurKey;
        // One H+V pair per broad sigma: tmp is shared, so a glass with another sigma must not overwrite rows a V pass still reads.
        [...new Set(rects.map((q) => q[1]))].forEach((sb, gi) => [[tmpB!, pBlurH, bgBlurH], [broadB!, pBlurV, bgBlurV]].forEach(([t, pl, g], j) => {
          const p = enc.beginRenderPass({ colorAttachments: [{ view: (t as GPUTexture).createView(), loadOp: "load", storeOp: "store" }],
            ...(timed && !doMips && gi === 0 && j === 0 ? { timestampWrites: { querySet: qs!, beginningOfPassWriteIndex: 1 } } : {}) });
          p.setPipeline(pl as GPURenderPipeline); p.setBindGroup(0, g as GPUBindGroup);
          for (const [i, s2, x0, y0, x1, y1, v] of rects) {
            if (s2 !== sb) continue;
            const ya = j === 0 ? Math.max(0, y0! - v!) : y0!, yb = j === 0 ? Math.min(Hp >> 3, y1! + v!) : y1!;
            p.setScissorRect(x0!, ya, x1! - x0!, yb - ya); p.draw(4, 1, 0, i!);
          }
          p.end();
        }));
      }
      const pass = enc.beginRenderPass({
        colorAttachments: [{ view: ctx.getCurrentTexture().createView(), loadOp: "clear", storeOp: "store", clearValue: [0, 0, 0, 0] }],
        ...(timed ? { timestampWrites: { querySet: qs!, ...(doMips || doBlur ? {} : { beginningOfPassWriteIndex: 1 }), endOfPassWriteIndex: 2 } } : {}),
      });
      const skip = LG_STATS ? new URLSearchParams(location.search).get("skip") || "" : "";
      if (pCopy && !skip.includes("copy")) { pass.setBindGroup(0, bgRaw); pass.setPipeline(pCopy); pass.draw(4); }
      pass.setBindGroup(0, bgMain);
      if (!skip.includes("glass")) { pass.setPipeline(pGlass); pass.draw(4, gl.length); }
      pass.end();
      if (timed) { enc.resolveQuerySet(qs!, 0, 3, qRes!, 0); enc.copyBufferToBuffer(qRes!, 0, qRead!, 0, 24); }
      dev.queue.submit([enc.finish()]);
      if (timed) {
        qBusy = true;
        qRead!.mapAsync(GPUMapMode.READ).then(() => {
          const t = new BigInt64Array(qRead!.getMappedRange().slice(0));
          qRead!.unmap(); qBusy = false;
          stats.gpu.push(Number(t[2]! - t[1]!) / 1e6);
          if (contentChanged) stats.copy.push(Number(t[1]! - t[0]!) / 1e6);
        });
      }
      if (LG_STATS) {
        stats.frames.push(t0); stats.paints++;
        stats.cpu.push(performance.now() - t0); // main thread, incl. the copy call
        if (tc) (stats as any).copyCall = ((stats as any).copyCall || []).concat(tc).slice(-600);
        for (const k of ["frames", "cpu", "gpu", "copy"] as const) if (stats[k].length > 2000) stats[k].splice(0, 1000);
      }
    };

    if (tier === "m") {
      const m = media as HTMLImageElement;
      if (m instanceof HTMLVideoElement && m.readyState < 2) await new Promise((r) => m.addEventListener("loadeddata", r, { once: true }));
      W = m.naturalWidth || (m as any).videoWidth || (m as any).width; H = m.naturalHeight || (m as any).videoHeight || (m as any).height;
      makeTex(W, H);
      // Safari rejects an <img> source here ("External image state is not valid"), and iOS uploads a data: SVG wrong even as an
      // ImageBitmap (grey gradient). Drawing the decoded image into a W x H canvas first works everywhere.
      const up = (img: HTMLImageElement) => { const c = document.createElement("canvas"); c.width = W; c.height = H; c.getContext("2d")!.drawImage(img, 0, 0, W, H); return c; };
      dev.queue.copyExternalImageToTexture({ source: m instanceof HTMLImageElement ? up(m) : m }, { texture: raw! }, [W, H]);
      let first = true;
      this.draw = () => { frame(first); first = false; };
      // A <canvas> content redrawn by the page (same size): upload it again and redo the mips.
      this.refresh = () => { dev.queue.copyExternalImageToTexture({ source: m }, { texture: raw! }, [W, H]); frame(true); };
      if (m instanceof HTMLVideoElement) { const f = () => { this.refresh!(); m.requestVideoFrameCallback(f); }; m.requestVideoFrameCallback(f); } // each new video frame
      new ResizeObserver(() => this.draw!()).observe(this);
      this.draw();
    } else {
      let ours = false;
      this.draw = () => { ours = true; (canvas as any).requestPaint(); };
      // Every paint the content may have changed: Chrome fires paint for drawable changes, or after requestPaint.
      // a redraw from the texture it has; a new size needs a paint (the copy is made only in onpaint)
      this.redraw = () => { const d = devicePixelRatio || 1; if (W && !pending && W === Math.round(this.clientWidth * d) && H === Math.round(this.clientHeight * d)) frame(false); else this.draw!(); };
      (canvas as any).onpaint = (ev: any) => { const changed = !ours || (ev?.changedElements?.length ?? 1) > 0; ours = false; frame(changed || this.hasAttribute("always-copy")); };
      (canvas as any).requestPaint();
    }
  }
}

customElements.define(HOST, GlassHost);

export function report(n = 300) {
  const q = (a: number[], p: number) => { const s = a.slice(-n).sort((x, y) => x - y); return s.length ? +s[Math.min(s.length - 1, Math.floor(p * s.length))]!.toFixed(3) : null; };
  const f = stats.frames.slice(-n), dt = f.slice(1).map((t, i) => t - f[i]!);
  return { tier: stats.tier, err: stats.err, paints: stats.paints, frame_p50: q(dt, 0.5), frame_p95: q(dt, 0.95), cpu_p50: q(stats.cpu, 0.5), cpu_p95: q(stats.cpu, 0.95),
    gpu_p50: q(stats.gpu, 0.5), gpu_p95: q(stats.gpu, 0.95), copy_gpu_p50: q(stats.copy, 0.5), copy_call_p50: q((stats as any).copyCall || [], 0.5), n: dt.length };
}
if (LG_STATS) (globalThis as any).LG.report = report;
