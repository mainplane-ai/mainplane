// The machines of the server: the workers its agents use, and the devices logged in to it. Their pages in Settings,
// and the two ways to connect one more, which the onboarding shows too.

import { api, ask, h, icon, key } from "./api"
import { path, paths } from "./api.gen"
import { type Page, actions, attempt, card, link, note, notice, row, section } from "./page"
import { tile } from "./icons"
import { type Worker, read, server } from "./server"
import { renamed, up } from "./window"

const script = "https://mainplane.ai/install"
const lines = (args: string): [string, string, string][] => [
  ["macOS, Linux", "curl -fsSL " + script + " | sh -s -- ", args],
  ["Windows", "& ([scriptblock]::Create((irm " + script + ".ps1))) ", args],
]

// veil blurs the key in it until it is clicked, and again on the next click, so a shared screen or a
// screenshot does not give it away. A click that ends a text selection leaves it as it is. ready is first.
function veil<T extends HTMLElement>(el: T, ready?: () => Promise<unknown>): T {
  el.classList.add("veil", "veiled")
  el.tabIndex = 0
  el.onkeydown = e => { if (e.key === "Enter" && e.target === el) el.click() }
  el.onclick = attempt(async () => {
    if (!getSelection()?.isCollapsed) return
    await ready?.()
    el.classList.toggle("veiled")
  })
  return el
}

// copier copies a text, which may still be on its way: Safari takes one only in the click itself, as a promise.
const copier = (label: string, text: () => string | Promise<string>) => {
  const said = h("span", null, label)
  return h("button", { className: "btn plain sm", type: "button", onclick: attempt(async () => {
    const t = Promise.resolve(text())
    await navigator.clipboard.write([new ClipboardItem({ "text/plain": t.then(s => new Blob([s], { type: "text/plain" })) })]).catch(async e => { await t; throw e })
    said.textContent = "Copied"
    setTimeout(() => (said.textContent = label), 1500)
  }) }, icon("copy"), said)
}

// install is the one-line install: its OS to pick, the line with the secret veiled, and Copy.
export function install(args: string) {
  const ls = lines(args), code = h("code")
  let at = /Win/.test(navigator.platform) ? 1 : 0
  const pick = (i: number) => {
    at = i
    systems.querySelectorAll("button").forEach((b, j) => (b.ariaChecked = String(i === j)))
    code.replaceChildren(ls[i][1], h("span", { className: "secret" }, ls[i][2]))
  }
  const systems = h("div", { className: "segmented fill", role: "radiogroup", ariaLabel: "System" }, ...ls.map(([os], i) => h("button", { type: "button", role: "radio", onclick: () => pick(i) } as Partial<HTMLButtonElement>, os)))
  pick(at)
  return { systems, line: veil(h("pre", null, code)), copy: copier("Copy", () => ls[at][1] + ls[at][2]) }
}

// workerRows are the connected workers, each with why the harness refused it if it did.
export const workerRows = (ws: Worker[]) => section("", ...ws.map(w => row(w.name, "", { icon: icon("computer"), sub: w.refused && "Refused: " + w.refused })))

// deviceKey makes the API key for another device: the first web-N free, as the terminal app makes tui-N.
async function deviceKey(): Promise<string> {
  for (let i = 1; ; i++) {
    const r = await fetch("/keys", { method: "POST", headers: { Authorization: "Bearer " + key() }, body: JSON.stringify({ name: "web-" + i }) })
    if (r.status === 409) continue
    if (!r.ok) throw new Error((await r.text()).trim() || r.statusText)
    return (await r.json()).key
  }
}

// loginLink is the login link of another device: a QR code for a phone's camera, the link as text, and Copy. The first
// click on one of them makes its key: until then the blurred ones hold none.
export function loginLink() {
  const at = location.origin + "/#k=", code = h("span"), secret = h("span", { className: "secret" })
  const draw = async (k: string) => {
    const { renderSVG } = await import(new URL("qrcode.js", import.meta.url).href) as { renderSVG: (s: string, o?: { pixelSize?: number }) => string }
    code.innerHTML = renderSVG(at + encodeURIComponent(k), { pixelSize: 4 })
    secret.textContent = encodeURIComponent(k)
    return at + encodeURIComponent(k)
  }
  let made: Promise<string> | null = null
  const make = () => (made ??= deviceKey().then(k => { void read("keys"); return draw(k) }).catch(e => { made = null; throw e }))
  void draw("0".repeat(26))
  return {
    qr: veil(h("div", { className: "qr" }, code, h("span", { className: "veil-label" }, "Show QR Code")), make),
    text: veil(h("pre", null, h("code", null, at, secret)), make),
    copy: copier("Copy Link", make),
  }
}

const go = (text: string, to: string) => actions(h("a", { className: "btn lg", href: "/settings/" + to }, text))

export const workers = (): Page => {
  const ws = server.workers!.filter(w => w.name)
  return { title: "Workers", card: true, body: [card(tile("workers"), "Workers", "The machines your agents use."),
    ...section("", ...(ws.length ? ws.map(w => link(w.name, "workers/" + encodeURIComponent(w.name), "", { icon: icon("computer") })) : [row("No workers connected", "", { cls: "quiet" })])),
    go("Connect a Worker", "workers/add")] }
}

export function worker(name: string): Page | null {
  const w = server.workers!.find(w => w.name === name)
  if (!w) return null
  const agents = server.agents?.filter(a => a.config.workers?.some(x => x.name === name)).length
  const drives = server.drives?.filter(d => d.server === name).map(d => d.name)
  const fixed = !drives || drives.length > 0 || name === "admin" // the server refuses another name for these
  const field = h("input", { className: "input", defaultValue: name, autocomplete: "off", spellcheck: false, ariaLabel: "Name" })
  field.onkeydown = e => {
    if (e.key === "Escape") field.value = name
    if (e.key === "Enter") field.blur()
  }
  field.onchange = attempt(async () => {
    const to = field.value.trim()
    if (!to || to === name) return void (field.value = name)
    try { await api(path(paths.WorkerName, name), { method: "PUT", text: to }) } catch (e) { field.value = name; throw e }
    server.workers!.find(w => w.name === name)!.name = to // until the list is read, or the page is of none
    renamed("workers/" + encodeURIComponent(to))
    await read("workers", "agents")
  })
  const remove = async () => {
    if (!await ask(`Remove ${name}?`, "It leaves the network. To connect it again, run the install line on it.", "Remove")) return
    await api(path(paths.Worker, name), { method: "DELETE" })
    up()
    await read("workers")
  }
  return { title: "Worker", body: [...(w.refused ? notice("Refused: " + w.refused) : []),
    ...section("", row("Name", fixed ? name : field), row("Status", w.refused ? "Refused" : "Connected"), row("Agents", agents === undefined ? "" : String(agents)), ...(drives?.length ? [row(drives.length > 1 ? "Hosts Drives" : "Hosts Drive", drives.join(", "))] : [])),
    ...(fixed ? [] : section("", row("Remove Worker", "", { act: attempt(remove), cls: "danger" })))] }
}

export function addWorker(): Page {
  const { network } = server.root!, { systems, line, copy } = install(server.join!.join)
  copy.className = "btn lg"
  copy.disabled = network !== "ready"
  return { title: "Connect a Worker", body: [...(network === "ready" ? [] : network === "starting" ? section("", row("Network", "Starting…")) : notice("The network failed: " + network)),
    systems, ...section("", h("div", { className: "form-row" }, line)), note("Run this line on the machine. It shows under Workers when it is connected."), actions(copy)] }
}

// A device is a key, named by the app that made it.
const kind = (name: string) => (name.startsWith("web-") ? "Browser" : name.startsWith("tui-") ? "Terminal app" : "API key")
const symbol: Record<string, string> = { Browser: "globe", "Terminal app": "terminal", "API key": "computer" }
const day = (at?: string) => (!at ? "" : new Date(at).toDateString() === new Date().toDateString() ? "Today" : new Date(at).toLocaleDateString(undefined, { month: "short", day: "numeric" }))

export const devices = (): Page => ({ title: "Devices", card: true, body: [card(tile("devices"), "Devices", "The phones, computers and browsers logged in to this server."),
  ...section("", ...server.keys!.map(k => link(k.name, "devices/" + encodeURIComponent(k.name), k.self ? "This device" : "", { icon: icon(k.harness ? "terminal" : symbol[kind(k.name)]) }))),
  go("Log In Another Device", "devices/add")] })

export function device(name: string): Page | null {
  const k = server.keys!.find(k => k.name === name)
  if (!k) return null
  const out = async () => {
    if (!await ask(`Log out ${name}?`, "It needs a new login link to log in again.", "Log Out")) return
    await api(path(paths.Key, name), { method: "DELETE" })
    up()
    await read("keys")
  }
  return { title: "Device", body: [
    ...section("", row("Name", name), row("Type", k.harness ? "The server machine" : kind(name)), ...(k.created ? [row("Added", day(k.created))] : []), ...(k.used ? [row("Used", k.self ? "Now" : day(k.used))] : [])),
    ...(k.self || k.harness ? [] : section("", row("Log Out Device", "", { act: attempt(out), cls: "danger" })))] }
}

// addDevice is kept: its code is of one key while the page is there.
export function addDevice(): Page {
  const { qr, copy } = loginLink()
  copy.className = "btn lg"
  return { title: "Log In a Device", kept: true, body: [...section("", h("div", { className: "form-row" }, qr)), note("Scan it with a phone's camera, or open the link in another browser."), actions(copy)] }
}
