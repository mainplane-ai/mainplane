// The Providers tab of Settings: each connected provider opens to its accounts, and Add provider to the catalog.
// A key is typed in its row; a sign-in or a custom server is a page of its own.

import { api, ask, get, h, icon } from "./api"
import { type AccountInfo, type AgentInfo, type ProviderInfo, path, paths } from "./api.gen"
import codeMotion from "./signin-claude.svg"
import addressMotion from "./signin-chatgpt.svg"
import deviceMotion from "./signin-x.svg"

type Cat = { name: string; shape: string; url?: string; session?: string }
type Offer = { id: string; name: string; section: string; sign_in?: boolean; keyed: Record<string, Cat> }
type Login = { state: string; error?: string; text: string; url: string; code?: string; paste?: boolean }
// Connected is a provider as the list shows it: a catalog one, or the user's own server. A group (OpenCode Go) is
// one: its providers have the same accounts, by id, and each change goes to all of them.
type Connected = { name: string; offer?: Offer; infos: ProviderInfo[]; accounts: AccountInfo[] }

// keyPages are where a provider's key is made.
const keyPages: Record<string, string> = {
  anthropic: "https://console.anthropic.com/settings/keys",
  openai: "https://platform.openai.com/api-keys",
  google: "https://aistudio.google.com/apikey",
  openrouter: "https://openrouter.ai/keys",
  xai: "https://console.x.ai",
  deepseek: "https://platform.deepseek.com/api_keys",
  moonshot: "https://platform.kimi.ai/console/api-keys",
  zai: "https://z.ai/manage-apikey/apikey-list",
  minimax: "https://platform.minimax.io/console/keys",
  mistral: "https://console.mistral.ai/api-keys",
  "opencode-go": "https://opencode.ai/auth",
}

const fail = (e: unknown) => alert(e instanceof Error ? e.message : e)
const field = (label: string, input: HTMLInputElement) => h("label", { className: "form-row" }, h("span", { className: "row-main" }, h("b", null, label)), input)
const input = (props: Partial<HTMLInputElement>) => h("input", { className: "input", autocomplete: "off", spellcheck: false, ...props })
const hostOf = (url: string) => { try { return new URL(url).host } catch { return url } }

// expires is a login's end in words, by the calendar, and whether it is time to sign in again.
export function expires(ends: string) {
  const end = new Date(ends), days = Math.round((new Date(end).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5)
  return { text: +end <= Date.now() ? "Expired" : days < 1 ? "Expires today" : days === 1 ? "Expires in 1 day" : `Expires in ${days} days`, soon: days <= 3 }
}
const soon = (a: AccountInfo) => !!a.sign_in_ends && expires(a.sign_in_ends).soon
export const ending = (ps: ProviderInfo[]) => ps.some(p => p.accounts!.some(soon))
export const called = (a: AccountInfo) => a.name || a.label || "Account"
export const dot = () => h("span", { className: "badge dot danger" })

const button = (cls: string, text: string, onclick: () => void, more: Partial<HTMLButtonElement> = {}) => h("button", { className: "btn sm " + cls, type: "button", onclick, ...more }, text)
const gut = (lead: Node | string = "") => h("span", { className: "gut" }, lead)
const chevron = () => Object.assign(icon("chevron-right"), { className: "chev" })
const phone = () => matchMedia("(max-width: 700px)").matches

// Host shows the panel's pages: the list, which has no back, and over it a sign-in or a custom server, with its go
// button. The onboarding has done, called once a provider is connected, and shows the catalog alone.
export type Host = { show: (title: string, back: (() => void) | null, nodes: Node[], go: HTMLButtonElement | null) => void; done?: () => void }

// Read is what the server said of the providers, and when it was asked.
export type Read = { at: number; infos: ProviderInfo[] }

// The page tells of the providers as it reads them (the event "providers"), and the list follows, until signal.
export function providersPanel(host: Host, signal?: AbortSignal): HTMLElement {
  const panel = h("div", { className: "providers accounts" })
  let offers: Offer[] = []
  let infos: ProviderInfo[] = []
  let adding = false, find = "", keying = "" // the catalog is open, its search, the provider whose key field is open
  const opened = new Set<string>()
  let drawn = "" // what the list said of the providers
  let since = 0 // when the last change from here was saved: a read from before it may be old
  const said = () => JSON.stringify(infos.map(i => [i, i.accounts!.map(a => a.sign_in_ends && expires(a.sign_in_ends).text)]))
  if (!host.done) addEventListener("providers", e => {
    const read = (e as CustomEvent<Read>).detail
    if (read.at < since) return
    infos = read.infos
    if (!keying && said() !== drawn) draw()
  }, { signal })
  const connect = (form: HTMLFormElement, ready: () => boolean) => {
    const go = h("button", { className: "btn filled", type: "button", disabled: true, onclick: () => form.requestSubmit() }, "Connect")
    form.oninput = () => (go.disabled = !ready())
    return go
  }
  const load = async () => ([offers, infos] = await Promise.all([get<Offer[]>("/catalog/providers"), get<ProviderInfo[]>(paths.Providers)]))
  const reload = async () => { await load(); since = Date.now(); draw(); dispatchEvent(new CustomEvent("providers", { detail: { at: since, infos } })) }
  const succeed = async (name: string) => {
    if (host.done) return host.done()
    adding = false
    find = keying = ""
    opened.add(name)
    await reload()
    list()
  }
  const connected = (): Connected[] => {
    const out: Connected[] = []
    for (const info of infos) {
      const offer = offers.find(o => info.name in o.keyed)
      const had = offer && out.find(c => c.offer === offer)
      if (had) had.infos.push(info), had.accounts.push(...info.accounts!.filter(a => !had.accounts.some(b => b.id === a.id)))
      else out.push({ name: offer?.name ?? info.name, offer, infos: [info], accounts: [...info.accounts!] })
    }
    return out
  }
  const nameOf = (c: Connected, a: AccountInfo) => (c.offer ? called(a) : a.name || a.label || hostOf(c.infos[0].url))
  // change does one thing to an account at each provider that has it.
  const change = (c: Connected, a: AccountInfo, query: string, o: { method: string; json?: unknown }) =>
    Promise.all(c.infos.filter(i => i.accounts!.some(b => b.id === a.id)).map(i => api(path(paths.Provider, i.name) + query, o))).catch(fail).then(reload)

  const list = () => host.show("", null, [panel], null)
  // draw is the list, then the element focus names has the focus and is in sight.
  const draw = (focus = "") => {
    drawn = said()
    const cs = connected(), all = adding || !cs.length || !!host.done
    panel.replaceChildren(...(cs.length && !host.done ? [h("div", { className: "form" }, ...cs.flatMap(provider))] : []),
      ...(all ? catalog(cs) : [h("div", { className: "form add" }, plus("Add provider", () => { adding = true; keying = ""; draw("[type=search]") }))]))
    const el = focus ? panel.querySelector<HTMLElement>(focus) : null
    el?.focus({ preventScroll: !el.matches("input") }) // iOS brings an input above its keyboard by itself
    el?.scrollIntoView({ block: "nearest" })
  }
  const plus = (label: string, onclick: () => void) => h("button", { className: "form-row in", type: "button", onclick }, gut(icon("plus")), h("span", { className: "who" }, label))
  const key = (name: string) => { keying = name; draw(".keyin input") }

  // provider is one row that opens to its accounts and the row that adds one.
  const provider = (c: Connected): HTMLElement[] => {
    const open = opened.has(c.name), n = c.accounts.length, o = c.offer
    const head = h("button", { className: "form-row prov", type: "button", ariaExpanded: String(open), onclick: () => { open ? opened.delete(c.name) : opened.add(c.name); keying = ""; draw(`[data-id="${c.name}"]`) } },
      ...(!open && c.accounts.some(soon) ? [dot()] : []), h("b", null, c.name), h("span", { className: "value" }, open ? "" : n > 1 ? `${n} ${o?.sign_in ? "accounts" : "keys"}` : nameOf(c, c.accounts[0])), chevron())
    head.dataset.id = c.name
    if (!open) return [head]
    return [head, ...c.accounts.map(a => account(c, a)), ...(!o ? [] : keying === c.name ? keyRows(o, c) : [plus(o.sign_in ? "Add account" : "Add key", () => (o.sign_in ? signin(o, c) : key(c.name)))])]
  }

  const account = (c: Connected, a: AccountInfo): HTMLElement => {
    const who = nameOf(c, a), end = a.sign_in_ends && expires(a.sign_in_ends)
    const name = h("button", { className: "name", type: "button", disabled: !c.offer, onclick: () => void edit(c, a) }, who)
    if (c.offer) name.dataset.tip = c.offer.sign_in ? "Rename" : "Rename or replace key"
    const out = h("button", { className: "btn icon ghost sm out", type: "button", ariaLabel: "Disconnect " + who, onclick: () => void disconnect(c, a).catch(fail) }, icon("trash"))
    out.dataset.tip = "Disconnect"
    const row = h("div", { className: "form-row in" }, gut(soon(a) ? dot() : ""), h("span", { className: "who" }, name, ...(a.name && a.label ? [h("small", null, a.label)] : [])),
      ...(end ? [h("span", { className: end.soon ? "end soon" : "end" }, phone() ? end.text.replace(/^Expires in (.*)/, "$1 left") : end.text)] : []),
      ...(soon(a) && c.offer ? [button("", phone() ? "Sign in" : "Sign in again", () => signin(c.offer!, c, a))] : []), out)
    row.dataset.id = a.id
    if (c.accounts.length > 1) movable(row, c, a)
    return row
  }

  const disconnect = async (c: Connected, a: AccountInfo) => {
    const n = (await get<AgentInfo[]>(paths.Agents)).filter(x => x.config.account === a.id && c.infos.some(i => x.config.model.startsWith(i.name + "/"))).length
    const what = !c.offer ? "server" : c.offer.sign_in ? "account" : "key"
    if (await ask(`Disconnect ${nameOf(c, a)}?`, `${n ? n : "No"} agent${n > 1 ? "s use" : " uses"} this ${what}${a.name && a.label ? ` (${a.label})` : ""}.`, "Disconnect")) await change(c, a, "?account=" + a.id, { method: "DELETE" })
  }

  // edit names an account. A new key takes the place of the old one, and its agents go on with it.
  const edit = async (c: Connected, a: AccountInfo) => {
    const sign = c.offer?.sign_in
    const n = input({ value: a.name ?? "", placeholder: "Optional", ariaLabel: "Name" }), k = input({ type: "password", placeholder: "Keep the current key", ariaLabel: "New key", autocomplete: "new-password" })
    if (await ask(sign ? "Edit account" : "Edit key", a.label ?? "", "Save", h("div", { className: "form" }, field("Name", n), ...(sign ? [] : [field("New key", k)]))))
      await change(c, a, "", { method: "PUT", json: { account: a.id, name: n.value.trim(), key: k.value.trim() } })
  }

  // move puts the account at another place among its provider's. The view does not wait for the server.
  let moved: Promise<unknown> = Promise.resolve()
  const move = (c: Connected, a: AccountInfo, to: number, focus: string) => {
    const now = infos.filter(i => c.infos.some(x => x.name === i.name)) // not those of c: a refresh with no news leaves the rows as they are
    const ids = [...new Set(now.flatMap(i => i.accounts!.map(b => b.id)))].filter(id => id !== a.id)
    ids.splice(to, 0, a.id)
    const calls = now.map(i => {
      i.accounts!.sort((x, y) => ids.indexOf(x.id) - ids.indexOf(y.id))
      return [path(paths.ProviderOrder, i.name), i.accounts!.map(x => x.id)] as const
    })
    draw(`[data-id="${a.id}"] ${focus}`)
    since = Infinity
    const last: Promise<unknown> = moved = moved.then(() => Promise.all(calls.map(([p, json]) => api(p, { method: "PUT", json })))).catch(e => { fail(e); return reload() }).then(() => { if (moved === last) since = Date.now() })
  }
  // movable lets a row be dragged: with a finger by a grip, the row lifts and the others make room (iOS); with a
  // mouse the row itself, and a line shows where it lands (macOS). Alt and an arrow key do the same.
  const movable = (row: HTMLElement, c: Connected, a: AccountInfo) => {
    const from = c.accounts.indexOf(a), end = c.accounts.length - 1
    const rows = () => c.accounts.map(b => panel.querySelector<HTMLElement>(`[data-id="${b.id}"]`)!)
    const touch = matchMedia("(max-width: 700px), (pointer: coarse)").matches
    row.onkeydown = e => {
      const to = from + (e.key === "ArrowUp" ? -1 : e.key === "ArrowDown" ? 1 : 0)
      if (to === from || to < 0 || to > end || !(e.altKey || (e.target as Element).matches(".grip"))) return
      e.preventDefault()
      move(c, a, to, touch ? ".grip" : ".name")
    }
    if (touch) {
      const grip = h("button", { className: "grip", type: "button", ariaLabel: "Move " + nameOf(c, a) })
      row.append(grip)
      grip.onpointerdown = e => {
        e.preventDefault()
        grip.setPointerCapture(e.pointerId)
        const all = rows(), step = row.offsetHeight
        let to = from
        row.classList.add("moving")
        grip.onpointermove = m => {
          const d = Math.max(-from * step, Math.min((end - from) * step, m.clientY - e.clientY))
          to = from + Math.round(d / step)
          all.forEach((x, i) => (x.style.translate = `0 ${i === from ? d : i > from && i <= to ? -step : i < from && i >= to ? step : 0}px`))
        }
        grip.onpointerup = grip.onpointercancel = () => {
          grip.onpointermove = grip.onpointerup = grip.onpointercancel = null
          row.classList.add("settle")
          row.style.translate = `0 ${(to - from) * step}px`
          setTimeout(() => move(c, a, to, ".grip"), 220)
        }
      }
      return
    }
    row.draggable = true
    row.ondragstart = e => {
      e.dataTransfer!.setData("text/plain", nameOf(c, a)) // Firefox drags nothing without data
      e.dataTransfer!.effectAllowed = "move"
      const first = rows()[0], bar = h("div", { className: "drop" }), stop = new AbortController()
      let gap = from
      const quit = () => { stop.abort(); bar.remove(); row.classList.remove("from") }
      addEventListener("dragover", m => {
        m.preventDefault()
        gap = Math.max(0, Math.min(end + 1, Math.round((m.clientY - first.getBoundingClientRect().top) / row.offsetHeight)))
        bar.style.top = first.offsetTop + gap * row.offsetHeight + "px"
        if (!bar.isConnected) { row.after(bar); row.classList.add("from") } // not at the start: the copy the browser drags would have it
      }, { signal: stop.signal })
      addEventListener("drop", m => { m.preventDefault(); quit(); const to = gap > from ? gap - 1 : gap; if (to !== from) move(c, a, to, ".name") }, { signal: stop.signal })
      addEventListener("dragend", quit, { signal: stop.signal })
    }
  }

  // keyRows are a key's field in a row (Bedrock's first: and its region). It is set on each provider of the group,
  // under one id made here when it is one more.
  const keyRows = (o: Offer, had?: Connected): HTMLElement[] => {
    const account = had && [...crypto.getRandomValues(new Uint8Array(4))].map(b => b.toString(16).padStart(2, "0")).join("")
    const page = keyPages[o.id], bedrock = !had && Object.values(o.keyed).some(p => p.shape === "bedrock")
    const k = input({ type: "password", placeholder: "API key", ariaLabel: "API key", autocomplete: "new-password" })
    const region = input({ value: "us-east-1", ariaLabel: "Region" })
    const link = h("a", { className: "btn sm plain", href: page, target: "_blank", rel: "noopener", hidden: !page }, "Get a key")
    const go = button("filled", "Add", () => {
      if (!k.value.trim() || go.disabled) return
      go.disabled = true
      Promise.all(Object.entries(o.keyed).map(([id, p]) => api(path(paths.Provider, id), { method: "PUT", json: { shape: p.shape, url: p.url, session: p.session, account, key: k.value.trim(), region: bedrock ? region.value.trim() : "" } })))
        .then(() => succeed(o.name), e => { go.disabled = false; fail(e) })
    }, { hidden: true })
    k.oninput = () => { go.hidden = !k.value.trim(); link.hidden = !page || !go.hidden }
    k.onkeydown = region.onkeydown = e => { if (e.key === "Enter") go.click() }
    const row = h("div", { className: "form-row in keyin" }, gut(icon("plus")), k, link, ...(bedrock ? [] : [go]), ...(had ? [button("plain quiet", "Cancel", () => { keying = ""; draw() })] : []))
    return [row, ...(bedrock ? [h("div", { className: "form-row in" }, gut(), h("span", null, "Region"), region, go)] : [])]
  }

  // catalog is Add provider open: its search, then what can be connected by section, then the user's own server.
  // The provider picked opens to its key's field.
  const catalog = (cs: Connected[]): HTMLElement[] => {
    const q = input({ type: "search", placeholder: "Add provider", ariaLabel: "Search providers", value: find })
    const sections = h("div")
    const entry = (name: string, onclick: () => void, trail = "") => h("button", { className: "form-row prov", type: "button", ariaExpanded: String(keying === name), onclick }, h("b", null, name), h("span", { className: "value" }, trail), chevron())
    const fill = () => {
      const s = find.trim().toLowerCase(), shown = offers.filter(o => o.name.toLowerCase().includes(s))
      const group = (label: string, rows: HTMLElement[]) => [h("p", { className: "section-l" }, label), h("div", { className: "form" }, ...rows)]
      sections.replaceChildren(...[...new Set(shown.map(o => o.section))].flatMap(n => group(n, shown.filter(o => o.section === n).flatMap(o => {
        const had = cs.find(c => c.offer === o)
        if (had) return [entry(o.name, () => (host.done ? host.done() : (adding = false, find = keying = "", opened.add(o.name), draw(`[data-id="${o.name}"]`))), "Connected")]
        return [entry(o.name, () => (o.sign_in ? signin(o) : key(keying === o.name ? "" : o.name))), ...(keying === o.name ? keyRows(o) : [])]
      }))), ...("custom server local server ollama lm studio vllm llm gateway proxy litellm".includes(s) ? group("Custom", [entry("Custom server", localPage)]) : []))
      if (!sections.firstChild) sections.append(h("p", { className: "note" }, "No provider with this name"))
    }
    q.oninput = () => { find = q.value; keying = ""; fill() }
    fill()
    return [h("div", { className: "form add" }, h("div", { className: "form-row in" }, gut(icon("search")), q, ...(cs.length && !host.done ? [button("plain quiet", "Cancel", () => { adding = false; find = keying = ""; draw() })] : []))), sections]
  }

  // signin runs a subscription's sign-in: open the vendor's page, then paste back what it ends on.
  // The words tell what each kind of ending looks like: a code on the vendor's page, or a page that does not load.
  // A device sign-in (no paste) shows its code to confirm there and ends by itself.
  // It signs in to the account a again, or to one more beside those of had.
  const signin = (o: Offer, had?: Connected, a?: AccountInfo) => {
    const [id, p] = Object.entries(o.keyed)[0]
    const status = h("p", { className: "note" }, "Starting the sign-in...")
    const steps = h("ol", { className: "steps" })
    const motion = h("div", { className: "motion", ariaHidden: "true", hidden: true }) // the steps, drawn (signin-*.svg: SMIL and classes only, as the CSP takes no inline style)
    const paste = input({ ariaLabel: "Pasted text" })
    const open = h("a", { className: "btn filled open", target: "_blank", rel: "noopener", hidden: true })
    const form = h("form", { hidden: true }, h("div", { className: "form" }, h("div", { className: "form-row" }, paste)))
    const go = connect(form, () => !!paste.value.trim())
    let link = "", sent = false
    const end = (st: Login) => {
      if (st.state === "done") return void succeed(o.name)
      Object.assign(status, { textContent: st.error ?? "The sign-in failed.", className: "note wrong" })
      form.hidden = open.hidden = go.hidden = motion.hidden = true
      steps.replaceChildren()
      status.after(h("div", { className: "actions" }, h("button", { className: "btn", type: "button", onclick: () => signin(o, had, a) }, "Try Again")))
    }
    const start = async () => (await api(path(paths.ProviderLogin, id), { json: { shape: p.shape, url: p.url, account: a?.id ?? (had && "new") } })).json() as Promise<Login>
    // The harness may end it with no paste (a browser on its own machine), show its link late (after a download) or
    // have a new one (from a second page): watch it the whole time. After a refused paste a new one starts on this page.
    const watch = async () => {
      let st = await start(), why = ""
      while (steps.isConnected) {
        if (sent && st.state === "failed") {
          why = st.error ?? ""
          sent = false
          st = await start()
        }
        if (st.state !== "pending") return end(st)
        if (!st.url) status.textContent = "The server downloads the sign-in program. This can take a few minutes."
        else if (st.url !== link) draw(st, why)
        await new Promise(t => setTimeout(t, 1500))
        st = await get<Login>(path(paths.ProviderLogin, id)).catch(() => st)
      }
    }
    form.onsubmit = e => {
      e.preventDefault()
      const text = paste.value.trim()
      if (!text) return paste.focus()
      go.disabled = sent = true
      Object.assign(status, { textContent: "Signing in...", className: "note" })
      api(path(paths.ProviderLoginCode, id), { json: { code: text } }).catch(e => { go.disabled = sent = false; Object.assign(status, { textContent: e.message, className: "note wrong" }) })
    }
    const draw = (st: Login, why: string) => {
      link = st.url
      Object.assign(status, { textContent: why, className: "note wrong" })
      const loopback = new URL(st.url).searchParams.get("redirect_uri")?.startsWith("http://")
      const vendor = o.name.split(" ")[0]
      const first = h("li", null, "Open " + vendor + " below and sign in", ...(a?.label ? [" as ", h("b", null, a.label)] : []), ".")
      motion.innerHTML = !st.paste ? deviceMotion : loopback ? addressMotion : codeMotion
      motion.hidden = false
      const svg = motion.querySelector("svg")!
      if (matchMedia("(prefers-reduced-motion: reduce)").matches) { svg.pauseAnimations(); svg.setCurrentTime(!st.paste ? 8.5 : loopback ? 12 : 11) } // its Signed in frame
      if (!st.paste) {
        Object.assign(open, { href: st.url, textContent: "Open " + vendor, hidden: false })
        go.hidden = true
        steps.replaceChildren(first, h("li", null, "Confirm the code ", h("b", null, st.code ?? ""), ". This page goes on by itself."))
        return
      }
      // The steps come first, so they are read before the person leaves for the vendor's site.
      Object.assign(open, { href: st.url, textContent: "Open " + vendor, hidden: false })
      steps.replaceChildren(
        first,
        ...(loopback
          ? [h("li", null, "You end on a page that does not load. That is expected: the address of that page is the sign-in."), h("li", null, "Copy the address from the address bar, come back, and paste it here.")]
          : [h("li", null, vendor + " shows a code. Copy it, come back, and paste it here.")]))
      paste.placeholder = loopback ? "http://127.0.0.1:1455/auth/callback?code=..." : "Code"
      paste.value = ""
      form.hidden = false
    }
    host.show("Sign in to " + o.name, list, [motion, steps, open, form, status], go)
    watch().catch(e => end({ state: "failed", error: e instanceof Error ? e.message : String(e), text: "", url: "" }))
  }

  // localPage connects the user's own OpenAI-compatible server.
  const localPage = () => {
    const name = input({ placeholder: "ollama", ariaLabel: "Name", required: true, pattern: "[a-z0-9][a-z0-9_.-]*" })
    const url = input({ type: "url", placeholder: "http://gpu-box:11434/v1", ariaLabel: "Address", required: true })
    const k = input({ type: "password", placeholder: "Optional", ariaLabel: "API key", autocomplete: "new-password" })
    const limit = input({ type: "number", placeholder: "30000", ariaLabel: "Context limit", min: "1000" })
    const form = h("form", null, h("div", { className: "form" }, field("Name", name), field("Address", url), field("API Key", k), field("Context Limit", limit)),
      h("p", { className: "note" }, "A server that speaks the OpenAI chat API, such as a local model server or a company's LLM gateway, at an address the Mainplane server can reach. Its models show under Custom."))
    const go = connect(form, () => !!name.value.trim() && !!url.value.trim())
    form.onsubmit = e => {
      e.preventDefault()
      const n = name.value.trim()
      if (infos.some(i => i.name === n) || offers.some(o => n in o.keyed)) return fail(`The name "${n}" is taken.`)
      go.disabled = true
      api(path(paths.Provider, n), { method: "PUT", json: { shape: "openai-chat", url: url.value.trim(), key: k.value.trim(), context_limit: Number(limit.value) || 0 } })
        .then(() => succeed(n), e => { go.disabled = false; fail(e) })
    }
    host.show("Custom server", list, [form], go)
    name.focus()
  }

  load().then(() => draw(), e => panel.replaceChildren(h("p", { className: "note" }, "Could not load the providers: " + e.message))).then(list)
  return panel
}
