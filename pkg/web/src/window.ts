// The window of Settings: its sections at the left and one page at the right; on a phone the sections are the first page,
// and the others slide over it. Each page has its own path, so the browser's history is the only one: the bar's arrows,
// a swipe and Escape move in it. It knows no page: open is given the table of them.

import { h, icon } from "./api"
import { type Tile, tile } from "./icons"
import { type Page, link, section } from "./page"

// Table is the sections, in groups, and each page by its route. One with * has the name of its thing there, and is none
// when that is gone.
export type Table = { groups: [Tile, string][][]; pages: Record<string, (name: string) => Page | null> }
let table: Table

const base = "/settings"
const path = (route: string) => base + (route && "/" + route)
const phone = () => matchMedia("(max-width: 700px)").matches
export const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches
const trail = (): string[] => history.state?.trail ?? [] // the paths of Settings before this one in the history (main.ts)

const above = (route: string) => route.slice(0, Math.max(0, route.lastIndexOf("/")))
// find is the page of a route, or the nearest one above it. The first is the sections on a phone, else the first section.
function find(route: string): [string, Page] {
  if (!route) {
    if (phone()) return ["", { title: "Settings", body: [] }]
    route = table.groups[0][0][0]
  }
  const parts = route.split("/")
  for (const i of [-1, parts.length - 1, 1]) { // with no name, or one at its end or in the middle
    const key = parts.map((part, n) => (n === i ? "*" : part)).join("/"), page = Object.hasOwn(table.pages, key) && table.pages[key](decodeURIComponent(parts[i] ?? ""))
    if (page) return [route, page]
  }
  return find(above(route))
}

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
  v.el.scrollTop = scrolled.get(v.route) ?? 0
  see(v)
  titles.append(v.title) // after see, or a title not to be seen would fade out first
}
const drop = (v: View) => { v.title.remove(); if (v.el !== nav) v.el.remove() }

let sections = "" // the sections as drawn
function drawNav(route: string) {
  const rows = [h("h1", { className: "large" }, "Settings"), ...table.groups.flatMap(g => section("", ...g.map(([name, label]) => link(label, name, "", { icon: tile(name) }))))]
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
  const first = phone() ? null : now!.el.querySelector<HTMLElement>("[autofocus]")
  if (first) first.focus({ preventScroll: true })
  else if (keyed && was && !nav.contains(document.activeElement)) (now!.el.querySelector<HTMLElement>(`a[href="${path(was.route)}"]`) ?? now!.el).focus({ preventScroll: true })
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
  if (!phone() || !now?.route || e.pointerType === "mouse" || e.clientX < 24 || (e.target as Element).closest("input, textarea, pre")) return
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
// leave ends a page whose work is done, at the page to: back to where that was, or as the page next to the one above it, so the
// pages that led here are no more in the history.
export function leave(to: string) {
  const steps = (route: string) => (trail().includes(path(route)) ? trail().lastIndexOf(path(route)) - trail().length : 0)
  if (steps(to) || !steps(above(to))) return up(to)
  addEventListener("popstate", e => {
    e.stopImmediatePropagation()
    dispatchEvent(new CustomEvent("go", { detail: path(to) }))
  }, { once: true, capture: true })
  history.go(steps(above(to)))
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

// open is the window with the page of the address in it.
export function open(t: Table, moved: boolean): HTMLElement {
  table = t
  show(moved)
  return scrim
}
let opened = false
addEventListener("view", () => {
  if (opened === scrim.isConnected) return
  opened = scrim.isConnected
  if (opened) {
    win.focus({ preventScroll: true })
    return see(now!) // measured in the page
  }
  settle()
  leaving.forEach(a => a.cancel())
  drop(now!)
  now = null
})
addEventListener("server", () => { if (opened && !leaving.some(a => a.playState === "running") && location.pathname.startsWith(base)) show() })
matchMedia("(max-width: 700px)").addEventListener("change", () => { if (now) { settle(); drop(now); now = null; show() } })

// Keys: Escape goes up a page, then out. The arrows go through the sections and through a page's rows.
addEventListener("pointerdown", () => (keyed = false), true)
addEventListener("keydown", e => {
  keyed = true
  if (!opened || document.querySelector(".alert")) return
  const on = document.activeElement as HTMLElement, typing = on.matches("input:not([type=checkbox]), textarea")
  if (e.key === "Escape") {
    return typing ? on.blur() : now!.route.includes("/") || (phone() && now!.route) ? up() : close()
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
