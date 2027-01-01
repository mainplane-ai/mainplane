// The providers: the accounts, keys and model servers agents run on. Their pages in Settings, and the ways to connect one
// more, which the onboarding shows too.

import { api, ask, get, h, icon } from "./api"
import { type AccountInfo, type ProviderInfo, path, paths } from "./api.gen"
import { type Page, actions, adder, attempt, card, field, input, link, note, notice, row, section } from "./page"
import { tile } from "./icons"
import { read, server } from "./server"
import { meters, usage, used } from "./usage"
import { leave, still, up } from "./window"
import codeMotion from "./signin-claude.svg"
import addressMotion from "./signin-chatgpt.svg"
import deviceMotion from "./signin-x.svg"

type Cat = { name: string; shape: string; url?: string; session?: string }
export type Offer = { id: string; name: string; section: string; sign_in?: boolean; keyed: Record<string, Cat> }
type Login = { state: string; error?: string; url: string; code?: string; paste?: boolean }
// Group is what is connected of one offer of the catalog, or one server of the user's own (no offer). An offer may be more
// than one provider (OpenCode Go): they have the same accounts, by id, and each change goes to all of them.
type Group = { offer?: Offer; infos: ProviderInfo[]; accounts: AccountInfo[] }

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

// short is an offer's name without what it is: Claude, and Grok for X subscription (Grok).
const short = (o: Offer) => o.name.match(/\((.+)\)/)?.[1] ?? o.name.replace(/ subscription$/, "")
const tail = (a: AccountInfo) => a.label?.replace("Key ending ", "••••") ?? "" // of its key
export const called = (a: AccountInfo) => a.name || a.label?.replace("Key ending ", "Key ••••") || "Account"
const nameOf = (g: Group, a: AccountInfo) => (g.offer ? called(a) : g.infos[0].name) // a server's name is in the ids of its models

// left is the days to the end of a sign-in, by the calendar.
const left = (ends: string) => Math.round((new Date(ends).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5)
export const soon = (a: AccountInfo) => !!a.sign_in_ends && left(a.sign_in_ends) <= 3
const over = (ends: string) => +new Date(ends) <= Date.now()
const ending = (ends: string) => (over(ends) ? "Signed out" : left(ends) < 1 ? "Sign-in ends today" : `Sign-in ends in ${left(ends)} day${left(ends) > 1 ? "s" : ""}`)

function groups(): Group[] {
  const all = server.providers!, offers = server.offers!
  const group = (infos: ProviderInfo[], offer?: Offer) => ({ offer, infos, accounts: infos.flatMap(i => i.accounts ?? []).filter((a, i, as) => as.findIndex(b => b.id === a.id) === i) })
  return [...offers.map(o => group(all.filter(p => p.name in o.keyed), o)), ...all.filter(p => !offers.some(o => p.name in o.keyed)).map(p => group([p]))].filter(g => g.accounts.length)
}

// plan is an account's plan and what is used of it, which nobody knows once it is signed out.
const plan = (o: Offer, g: Group, a: AccountInfo) => {
  const { plan, windows } = used(o.id, g.infos[0].name, a)
  return { plan, windows: a.sign_in_ends && over(a.sign_in_ends) ? [] : windows! }
}

export function providers(): Page {
  const gs = groups(), rows = (g: Group) => g.accounts.map(a => link(nameOf(g, a), "providers/" + a.id, g.offer && meters(plan(g.offer, g, a).windows), { cls: "account" }))
  return { title: "Providers", card: true, body: [card(tile("providers"), "Providers", "The subscriptions, API keys and model servers your agents run on."),
    ...gs.filter(g => g.offer).flatMap(g => section(short(g.offer!), ...rows(g))), ...section("Local", ...gs.filter(g => !g.offer).flatMap(rows)),
    adder("Add Account", "providers/add")] }
}

// of makes a page of an account from its id. It is none when the account is gone.
const of = (page: (g: Group, a: AccountInfo) => Page | null) => (id: string) => {
  const g = groups().find(g => g.accounts.some(a => a.id === id))
  return g ? page(g, g.accounts.find(a => a.id === id)!) : null
}
// change does one thing to an account at each provider that has it.
const change = (g: Group, a: AccountInfo, query: string, o: { method: string; json?: unknown }) =>
  Promise.all(g.infos.filter(i => i.accounts?.some(b => b.id === a.id)).map(i => api(path(paths.Provider, i.name) + query, o)))

export const account = of((g, a) => {
  const o = g.offer, at = "providers/" + a.id, server_ = g.infos[0], n = g.accounts.length
  const { plan: tier, windows } = o ? plan(o, g, a) : { windows: [] }
  const rename = async (name: string) => { await change(g, a, "", { method: "PUT", json: { account: a.id, name } }); await read("providers") }
  const kind = !o ? "Server" : o.sign_in ? "Account" : "Key"
  const remove = async () => {
    await read("agents")
    const users = server.agents!.filter(x => x.config.account === a.id && g.infos.some(i => x.config.model.startsWith(i.name + "/"))).length
    if (!await ask(`Remove ${nameOf(g, a)}?`, `${users || "No"} agent${users > 1 ? "s use" : " uses"} this ${kind.toLowerCase()}.`, "Remove")) return
    await change(g, a, "?account=" + a.id, { method: "DELETE" })
    up("providers")
    await read("providers")
  }
  return { title: { Server: "Model Server", Account: "Account", Key: "API Key" }[kind], body: [
    ...(soon(a) ? notice(ending(a.sign_in_ends!), h("a", { className: "btn filled", href: `/settings/${at}/signin` }, "Sign In Again")) : []),
    ...(o ? section("", row("Provider", short(o)), ...(!o.sign_in ? [link("Key", at + "/key", tail(a))] : a.label ? [row("Email", a.label)] : []),
      field("Name", { defaultValue: a.name ?? "", placeholder: "Optional" }, rename),
      ...(tier ? [row("Plan", tier)] : []),
      ...(a.sign_in_ends && !soon(a) ? [row("Signed In Until", new Date(a.sign_in_ends).toLocaleDateString(undefined, { month: "short", day: "numeric" }))] : []))
      : section("", row("Name", server_.name), row("Address", server_.url), ...(server_.context_limit ? [row("Context Limit", server_.context_limit.toLocaleString())] : []))),
    ...(o ? usage(o.id, windows) : []),
    ...section("", ...(o && n > 1 ? [link("Order", at + "/order", `${g.accounts.indexOf(a) + 1} of ${n}`)] : [])),
    ...section("", row("Remove " + kind, "", { act: attempt(remove), cls: "danger" }))] }
})

// order puts the accounts of a provider in another order: a finger drags one by its grip, a mouse by its whole row, and the
// arrow keys move it. The page does not wait for the server.
export const order = of((g, a) => {
  if (g.accounts.length < 2) return null
  const list = h("div", { className: "form sort" }), rows = () => [...list.children] as HTMLElement[]
  let saved: Promise<unknown> = Promise.resolve()
  const put = (r: HTMLElement, to: number) => {
    list.insertBefore(r, rows().filter(x => x !== r)[to] ?? null)
    const ids = rows().map(x => x.dataset.id!)
    saved = saved.then(() => Promise.all(g.infos.map(i => api(path(paths.ProviderOrder, i.name), { method: "PUT", json: ids.filter(id => i.accounts?.some(b => b.id === id)) }))))
      .catch(e => { alert(e); up("providers/" + a.id) }).then(() => read("providers"))
  }
  list.append(...g.accounts.map(b => {
    const grip = h("button", { className: "grip", type: "button", ariaLabel: "Move " + called(b) }), r = row(called(b), grip)
    r.dataset.id = b.id
    grip.onkeydown = e => {
      const to = rows().indexOf(r) + ({ ArrowUp: -1, ArrowDown: 1 }[e.key] ?? 0)
      if (to === rows().indexOf(r) || to < 0 || to >= rows().length) return
      e.preventDefault()
      e.stopPropagation()
      put(r, to)
      grip.focus()
    }
    r.onpointerdown = e => {
      if (e.pointerType !== "mouse" && e.target !== grip) return
      e.preventDefault()
      e.stopPropagation()
      r.setPointerCapture(e.pointerId)
      const all = rows(), from = all.indexOf(r), step = r.offsetHeight
      let to = from
      const shift = (d: number) => all.forEach((x, i) => (x.style.translate = `0 ${i === from ? d : i > from && i <= to ? -step : i < from && i >= to ? step : 0}px`))
      r.classList.add("moving")
      r.onpointermove = m => {
        const d = Math.max(-from * step, Math.min((all.length - 1 - from) * step, m.clientY - e.clientY))
        to = from + Math.round(d / step)
        shift(d)
      }
      r.onpointerup = r.onpointercancel = () => {
        r.onpointermove = r.onpointerup = r.onpointercancel = null
        r.classList.add("settle")
        shift((to - from) * step)
        setTimeout(() => {
          r.classList.remove("moving", "settle")
          all.forEach(x => (x.style.translate = ""))
          if (to !== from) put(r, to)
        }, still() ? 0 : 220)
      }
    }
    return r
  }))
  return { title: "Order", kept: true, body: [list, note("A new project uses the first.")] }
})

// add is the catalog: what can be connected, by section, then the user's own server. mark is the word beside what has an
// account, if any.
export function add(mark: string): Page {
  const gs = groups(), marked = (o?: Offer) => (gs.some(g => g.offer === o) ? mark : "")
  const list = h("div"), find = input({ className: "", type: "search", placeholder: "Search", ariaLabel: "Search providers" })
  const fill = () => {
    const s = find.value.trim().toLowerCase(), found = server.offers!.filter(o => o.name.toLowerCase().includes(s)), own = "model server custom local ollama lm studio vllm llm gateway proxy litellm".includes(s)
    list.replaceChildren(...[...new Set(found.map(o => o.section))].flatMap(n => section(n, ...found.filter(o => o.section === n).map(o => link(o.name, "providers/add/" + o.id, marked(o))))),
      ...section("Your Own", ...(own ? [link("Model Server", "providers/add/server", marked())] : [])), ...(found.length || own ? [] : [note("No provider with this name")]))
  }
  find.oninput = fill
  fill()
  return { title: "Add Account", kept: true, body: [h("label", { className: "search" }, icon("search"), find), list] }
}

// connect is the page that connects an offer, by its id, or the user's own server. done is what comes then.
type Done = () => Promise<unknown>
export function connect(id: string, done: Done): Page | null {
  if (id === "server") return ownServer(done)
  const o = server.offers!.find(o => o.id === id)
  return o ? (o.sign_in ? signin(o, done) : newKey(o, done)) : null
}
// connecting is that in Settings, where the page of the new account comes then.
export function connecting(id: string): Page | null {
  const ids = () => groups().flatMap(g => g.accounts.map(a => a.id)), had = ids()
  return connect(id, async () => {
    await read("providers")
    const made = ids().find(i => !had.includes(i))
    leave("providers" + (made ? "/" + made : ""))
  })
}

// form is fields to fill in and the button that sends them, on once what they need is there.
function form(go: HTMLButtonElement, send: (f: Record<string, string>) => Promise<unknown>, ...body: HTMLElement[]) {
  const el = h("form", null, ...body, actions(go)), fields = [...el.querySelectorAll("input")]
  const see = () => { go.disabled = fields.some(i => i.required && !i.value.trim()) }
  el.oninput = see
  el.onsubmit = attempt(() => { go.disabled = true; return send(Object.fromEntries(fields.map(i => [i.name, i.value.trim()]))).finally(see) })
  see()
  return el
}
const button = (text: string, cls = "filled") => h("button", { className: "btn lg " + cls }, text)

const keyForm = (o: Offer, text: string, send: (f: Record<string, string>) => Promise<unknown>, ...more: HTMLElement[]) =>
  form(button(text), send, ...section("", row("Provider", short(o)), field("API Key", { name: "key", type: "password", placeholder: "Required", required: true, autocomplete: "new-password", autofocus: true }), ...more),
    ...section("", ...(keyPages[o.id] ? [row("Get a Key", icon("external"), { to: keyPages[o.id], cls: "link" })] : [])))

// newKey sets a key at each provider of the offer, under one id. Bedrock's first key comes with its region.
function newKey(o: Offer, done: Done): Page {
  const first = !groups().some(g => g.offer === o) && Object.values(o.keyed).some(p => p.shape === "bedrock")
  return { title: "API Key", kept: true, body: [keyForm(o, "Add", async f => {
    const account = [...crypto.getRandomValues(new Uint8Array(4))].map(b => b.toString(16).padStart(2, "0")).join("")
    await Promise.all(Object.entries(o.keyed).map(([id, p]) => api(path(paths.Provider, id), { method: "PUT", json: { shape: p.shape, url: p.url, session: p.session, account, ...f } })))
    await done()
  }, ...(first ? [field("Region", { name: "region", defaultValue: "us-east-1", required: true })] : []), field("Name", { name: "name", placeholder: "Optional" }))] }
}

// replaceKey puts a new key in the place of an old one: its agents go on with it.
export const replaceKey = of((g, a) => (!g.offer || g.offer.sign_in ? null : { title: "Replace Key", kept: true, body: [keyForm(g.offer, "Replace", async f => {
  await change(g, a, "", { method: "PUT", json: { account: a.id, key: f.key } })
  await read("providers")
  leave("providers/" + a.id)
})] }))

// ownServer connects a server of the user's own that speaks OpenAI's API.
const ownServer = (done: Done): Page => ({ title: "Model Server", kept: true, body: [form(button("Add"), async f => {
  if (server.providers!.some(p => p.name === f.name) || server.offers!.some(o => f.name in o.keyed)) throw new Error(`The name "${f.name}" is taken.`)
  await api(path(paths.Provider, f.name), { method: "PUT", json: { shape: "openai-chat", url: f.url, key: f.key, context_limit: Number(f.limit) || 0 } })
  await done()
}, ...section("", field("Name", { name: "name", placeholder: "ollama", required: true, pattern: "[a-z0-9][a-z0-9_.\\-]*", autofocus: true }), field("Address", { name: "url", type: "url", placeholder: "http://gpu-box:11434/v1", required: true }),
  field("API Key", { name: "key", type: "password", placeholder: "Optional", autocomplete: "new-password" }), field("Context Limit", { name: "limit", type: "number", placeholder: "30000", min: "1000" })),
note("A server that speaks the OpenAI chat API, at an address the Mainplane server can reach. Its models show under Custom."))] })

export const signInAgain = of((g, a) => (g.offer?.sign_in ? signin(g.offer, async () => { await read("providers"); leave("providers/" + a.id) }, a) : null))

// signin runs a subscription's sign-in, of the account a again or of one more: open the vendor's page, then paste back what it
// ends on. With no paste (a device sign-in) it shows its code to confirm there.
function signin(o: Offer, done: Done, a?: AccountInfo): Page {
  const [id, p] = Object.entries(o.keyed)[0], more = groups().some(g => g.offer === o)
  const box = h("div"), wrong = h("p", { className: "note wrong" }) // why a paste was refused
  const say = (name: string, end: HTMLElement | string = "") => box.replaceChildren(...section("", row(name, end)))
  let sent = false
  // The server may end it with no paste (a browser on its own machine), show its link late (after a download) or have a new
  // one (from a second page): it is watched the whole time. After a refused paste a new one starts on this page, with why.
  const run = async (why = ""): Promise<unknown> => {
    wrong.textContent = why
    let st: Login = await (await api(path(paths.ProviderLogin, id), { json: { shape: p.shape, url: p.url, account: a?.id ?? (more ? "new" : undefined) } })).json(), shown: string | undefined
    while (st.state === "pending") {
      if (!box.isConnected) return
      if (st.url !== shown) st.url ? box.replaceChildren(...steps(st)) : say("Downloading…", h("div", { className: "progress", role: "progressbar", ariaLabel: "Download" }, h("i")))
      shown = st.url
      await new Promise(t => setTimeout(t, 1500))
      st = await get<Login>(path(paths.ProviderLogin, id)).catch(() => st)
    }
    if (!box.isConnected) return
    if (st.state === "done") return done()
    if (!sent) throw new Error(st.error ?? "The sign-in failed.")
    sent = false
    return run(st.error)
  }
  const paste = async (f: Record<string, string>) => {
    sent = true
    try { await api(path(paths.ProviderLoginCode, id), { json: f }) } catch (e) { sent = false; wrong.textContent = (e as Error).message; return }
    await new Promise(() => {}) // the button stays off: the page goes on, or starts again
  }
  // The steps come first, so they are read before the person leaves for the vendor's site.
  const steps = (st: Login) => {
    const vendor = short(o), loopback = !!new URL(st.url).searchParams.get("redirect_uri")?.startsWith("http://"), li = (...x: (Node | string)[]) => h("li", null, ...x)
    const [drawing, end] = !st.paste ? [deviceMotion, 8.5] : loopback ? [addressMotion, 12] : [codeMotion, 11] // SMIL and classes only: the CSP takes no inline style
    const motion = Object.assign(h("div", { className: "motion", ariaHidden: "true" }), { innerHTML: drawing }), svg = motion.querySelector("svg")!
    if (still()) { svg.pauseAnimations(); svg.setCurrentTime(end) } // its Signed in frame
    return [...section("", h("div", { className: "form-row" }, motion)),
      h("ol", { className: "steps" }, li(`Open ${vendor} and sign in`, ...(a?.label ? [" as ", h("b", null, a.label)] : []), "."),
        ...(!st.paste ? [li("Confirm the code ", h("b", null, st.code ?? ""), ". This page goes on by itself.")]
          : loopback ? [li("You end on a page that does not load. That is expected: its address is the sign-in."), li("Copy that address, come back, and paste it here.")]
          : [li(vendor + " shows a code. Copy it, come back, and paste it here.")])),
      actions(h("a", { className: "btn lg filled", href: st.url, target: "_blank", rel: "noopener" }, "Open " + vendor)),
      ...(st.paste ? [form(button(a ? "Sign In" : "Connect", ""), paste, ...section("", h("label", { className: "form-row" }, input({ name: "code", required: true, ariaLabel: "Pasted text", placeholder: loopback ? "http://127.0.0.1:1455/auth/callback?code=…" : "Code" }))), wrong)] : [])]
  }
  const start = () => {
    say("Starting the sign-in…")
    run().catch(e => box.replaceChildren(...notice(e.message, h("button", { className: "btn", type: "button", onclick: start }, "Try Again"))))
  }
  start()
  return { title: a ? "Sign In Again" : "Sign In", kept: true, body: [box] }
}
