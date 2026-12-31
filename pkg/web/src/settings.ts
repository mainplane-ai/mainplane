// Settings: what is about the server, not one project. The table of its pages, and those with no file of their own.

import { api, ask, h, icon, logout } from "./api"
import { paths } from "./api.gen"
import { type Page, actions, attempt, card, link, note, of, row, section } from "./page"
import { tile } from "./icons"
import { type Host, providersPanel } from "./providers"
import { read, server, updating } from "./server"
import { addDevice, addWorker, device, devices, worker, workers } from "./machines"
import { type Table, open } from "./window"
import { rich } from "./rich"

const table: Table = {
  groups: [[["general", "General"]], [["providers", "Providers"], ["workers", "Workers"], ["devices", "Devices"]], [["instructions", "Instructions"], ["privacy", "Privacy"]]],
  pages: {
    general, "general/update": of(update, "settings"),
    providers,
    workers: of(workers, "workers"), "workers/add": of(addWorker, "root", "join"), "workers/*": of(worker, "workers"),
    devices: of(devices, "keys"), "devices/add": addDevice, "devices/*": of(device, "keys"),
    instructions: of(instructions, "settings"),
    privacy: of(privacy, "settings"),
  },
}

// settings is the window at the address. What the page knew of the server is shown at once; the first time, what came in a
// moment, and the rest as it comes.
export async function settings(moved: boolean): Promise<HTMLElement> {
  if (!server.join) await Promise.race([read("settings", "root", "workers", "keys", "join").catch(() => {}), new Promise(t => setTimeout(t, 700))])
  const win = open(table, moved)
  void follow(win)
  return win
}

// follow reads what the pages show, while the window is in view.
let following = false
async function follow(win: HTMLElement) {
  if (following) return
  following = true
  void read("settings", "agents", "drives").catch(() => {})
  do {
    await new Promise(t => setTimeout(t, 2000))
    if (document.visibilityState === "visible") await read("root", "workers", "keys", ...(server.join?.join ? [] : ["join" as const]), ...(updating() || !server.settings ? ["settings" as const] : [])).catch(() => {})
  } while (win.isConnected)
  following = false
}

const post = (json: object) => api(paths.Settings, { json })

function general(): Page {
  return { title: "General", card: true, body: [card(tile("general"), "General", "Updates, and how this server is reached."),
    ...section("", link("Update", "general/update", updating() ? "Updating…" : "", { icon: tile("update") })),
    ...section("", row("Version", bare(server.settings?.version.current ?? "")), row("Network", server.root?.name), row("Address", location.host)),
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
  let over: HTMLElement | null = null
  const show: Host["show"] = (title, back, nodes, go) => {
    over?.remove()
    over = back && h("div", { className: "focus" }, h("header", null, h("button", { className: "btn icon ghost back", type: "button", ariaLabel: "Back to Providers", onclick: back }, icon("chevron-left")), h("h2", null, title)),
      h("div", { className: "body" }, h("div", { className: "providers" }, ...nodes, ...(go ? [actions(go)] : []))))
    if (over) panel.closest(".window")!.append(over)
  }
  const end = new AbortController(), panel = providersPanel({ show }, end.signal)
  addEventListener("view", () => { if (!panel.isConnected) { end.abort(); over?.remove() } }, { signal: end.signal })
  return { title: "Providers", card: true, kept: true, body: [card(tile("providers"), "Providers", "The subscriptions, API keys and model servers your agents run on."), panel] }
}
