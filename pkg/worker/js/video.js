// Video for the read tool: JPEG grids of frames, each tile under a strip with
// the time of its frame. ffmpeg does the work; it is fetched on first use.
//
//   const video = await import("<scratch>/js/video.js")
//   await video.info(file)        // {duration, width, height, fps, audio}
//   await video.grid(file, {start, end, fps, width, cols, crop, out})
//   await video.ffmpeg()          // the ffmpeg path, for anything else
//
// grid samples one frame every 1/fps seconds (default 1) from start to end
// (default the whole video), scales each to width px (default 192), after a
// crop "w:h:x:y" in source pixels if given, and tiles them cols wide (default
// 8), up to 6 rows per image. It returns a line that says the layout, then
// the image paths, in out (default <scratch>/video).
import fs from "node:fs"
import path from "node:path"
import { inflateRawSync } from "node:zlib"

const here = import.meta.dir
// ffmpeg builds from the imageio-ffmpeg wheels on PyPI, whose files never
// change. A bump changes the version and every sum below, from PyPI's JSON.
const wheels = "https://files.pythonhosted.org/packages/py3/i/imageio-ffmpeg/imageio_ffmpeg-0.8.2-py3-none-"
const builds = {
  "linux/x64": ["manylinux_2_28_x86_64.whl", "4749aa8d7c46c0c194373e97d0dba0b8cee66cd1c4fcea84a91ac37d46f79dc1"],
  "linux/arm64": ["manylinux_2_28_aarch64.whl", "adc2265a001ea60b92b11898c01e47a4d1f3ff8443d7d5992c8e907dbfe8da92"],
  "darwin/x64": ["macosx_10_13_x86_64.whl", "f9cbd6416cf0238f0e94167d91b3326b22d4588eeae1fd788c2e7cac9fc0c7c5"],
  "darwin/arm64": ["macosx_12_0_arm64.whl", "113f7c0b6ea4bbc67005ddb0d8b63ed27a35b01c13c79ea9c459442f627aa4f3"],
  "win32/x64": ["win_amd64.whl", "c5d528e1daa9c17c71d7a600c31e1a0983ca739a20dd014159b2b7431b0b1ea7"],
  "win32/arm64": ["win_arm64.whl", "bfff5584740caa1e84375f53d3e7dc2dd12051d5c56e3bc3611c76c6e2300c76"],
}
const exe = path.join(here, process.platform === "win32" ? "ffmpeg-0.8.2.exe" : "ffmpeg-0.8.2")
// One image holds at most 8x6 tiles at the defaults, about 1550x800 px, which
// every provider takes whole. 300 frames is about 7 images.
const rows = 6, most = 300

export async function ffmpeg() {
  if (fs.existsSync(exe)) return exe
  const build = builds[`${process.platform}/${process.arch}`]
  if (!build) throw new Error(`video: no ffmpeg build for ${process.platform}/${process.arch}`)
  const url = wheels + build[0]
  const res = await fetch(url)
  if (!res.ok) throw new Error(`GET ${url}: ${res.status}`)
  const zip = Buffer.from(await res.arrayBuffer())
  if (new Bun.CryptoHasher("sha256").update(zip).digest("hex") !== build[1]) throw new Error(`${url} does not match its sha256`)
  const tmp = `${exe}.${process.pid}`
  fs.writeFileSync(tmp, unzip(zip, (name) => /\/binaries\/ffmpeg[^/]*$/.test(name)), { mode: 0o755 })
  fs.renameSync(tmp, exe)
  return exe
}

// unzip is the first file in a zip whose name passes want.
function unzip(zip, want) {
  const end = zip.lastIndexOf(Buffer.from("PK\x05\x06"))
  for (let p = zip.readUInt32LE(end + 16), i = zip.readUInt16LE(end + 10); i > 0; i--) {
    const nameLen = zip.readUInt16LE(p + 28), name = zip.toString("utf8", p + 46, p + 46 + nameLen)
    if (want(name)) {
      const local = zip.readUInt32LE(p + 42), size = zip.readUInt32LE(p + 20)
      const data = zip.subarray(local + 30 + zip.readUInt16LE(local + 26) + zip.readUInt16LE(local + 28)).subarray(0, size)
      return zip.readUInt16LE(p + 10) === 8 ? inflateRawSync(data) : data
    }
    p += 46 + nameLen + zip.readUInt16LE(p + 30) + zip.readUInt16LE(p + 32)
  }
  throw new Error("video: no ffmpeg in the wheel")
}

// run is ffmpeg's exit code and stderr. Its cwd is here, so the font is a
// plain relative name in a filter, with no drive letter to escape.
async function run(args) {
  const p = Bun.spawn([await ffmpeg(), "-nostdin", "-hide_banner", ...args], { cwd: here, stdin: "ignore", stdout: "ignore", stderr: "pipe" })
  const err = await new Response(p.stderr).text()
  return [await p.exited, err]
}

export async function info(file) {
  file = path.resolve(file)
  const [, err] = await run(["-i", file])
  const d = err.match(/Duration: (\d+):(\d+):([\d.]+)/), v = err.match(/Video: .*?, (\d+)x(\d+).*?, ([\d.]+) (?:fps|tbr)/)
  if (!d || !v) throw new Error(`video: ${file}: ${err.trim().split("\n").at(-1)}`)
  return { duration: +d[1] * 3600 + +d[2] * 60 + +d[3], width: +v[1], height: +v[2], fps: +v[3], audio: /Stream #.*: Audio:/.test(err) }
}

export async function grid(file, { start = 0, end, fps = 1, width = 192, cols = 8, crop, out = path.join(here, "..", "video") } = {}) {
  file = path.resolve(file)
  const { duration } = await info(file)
  end = Math.min(end ?? duration, duration)
  if (!(end > start)) throw new Error(`video: no frames from ${start} to ${end} s; the video is ${duration} s`)
  const n = Math.ceil((end - start) * fps - 1e-6)
  if (n > most) throw new Error(`video: ${n} frames requested; at most ${most}. Lower fps or shorten the range`)
  if (crop && !/^\d+:\d+:\d+:\d+$/.test(crop)) throw new Error(`video: crop is "w:h:x:y" in source pixels, not "${crop}"`)
  const t = `t+${start}`
  const vf = [
    // The first frame in each 1/fps s slot from start, so spacing never
    // drifts. The strip shows the frame's own time, which can be later than
    // its slot's start; showinfo logs one line per frame, to count them.
    `select='isnan(prev_selected_t)+gt(floor(t*${fps}+1e-6)\\,floor(prev_selected_t*${fps}+1e-6))'`,
    "showinfo",
    ...(crop ? [`crop=${crop}`] : []),
    `scale=${width}:-2:flags=area`,
    "pad=iw:ih+13:0:13:white",
    `drawtext=fontfile=video.ttf:fontsize=11:x=2:y=1:text='%{eif\\:floor(${t})\\:d}.%{eif\\:mod(floor((${t})*100)\\,100)\\:d\\:2}s'`,
    `tile=${cols}x${Math.min(rows, Math.ceil(n / cols))}:padding=2:color=white`,
  ].join(",")
  // The name is the same for the same call only, so a call never removes
  // the images of another.
  const key = Bun.hash(JSON.stringify([file, start, end, fps, width, cols, crop])).toString(16).slice(0, 8)
  const name = `${path.parse(file).name}-${start}-${end}-${key}-`, dir = path.resolve(out)
  fs.mkdirSync(dir, { recursive: true })
  const mine = () => fs.readdirSync(dir).filter((f) => f.startsWith(name) && /^\d\d\.jpg$/.test(f.slice(name.length))).sort()
  for (const f of mine()) fs.rmSync(path.join(dir, f))
  const [code, err] = await run(["-ss", `${start}`, "-t", `${end - start}`, "-i", file, "-vf", vf, "-fps_mode", "vfr", "-q:v", "3", path.join(dir, `${name}%02d.jpg`)])
  if (code) throw new Error(`video: ${err.trim().split("\n").at(-1)}`)
  const frames = err.match(/\] n:\s*\d+ pts:/g)?.length ?? 0
  if (!frames) throw new Error(`video: no frames from ${start} to ${end} s`)
  return [
    `${frames} frames at ${fps} fps from ${start} to ${end} s, ${cols} columns, up to ${cols * rows} tiles per image, ` +
      "left to right, then top to bottom, continuing across images. The strip above each tile is the time of its frame.",
    ...mine().map((f) => path.join(dir, f)),
  ].join("\n")
}
