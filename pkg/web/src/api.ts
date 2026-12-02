// The harness's API as the page calls it. The key goes in a header of each
// call and is kept in this origin's storage: no cookie holds it.

import { path, paths, type Conf, type Notice } from "./api.gen"

export type Project = { id: string; name: string; orchestrator: string; status: string; line: string; color?: string; monogram?: string; updated: string; counter: number; working: boolean }
export type Model = { id: string; name: string; provider: string; config: Conf; settings?: { name: string; values: { name: string; params: Record<string, unknown> }[] }[] }
export type Key = { name: string; created?: string; used?: string; self?: boolean; harness?: boolean }
export type Rec = { n: number; kind: string; id: string; len: number; type?: string; via?: string; source?: string; for?: string; time: string; body: Uint8Array }

const saved = "mainplane-key"

export const key = () => localStorage.getItem(saved) ?? ""

// login keeps the secret of a key however it was pasted: alone, or inside
// the token the CLI logs in with, mp_key_<harness>.<secret>@<url>.
export function login(k: string) {
  localStorage.setItem(saved, k.trim().replace(/^mp_key_[^.]*\./, "").replace(/@.*$/, ""))
}

export function logout(refused = false) {
  localStorage.removeItem(saved)
  if (refused) sessionStorage.setItem("refused", "1")
  location.reload()
}

// refused asks again after a moment: one 401, say while the harness restarts, must not end a login.
const refused = async () => {
  await new Promise(t => setTimeout(t, 2000))
  const s = (await fetch("/", { headers: { Authorization: "Bearer " + key() }, cache: "no-cache" }).catch(() => null))?.status
  return s === 401 || s === 429 // 429: turned away for refused keys
}

type Options = { method?: string; json?: unknown; text?: string; form?: FormData; body?: BodyInit; signal?: AbortSignal }

// A harness about to restart for an update says so first: each answer then
// carries the notice. It is kept in this browser while the harness is away,
// shown at the top of the page, and the first answer without it ends it: on
// the notice's from, the update failed. An answer with no version is a
// proxy's, not the harness's. While a notice is held a GET that finds no
// harness waits for it, so the page comes back by itself.
const noticeKey = "mainplane-updating", longUpdate = 10 // minutes, as api.UpdatingLong
let held: Notice | null = JSON.parse(localStorage.getItem(noticeKey) ?? "null")
const bar = h("div", { className: "status-line updating", role: "status", hidden: true })
let ticking = 0
function drawNotice(failed: Notice | null = null) {
  clearInterval(ticking)
  if (!document.body.contains(bar)) document.body.append(bar)
  bar.hidden = !held && !failed
  if (failed) {
    bar.className = "status-line updating danger"
    bar.replaceChildren(icon("error"), h("div", { className: "body" }, h("b", null, `The update to ${failed.to} failed.`), ` Mainplane is back on ${failed.from}.`),
      h("button", { className: "btn icon ghost sm", ariaLabel: "Dismiss", onclick: () => (bar.hidden = true) }, icon("close")))
  } else if (held) {
    const u = held, m = Math.floor((Date.now() - Date.parse(u.since)) / 6e4), long = m >= longUpdate
    bar.className = `status-line updating${long ? " warning" : ""}`
    bar.replaceChildren(long ? icon("warning") : h("span", { className: "spinner" }), h("div", { className: "body" }, h("b", null, `Mainplane is updating to ${u.to}`), `, started ${m > 0 ? m + " min ago" : "less than a minute ago"}.`, ...(long ? [" This is taking longer than expected."] : [])))
    ticking = +setInterval(drawNotice, 15e3)
  }
}
const hold = (u: Notice | null) => {
  held = u
  if (u) localStorage.setItem(noticeKey, JSON.stringify(u))
  else localStorage.removeItem(noticeKey)
}
function heard(r: Response) {
  const v = r.headers.get("Mainplane-Version")
  if (!v) return
  const u = r.headers.get("Mainplane-Updating")
  if (u) {
    if (JSON.stringify(held) !== u) (hold(JSON.parse(u)), drawNotice())
    return
  }
  const was = held
  if (!was) return
  hold(null)
  drawNotice(v === was.from ? was : null)
}
if (held) drawNotice() // a page opened while the harness is away
// One call stays open on the harness while the page is seen, so the page hears
// of an update whatever is in view: a chat out of view follows nothing.
const sleep = (ms: number) => new Promise(t => setTimeout(t, ms))
void (async () => {
  for (;;) {
    while (document.visibilityState !== "visible") await new Promise(go => document.addEventListener("visibilitychange", go, { once: true }))
    await (key() ? api(paths.Root + "?wait=60s").catch(() => sleep(5000)) : sleep(5000))
  }
})()
// away is an answer that is not the harness's: a network error, or a proxy's 52x for a harness it lost.
const away = (r: Response | null) => !r || (r.status >= 502 && r.status <= 530 && !r.headers.get("Mainplane-Version"))

// api is one call. An answer that is not a success is thrown as its text,
// and a refused key ends the login.
export async function api(path: string, o: Options = {}): Promise<Response> {
  const method = o.method ?? (o.json !== undefined || o.text !== undefined || o.form ? "POST" : "GET")
  const call = () => fetch(path, {
    method,
    headers: { Authorization: "Bearer " + key(), ...(o.text !== undefined && { "Content-Type": "text/plain" }) },
    body: o.json !== undefined ? JSON.stringify(o.json) : (o.form ?? o.text ?? o.body),
    signal: o.signal,
    cache: "no-cache", // a file of a store is asked for again and answered 304 while it is the same
  })
  let r = await call().catch(err => { if (!held || method !== "GET" || o.signal?.aborted) throw err; return null })
  while (held && method === "GET" && away(r)) {
    await sleep(3000)
    r = await call().catch(err => { if (o.signal?.aborted) throw err; return null })
  }
  if (!r) throw new Error("the harness does not answer") // the notice ended while this call waited
  heard(r)
  if (r.status === 401 && await refused()) logout(true)
  // A proxy's error page (Cloudflare's 413) is HTML: its status says more than its markup.
  if (!r.ok) throw new Error((!r.headers.get("Content-Type")?.startsWith("text/html") && (await r.text()).trim()) || `${r.status} ${r.statusText}`.trim())
  return r
}

export const get = async <T>(path: string, signal?: AbortSignal) => (await api(path, { signal })).json() as Promise<T>

// records is a session's records the query asks for: after=, before=, tail=, bodies=.
export const records = async (session: string, query: string, signal?: AbortSignal) => decode(await api(`${path(paths.SessionRecords, session)}?${query}`, { signal }))

// decode is the records of an answer. Each is a line of JSON, then len bytes of body, then a newline.
export async function decode(r: Response): Promise<Rec[]> {
  const buf = new Uint8Array(await r.arrayBuffer()), out: Rec[] = []
  for (let i = 0; i < buf.length; ) {
    const end = buf.indexOf(10, i)
    const head = JSON.parse(text(buf.subarray(i, end)))
    out.push({ ...head, body: buf.subarray(end + 1, end + 1 + head.len) })
    i = end + head.len + 2
  }
  return out
}

export const text = (b: Uint8Array) => new TextDecoder().decode(b)

// named is a file's name that a dashboard gave: it must not walk out of the store.
export function named(name: unknown): string {
  if (typeof name !== "string" || !/^[\w.-]+(\/[\w.-]+)*$/.test(name) || name.split("/").some(s => s === "." || s === "..")) throw new Error(`file name "${name}"`)
  return name
}

// file is one file of a project's store. Four are read at once at most: a
// dashboard of a thousand cards asks for all of them together.
let free = 4
const queue: (() => void)[] = []
export async function file(project: string, name: string, signal?: AbortSignal): Promise<ArrayBuffer> {
  named(name)
  if (free > 0) free--
  else await new Promise<void>(go => queue.push(go))
  try {
    return await (await api(`/projects/${project}/files/${name}`, { signal })).arrayBuffer()
  } finally {
    const next = queue.shift()
    if (next) next()
    else free++
  }
}

// h is an element with its properties and children. Text is always a text
// node: nothing a model or a dashboard wrote is parsed as HTML.
export function h<K extends keyof HTMLElementTagNameMap>(tag: K, props?: Partial<HTMLElementTagNameMap[K]> | null, ...kids: (Node | string)[]): HTMLElementTagNameMap[K] {
  const e = Object.assign(document.createElement(tag), props)
  e.append(...kids)
  return e
}

// acted tells the page that the user did something an answer may follow:
// the list of projects is read again, and a chat looks for its next records.
export const acted = () => dispatchEvent(new Event("acted"))

// icon is a design-system icon by name.
export function icon(name: string) {
  const i = document.createElement("mp-icon")
  i.setAttribute("name", name)
  return i
}

// initials stand for a name in an avatar.
export const initials = (name: string) => name.split(/\s+/).filter(Boolean).slice(0, 2).map(w => w[0].toUpperCase()).join("") || "?"

// avatarColors are the palette tokens of pkg/design/tokens.json, in picker order.
export const avatarColors = ["slate", "sky", "indigo", "sage", "ochre", "terracotta", "rose", "plum"] as const
export type AvatarColor = (typeof avatarColors)[number]

// avatarColor is a project's saved color, or a steady one picked from its id.
export function avatarColor(p: Pick<Project, "id" | "color">): AvatarColor {
  if (p.color && (avatarColors as readonly string[]).includes(p.color)) return p.color as AvatarColor
  let hash = 0
  for (let i = 0; i < p.id.length; i++) hash = (hash * 31 + p.id.charCodeAt(i)) >>> 0
  return avatarColors[hash % avatarColors.length]
}

// avatar is the round monogram badge for a project.
export function avatar(p: Pick<Project, "id" | "name" | "color" | "monogram">): HTMLElement {
  const el = h("span", { className: "avatar" }, p.monogram || initials(p.name))
  el.dataset.color = avatarColor(p)
  return el
}

// saveAvatar stores a project's custom color and monogram (empty resets each to its default).
export const saveAvatar = async (id: string, color: string, monogram: string) =>
  (await api(`/projects/${id}/avatar`, { method: "PUT", json: { color, monogram } })).json() as Promise<Project>
