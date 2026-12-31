// Settings: what is about the server, not one project. A window with its sections at the left and one page at the right;
// on a phone the sections are the first page, and the others slide over it. Each page has its own path, so the browser's
// history is the only one: the bar's arrows, a swipe and Escape move in it.

import { api, ask, h, icon, logout } from "./api"
import { paths } from "./api.gen"
import { type Page, actions, attempt, card, link, note, row, section } from "./page"
import { type Tile, tile } from "./icons"
import { type Host, providersPanel } from "./providers"
import { read, server, updating } from "./server"
import { addDevice, addWorker, device, devices, worker, workers } from "./machines"
import { rich } from "./rich"

const base = "/settings"
const path = (route: string) => base + (route && "/" + route)
const phone = () => matchMedia("(max-width: 700px)").matches
const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches
const trail = (): string[] => history.state?.trail ?? [] // the paths of Settings before this one in the history (main.ts)
const post = (json: object) => api(paths.Settings, { json })

const groups: [Tile, string][][] = [[["general", "General"]], [["providers", "Providers"], ["workers", "Workers"], ["devices", "Devices"]], [["instructions", "Instructions"], ["privacy", "Privacy"]]]

// pages is each page by its route. One with * has the name of its thing there, and is none when that is gone.
const pages: Record<string, (name: string) => Page | null> = {
  "": () => ({ title: "Settings", body: [] }), // a phone's first page: the sections, always in the window
  general, "general/update": update, providers, workers, "workers/add": addWorker, "workers/*": worker, devices, "devices/add": addDevice, "devices/*": device, instructions, privacy,
}
const above = (route: string) => route.slice(0, Math.max(0, route.lastIndexOf("/")))
// find is the page of a route, or the nearest one above it. A desktop has General for the first page.
function find(route: string): [string, Page] {
  if (!route && !phone()) route = "general"
  const page = (pages[route] ?? pages[route.replace(/[^/]+$/, "*")])?.(decodeURIComponent(route.split("/").pop()!))
  return page ? [route, page] : find(above(route))
}

function general(): Page {
  return { title: "General", card: true, body: [card(tile("general"), "General", "Updates, and how this server is reached."),
    ...section("", link("Update", "general/update", updating() ? "Updating…" : "", { icon: tile("update") })),
    ...section("", row("Version", bare(server.settings!.version.current)), row("Network", server.root!.name), row("Address", location.host)),
    ...section("", row("Log Out", "", { act: async () => { if (await ask("Log out of this device?", "", "Log Out")) logout() }, cls: "danger" }))] }
}

// update follows an update from the server's own words: it says how it goes until it restarts on the new version.
const bare = (version: string) => version.replace(/^v/, "")
let target = "" // the version an update was seen to go to
function update(): Page {
  const { current, latest, notes, update } = server.settings!.version
  if (updating()) target = update!.version
  if (target === current) location.reload() // the page of the new version
  const head = (version: string, sub: string, end: Element | string = "", cls = "") => row("Mainplane " + bare(version), end, { icon: tile("update"), sub, cls: "release " + cls })
  const button = (text: string, cls: string, act: () => Promise<unknown>) => {
    const b = h("button", { className: "btn " + cls, onclick: e => { b.disabled = true; attempt(() => act().finally(() => (b.disabled = false)))(e) } }, text)
    return b
  }
  const page = (...rows: HTMLElement[]): Page => ({ title: "Update", body: section("", ...rows) })
  if (updating()) {
    const line = head(target, server.lost ? "Restarting…" : "Downloading…")
    line.querySelector("small")!.before(h("div", { className: "progress", role: "progressbar", ariaLabel: "Update" }, h("i")))
    const p = page(line)
    p.body.push(note("This page reloads when Mainplane is back."))
    return p
  }
  if (!latest) return page(head(current, "Could not check for an update", button("Try Again", "", () => read("settings"))))
  if (latest === current) return page(head(current, "Up to date"))
  const failed = update?.error ?? (target && `Mainplane restarted on ${bare(current)}, not ${bare(target)}`)
  const text = h("div", { className: "rt" })
  text.innerHTML = notes ? rich(notes).html : "" // markdown escapes any HTML in the text
  return page(head(latest, failed || "Now on " + bare(current), button(failed ? "Try Again" : "Update Now", "filled", async () => { await post({ version: latest }); await read("settings") }), failed && "failed"),
    ...(notes ? [h("div", { className: "form-row notes" }, text)] : []))
}

let draft: string | null = null // instructions not saved yet: they outlive a look at another page
function instructions(): Page {
  const lines = () => server.settings!.prompt.lines.join("\n")
  let saved = lines() // unchanged, the default is not saved as the user's own: a later release's default still comes
  const save = h("button", { className: "btn filled" }, "Save"), reset = h("button", { className: "btn plain", hidden: !!server.settings!.prompt.default }, "Use the Default")
  const box = h("textarea", { className: "input", value: draft ?? saved, ariaLabel: "Instructions" })
  const see = () => { draft = box.value === saved ? null : box.value; save.disabled = draft === null; save.textContent = "Save" }
  see()
  box.oninput = see
  save.onclick = attempt(async () => {
    const text = box.value // what is sent: an edit while it goes stays unsaved
    await post({ prompt: { lines: text ? text.split("\n") : [] } })
    saved = text
    see()
    if (draft === null) save.textContent = "Saved"
    reset.hidden = false
    await read("settings")
  })
  reset.onclick = attempt(async () => {
    await post({ prompt: { default: true } })
    await read("settings")
    saved = box.value = lines()
    see()
    reset.hidden = true
  })
  return { title: "Instructions", card: true, kept: true, body: [card(tile("instructions"), "Instructions", "Every new session starts with them, after the system prompt."), ...section("", box), actions(reset, save)] }
}

// The words of sharing are the terminal app's (text b1).
function privacy(): Page {
  const u = server.settings!.data_sharing, blocked = u?.via === "DO_NOT_TRACK", on = !!u?.share && !blocked
  const sw = h("input", { type: "checkbox", className: "switch", role: "switch", defaultChecked: on, disabled: blocked })
  sw.onchange = attempt(async () => {
    try { await post({ data_sharing: { share: sw.checked, via: "web", text: "b1" } }) } catch (e) { sw.checked = !sw.checked; throw e }
    await read("settings")
  })
  return { title: "Privacy", card: true, body: [card(tile("privacy"), "Privacy", "What you share with Mainplane."),
    ...section("", row("Help Improve Mainplane", sw), ...(blocked ? [row("Turned Off By", "DO_NOT_TRACK")] : [])),
    note("Allow the use of your sessions to improve Mainplane and train AI models."), ...(on && u.at ? [note("On since " + new Date(u.at).toLocaleDateString() + ".")] : [])] }
}

// providers has the list of providers in it, whose sign-in covers the window.
function providers(): Page {
  const show: Host["show"] = (title, back, nodes, go) => {
    win.querySelector(".focus")?.remove()
    if (back) win.append(h("div", { className: "focus" }, h("header", null, h("button", { className: "btn icon ghost back", type: "button", ariaLabel: "Back to Providers", onclick: back }, icon("chevron-left")), h("h2", null, title)),
      h("div", { className: "body" }, h("div", { className: "providers" }, ...nodes, ...(go ? [actions(go)] : [])))))
  }
  const end = new AbortController(), panel = providersPanel({ show }, end.signal)
  addEventListener("view", () => { if (!panel.isConnected) { end.abort(); win.querySelector(".focus")?.remove() } }, { signal: end.signal })
  return { title: "Providers", card: true, kept: true, body: [card(tile("providers"), "Providers", "The subscriptions, API keys and model servers your agents run on."), panel] }
}

// ---- The window

const nav = h("nav", { className: "nav", ariaLabel: "Settings" })
const layers = h("div", { className: "layers" }), titles = h("div", { className: "titles" })
const back = h("button", { type: "button", ariaLabel: "Back", onclick: () => (!phone() && trail().length ? history.back() : now!.route ? up() : close()) }, icon("chevron-left"))
const forward = h("button", { type: "button", ariaLabel: "Forward", onclick: () => history.forward() }, icon("chevron-right"))
const bar = h("header", { className: "bar" }, h("div", { className: "arrows" }, back, forward), titles, h("button", { className: "btn icon ghost close", type: "button", ariaLabel: "Close", onclick: () => close() }, icon("close")))
const win = h("div", { className: "window", role: "dialog", ariaModal: "true", ariaLabel: "Settings", tabIndex: -1 }, nav, layers, bar)
const scrim = h("div", { className: "scrim settings", onclick: e => { if (e.target === scrim) close() } }, win)

// View is a page in the window: its layer, its title in the bar, and its markup as drawn, to know if a new one differs.
type View = { route: string; el: HTMLElement; title: HTMLElement; page: Page; drawn: string }
let now: View | null = null
const scrolled = new Map<string, number>() // how far down each page was left

function view(route: string, page: Page): View {
  const el = route ? h("div", { className: "leaf", role: "group", ariaLabel: page.title, tabIndex: -1 }, h("div", null, ...page.body)) : nav
  const v = { route, el, title: h("h2", null, page.title), page, drawn: el.outerHTML }
  el.onscroll = () => { scrolled.set(route, el.scrollTop); see(v) }
  return v
}
// see gives a title to the bar once its large one is under it, and the bar its edge.
function see(v: View) {
  const large = v.el.querySelector(v.route ? ".card > h1" : ".large")
  v.title.classList.toggle("shy", !!large && large.getBoundingClientRect().bottom > bar.getBoundingClientRect().bottom - 6)
  if (v === now) bar.classList.toggle("scrolled", v.el.scrollTop > 4)
}
function place(v: View, under = false) {
  if (v.el !== nav) under ? layers.prepend(v.el) : layers.append(v.el)
  titles.append(v.title)
  v.el.scrollTop = scrolled.get(v.route) ?? 0
  see(v)
}
const drop = (v: View) => { v.title.remove(); if (v.el !== nav) v.el.remove() }

let sections = "" // the sections as drawn
function drawNav(route: string) {
  const rows = [h("h1", { className: "large" }, "Settings"), ...groups.flatMap(g => section("", ...g.map(([name, label]) => link(label, name, "", { icon: tile(name) }))))]
  const drawn = rows.map(r => r.outerHTML).join("")
  if (drawn !== sections) nav.replaceChildren(...rows)
  sections = drawn
  for (const a of nav.querySelectorAll("a")) a.ariaCurrent = a.pathname === path(route.split("/")[0]) ? "page" : null
}

// show brings the page of the address in view. One deeper slides in over the last, one above it comes back from under it
// (moved: the browser has drawn that itself). On a desktop only within a section.
function show(moved = false) {
  const at = location.pathname.slice(base.length + 1)
  if (now?.page.kept && now.route === at) return drawNav(at)
  const [route, page] = find(at), was = now
  if (route !== at) history.replaceState(history.state, "", path(route))
  drawNav(route)
  if (was?.route === route) redraw(view(route, page))
  else {
    settle()
    const depth = (r: string) => r.split("/").filter(Boolean).length, over = !!was && depth(route) >= depth(was.route)
    if (!was || over) scrolled.delete(route)
    now = view(route, page)
    place(now, !over)
    if (was && !moved && (phone() || was.route.split("/")[0] === route.split("/")[0])) over ? slide(now, was, 1, 0) : slide(was, now, 0, 1)
    else { if (was) drop(was); arrive(was) }
  }
  back.disabled = !phone() && !trail().length && !route.includes("/")
  forward.disabled = history.length <= (history.state?.at ?? history.length)
}
// redraw puts a new drawing of the page in place of the old one, if it says something else.
function redraw(next: View) {
  if (next.drawn === now!.drawn) return
  settle()
  const all = (v: View) => [...v.el.querySelectorAll<HTMLElement>("a, button, input, textarea")], focused = all(now!).indexOf(document.activeElement as HTMLElement)
  drop(now!)
  place((now = next))
  all(now)[focused]?.focus({ preventScroll: true })
}
// arrive is a page come to rest after the page was. With the keys in use the focus goes to the row of the page was, or to the page.
let keyed = false
function arrive(was: View | null) {
  nav.inert = phone() && !!now!.route
  if (keyed && was && !nav.contains(document.activeElement)) (now!.el.querySelector<HTMLElement>(`a[href="${path(was.route)}"]`) ?? now!.el).focus({ preventScroll: true })
}

// poses are the styles of two layers and their titles with the top one x of its width to the right.
const poses = (top: View, below: View, x: number): [HTMLElement, Record<string, string>][] => {
  const shown = (v: View, part: number) => String(v.title.classList.contains("shy") ? 0 : Math.max(0, 2 * part - 1)) // one title goes before the other comes
  return [
    [top.el, { transform: `translateX(${x * 100}%)` }], [below.el, { transform: `translateX(${(x - 1) * 30}%)`, filter: `brightness(${0.9 + x * 0.1})` }],
    [top.title, { transform: `translateX(${x * 60}px)`, opacity: shown(top, 1 - x) }], [below.title, { transform: `translateX(${(x - 1) * 60}px)`, opacity: shown(below, x) }],
  ]
}
let settle = () => {} // ends the slide that runs
function slide(top: View, below: View, from: number, to: number) {
  const [was, next] = to ? [top, below] : [below, top]
  top.el.classList.add("over")
  was.el.inert = true
  next.el.inert = false
  const steps = [0, 0.25, 0.5, 0.75, 1].map(t => poses(top, below, from + (to - from) * t))
  const duration = still() ? 0 : Math.max(140, (phone() ? 400 : 320) * Math.abs(to - from))
  const moves = steps[0].map(([el], i) => el.animate(steps.map(s => s[i][1]), { duration, easing: "cubic-bezier(.19,.97,.35,1)", fill: "both" }))
  const end = settle = () => {
    settle = () => {}
    moves.forEach(m => m.cancel())
    for (const [el] of steps[0]) el.style.cssText = ""
    top.el.classList.remove("over")
    drop(was)
    arrive(was)
  }
  moves[0].onfinish = end
}

// A finger that goes right on a phone's page takes it off the one above it (iOS 26). From the edge of the screen it is the browser's.
layers.addEventListener("pointerdown", e => {
  if (!phone() || !now?.route || e.pointerType === "mouse" || e.clientX < 24 || (e.target as Element).closest("input, textarea, pre, .focus, .grip")) return
  const top = now, stop = new AbortController(), o = { signal: stop.signal }
  let below: View | null = null, x = 0, speed = 0, last = e.timeStamp
  const move = (m: PointerEvent) => {
    const dx = m.clientX - e.clientX, dy = Math.abs(m.clientY - e.clientY)
    if (!below) {
      if (now !== top || (dy > 10 && dy > Math.abs(dx))) return stop.abort()
      if (dx < 8 || dx < dy * 1.2) return
      settle()
      below = view(...find(above(top.route)))
      place(below, true)
      top.el.classList.add("over")
    }
    const to = Math.max(0, Math.min(1, (dx - 8) / layers.clientWidth))
    speed = 0.7 * speed + 0.3 * (to - x) / Math.max(1, m.timeStamp - last)
    x = to
    last = m.timeStamp
    for (const [el, style] of poses(top, below, x)) Object.assign(el.style, style)
  }
  const lift = () => {
    stop.abort()
    if (!below) return
    if (speed < 0.0006 && (x < 0.45 || speed < -0.0004)) return slide(top, below, x, 0)
    now = below
    slide(top, below, x, 1)
    up(below.route)
  }
  addEventListener("pointermove", move, o)
  addEventListener("pointerup", lift, o)
  addEventListener("pointercancel", lift, o)
})

// up goes to a page above this one: back in the history to where it was, or in place of this one if it was not there.
export function up(route = above(now!.route)) {
  const i = trail().lastIndexOf(path(route))
  if (i >= 0) return history.go(i - trail().length)
  history.replaceState(history.state, "", path(route))
  show()
}
// renamed gives the page in view another path: its thing has a new name.
export function renamed(route: string) {
  history.replaceState(history.state, "", path(route))
  now!.route = route
}
let leaving: Animation[] = []
function close() {
  const end = () => dispatchEvent(new CustomEvent("go", { detail: "/" }))
  if (phone() || still()) return end() // a phone's own slide takes it away
  leaving = [scrim.animate({ opacity: 0 }, { duration: 200, fill: "forwards" }), win.animate({ scale: 0.97 }, { duration: 200, fill: "forwards" })]
  leaving[0].onfinish = end
}

// settings is the window at the address. What it knew is shown at once, then what it reads.
export async function settings(moved: boolean): Promise<HTMLElement> {
  if (!server.join) await read("settings", "root", "workers", "keys", "join")
  show(moved)
  return scrim
}
let open = false
addEventListener("view", async () => {
  if (open === scrim.isConnected) return
  open = scrim.isConnected
  if (!open) {
    settle()
    leaving.forEach(a => a.cancel())
    drop(now!)
    now = null
    return
  }
  win.focus({ preventScroll: true })
  see(now!) // measured in the page
  void read("settings", "agents", "drives").catch(() => {})
  while (open) {
    await new Promise(t => setTimeout(t, 2000))
    if (open && document.visibilityState === "visible") await read("root", "workers", "keys", ...(updating() ? ["settings" as const] : [])).catch(() => {})
  }
})
addEventListener("server", () => { if (open && !leaving.some(a => a.playState === "running") && location.pathname.startsWith(base)) show() })
matchMedia("(max-width: 700px)").addEventListener("change", () => { if (now) { settle(); drop(now); now = null; show() } })

// Keys: Escape goes up a page, then out. The arrows go through the sections and through a page's rows.
addEventListener("pointerdown", () => (keyed = false), true)
addEventListener("keydown", e => {
  keyed = true
  if (!open || document.querySelector(".alert")) return
  const on = document.activeElement as HTMLElement, typing = on.matches("input:not([type=checkbox]), textarea")
  if (e.key === "Escape") {
    const cover = win.querySelector<HTMLElement>(".focus .back")
    return cover ? cover.click() : typing ? on.blur() : now!.route.includes("/") || (phone() && now!.route) ? up() : close()
  }
  if (typing || e.altKey || e.metaKey || e.ctrlKey) return
  const step = { ArrowUp: -1, ArrowDown: 1 }[e.key], inNav = nav.contains(on)
  if (step) {
    const all = [...(inNav ? nav : now!.el).querySelectorAll<HTMLElement>("a, button:enabled")], next = all[all.indexOf(on) + step]
    if (!next || (on !== win && on !== now!.el && !all.includes(on))) return
    e.preventDefault()
    next.focus()
    if (inNav && !phone()) next.click()
  } else if (e.key === "ArrowRight" && inNav) now!.el.querySelector<HTMLElement>("a, button, input, textarea")?.focus()
  else if (e.key === "ArrowLeft" && !inNav && !phone()) nav.querySelector<HTMLElement>("[aria-current]")?.focus()
})
