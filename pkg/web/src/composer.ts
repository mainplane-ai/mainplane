// The composer is where the user writes to an agent (the design system's
// composer): + adds files, the mic dictates and is stop while it listens,
// send is next to it when there is text or a file (Messages). Enter sends,
// Shift+Enter is a new line. On a touch screen Return is a new line and only the send button
// sends.

import { acted, api, h, icon } from "./api"
import { path, paths } from "./api.gen"

declare const MPMenu: { open: (menu: HTMLElement, at: Element) => void }
type Result = ArrayLike<{ transcript: string }> & { isFinal: boolean }
type Recognition = { lang: string; interimResults: boolean; continuous: boolean; start(): void; stop(): void; abort(): void; onresult: ((e: { results: ArrayLike<Result> }) => void) | null; onend: (() => void) | null; onerror: ((e: { error: string }) => void) | null }
const Speech = (window as unknown as { SpeechRecognition?: new () => Recognition; webkitSpeechRecognition?: new () => Recognition }).SpeechRecognition ?? (window as unknown as { webkitSpeechRecognition?: new () => Recognition }).webkitSpeechRecognition
// overlap is a browser that hears with a new recognition while a stopped one still sends its last words: Chrome
// and Edge on a computer. In Safari a start aborts the other one.
const overlap = !!Speech && "available" in Speech && !/Android/.test(navigator.userAgent)
// Where the microphone is turned on: iOS has it per browser app in Settings, other browsers per site.
const ios = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1)
const app = ([["CriOS", "Chrome"], ["FxiOS", "Firefox"], ["EdgiOS", "Edge"]].find(([k]) => navigator.userAgent.includes(k)) ?? ["", "Safari"])[1]
// refused is dictation not allowed since the page loaded: every composer hides its mic.
let refused = false
const micOff = "The microphone is off for this site. " + (ios ? `Reload to be asked again, or allow it in Settings > Apps > ${app} > Microphone. The keyboard's mic works too` : "Allow it in the site settings next to the address, then reload")

// gap is the space between two pieces of dictated text: none where one is there, after an opening bracket or
// quote, before punctuation, or next to a script written without spaces.
const unspaced = /[\p{scx=Han}\p{scx=Hira}\p{scx=Kana}\p{scx=Thai}\p{scx=Laoo}\p{scx=Khmr}\p{scx=Mymr}\uff00-\uffef]/u
const gap = (a: string, b: string) => {
  const l = a.match(/[^\s\p{Ps}\p{Pi}]$/u), r = b.match(/^[^\s.,!?;:…\p{Pe}\p{Pf}]/u)
  return l && r && !unspaced.test(l[0] + r[0]) ? " " : ""
}

const size = (n: number) => (n < 1e3 ? `${n} B` : n < 1e6 ? `${Math.round(n / 1e3)} KB` : `${(n / 1e6).toFixed(1)} MB`)
// limit is the harness's bound on one post (harness.MaxPost).
const limit = 8 << 20

// shrink is a photo as a JPEG of at most 2000 px on its long side: a phone's
// 3-8 MB HEIC or JPEG becomes a few hundred KB. A file the browser cannot
// decode, a GIF, and a small picture go as they are.
async function shrink(f: File): Promise<File> {
  if (!f.type.startsWith("image/") || f.type === "image/gif" || f.type === "image/svg+xml") return f
  const img = await createImageBitmap(f).catch(() => null)
  if (!img) return f
  const k = Math.min(1, 2000 / Math.max(img.width, img.height))
  if (k === 1 && f.size < 1e6 && /^image\/(jpeg|png|webp)$/.test(f.type)) return img.close(), f
  const c = h("canvas", { width: Math.round(img.width * k), height: Math.round(img.height * k) })
  const g = c.getContext("2d")!
  g.fillStyle = "#fff" // what is transparent in a PNG is white, not black, in the JPEG
  g.fillRect(0, 0, c.width, c.height)
  g.drawImage(img, 0, 0, c.width, c.height)
  img.close()
  const b = await new Promise<Blob | null>(go => c.toBlob(go, "image/jpeg", 0.85))
  return b ? new File([b], f.name.replace(/\.\w+$/, "") + ".jpg", { type: "image/jpeg" }) : f
}

// On a phone, while a field has the keyboard up, the page is the visual viewport: iOS lays the keyboard over
// the page and pans it, so the page takes the height and the place of what is still seen, and the composer
// sits right on the keyboard (app.css). With no field in focus the page is the screen: an iOS home-screen
// app can report a stale visual viewport, and a page taller than the screen does not scroll its list.
const vv = window.visualViewport
// fingers is a phone or tablet in hand: no hover, a finger. An iPad with a trackpad or mouse hovers, so Enter sends there.
const fingers = () => matchMedia("(pointer: coarse) and (hover: none)").matches
const typing = () => document.activeElement?.matches("textarea, input:not([type=checkbox], [type=radio], [type=range], [type=button], [type=submit], [type=file], [type=color]), [contenteditable]") ?? false
const fit = () => {
  const s = document.documentElement.style
  if (!vv || !typing()) return s.removeProperty("--vv-h"), s.removeProperty("--vv-top")
  s.setProperty("--vv-h", vv.height + "px")
  s.setProperty("--vv-top", vv.offsetTop + "px")
}
vv?.addEventListener("resize", fit)
vv?.addEventListener("scroll", fit)
addEventListener("focusin", fit)
addEventListener("focusout", () => setTimeout(fit)) // after the focus has moved on
// A swipe down on a chat or a composer, or a tap on a thread, puts the keyboard away (Messages).
let touch: { y: number; x: number; on: Element } | null = null
addEventListener("touchstart", e => {
  const t = e.touches[0]
  touch = e.touches.length === 1 && e.target instanceof Element && e.target.closest("main") ? { x: t.clientX, y: t.clientY, on: e.target } : null
}, { passive: true })
addEventListener("touchmove", e => {
  const t = e.touches[0], box = document.activeElement
  if (!touch || !(box instanceof HTMLTextAreaElement) || !box.closest(".composer")) return
  const dy = t.clientY - touch.y
  if (dy > 30 && dy > 2 * Math.abs(t.clientX - touch.x)) box.blur(), (touch = null)
}, { passive: true })
addEventListener("touchend", e => {
  const t = e.changedTouches[0], from = touch, box = document.activeElement
  touch = null
  if (!from || !(box instanceof HTMLTextAreaElement) || !box.closest(".composer")) return
  if (Math.hypot(t.clientX - from.x, t.clientY - from.y) < 10 && from.on.closest(".thread") && !from.on.closest("a, button, summary, input, textarea, [role=button]")) box.blur()
}, { passive: true })

const kind = (f: File) => (f.name.match(/\.(\w+)$/)?.[1] ?? f.type.split("/")[1] ?? "File").toUpperCase()

// Files dragged over the view of a chat go to its composer, as + adds them: the view shows the drop target
// while they are over it. Without this the browser opens a file let go in the page in place of the interface.
// A dashboard's frame tells of a drag that starts over it (frame.html), and the target then covers the frame.
const carries = (e: DragEvent) => !!e.dataTransfer?.types.includes("Files")
const into = (at: EventTarget | null) => (at instanceof Element && at.closest("main") && document.querySelector<HTMLFormElement>("main > .composer:not([hidden])")) || null
const over = (on: boolean) => document.querySelector("main")?.classList.toggle("dropping", on)
let depth = 0 // the drag is in the window while its enters outnumber its leaves
addEventListener("dragenter", e => carries(e) && depth++)
addEventListener("dragleave", e => carries(e) && --depth <= 0 && ((depth = 0), over(false)))
addEventListener("dragover", e => {
  if (!carries(e)) return
  e.preventDefault()
  const to = into(e.target)
  e.dataTransfer!.dropEffect = to ? "copy" : "none"
  over(!!to)
})
addEventListener("drop", e => {
  if (!carries(e)) return
  e.preventDefault()
  depth = 0
  over(false)
  // A folder comes as a file of no bytes the browser cannot read: only files go.
  const dropped = [...e.dataTransfer!.items].filter(i => i.kind === "file" && i.webkitGetAsEntry()?.isFile !== false).map(i => i.getAsFile()!)
  into(e.target)?.dispatchEvent(new CustomEvent("files", { detail: dropped }))
})
addEventListener("message", e => e.data?.drag === true && [...document.querySelectorAll("main iframe")].some(f => (f as HTMLIFrameElement).contentWindow === e.source) && into(document.querySelector("main")) && over(true))

export function composer(agent: string, placeholder: string): HTMLElement {
  const files: File[] = []
  // What is written and not sent is kept for its chat: it is there after a visit elsewhere and after a reload.
  const draft = "draft:" + agent
  const box = h("textarea", { rows: 1, placeholder, ariaLabel: placeholder, value: sessionStorage.getItem(draft) ?? "" })
  const mic = h("button", { type: "button", className: "btn icon ghost" })
  const act = h("button", { type: "submit", className: "btn icon send", ariaLabel: "Send" }, icon("arrow-up"))
  const chips = h("div", { className: "attachments", hidden: true })
  // A reply to a dashboard's question shows what it replies to over the box, and goes with the message.
  let to = ""
  const quote = h("div", { className: "quote", hidden: true }, icon("reply"), h("span"), h("button", { type: "button", className: "btn icon ghost sm", ariaLabel: "Cancel reply", onclick: () => replying("") } as Partial<HTMLButtonElement>, icon("close")))
  const replying = (title: string) => {
    to = title
    quote.hidden = !title
    quote.querySelector("span")!.textContent = `Replying to "${title}"`
    box.focus()
  }
  addEventListener("reply", e => {
    const d = (e as CustomEvent<{ agent: string; title: string }>).detail
    if (d.agent === agent) replying(d.title)
  })
  // A note says for a few seconds why dictation stopped.
  const note = h("div", { className: "note", role: "status", hidden: true })
  let noting = 0
  const say = (text: string, ms = 5000) => {
    note.textContent = text
    note.hidden = false
    clearTimeout(noting)
    noting = setTimeout(() => (note.hidden = true), ms)
  }
  const field = h("div", { className: "field glass" }, quote, chips, note, h("div", { className: "line" }, box, mic, act))
  const pick = (accept: string, capture = false) => () => {
    const i = h("input", { type: "file", multiple: !capture, accept })
    if (capture) i.setAttribute("capture", "environment")
    // The input waits in the page until the picker closes: iOS takes a while to ready more than a photo
    // or two, and an input in no page can be collected by then, so its change never comes.
    i.hidden = true
    i.onchange = () => (i.remove(), add([...(i.files ?? [])]))
    i.oncancel = () => i.remove()
    form.querySelector(":scope > input[type=file]")?.remove() // one a picker left with no cancel
    form.append(i)
    i.click()
  }
  const row = (name: string, label: string, go: () => void) => h("button", { type: "button", role: "menuitem", onclick: go } as Partial<HTMLButtonElement>, icon(name), h("span", null, label))
  const menu = h("div", { className: "menu glass-panel", role: "menu", hidden: true }, ...(matchMedia("(pointer: coarse)").matches ? [row("camera", "Camera", pick("image/*", true))] : []), row("image", "Photos", pick("image/*")), row("folder", "Files", pick("")))
  const plus = h("button", { type: "button", className: "btn icon glass", ariaLabel: "Add" }, icon("plus"))
  plus.onclick = () => MPMenu.open(menu, plus)
  const form = h("form", { className: "composer" }, plus, field, menu)

  let listening: Recognition | null = null
  // The mic hides while the site may not use the microphone, and once dictation was refused. iOS says
  // "prompt" even when Settings deny it, so there it hides after the first refusal.
  let denied = false
  navigator.permissions?.query({ name: "microphone" as PermissionName }).then(p => {
    const set = () => ((denied = p.state === "denied"), update())
    p.onchange = () => ((refused = false), set()) // a change of the site's permission is a new try
    set()
  }, () => {})
  // At the end of the line: the mic, stop while dictation listens, and send when there is something to send.
  const update = () => {
    if (box.value) sessionStorage.setItem(draft, box.value)
    else sessionStorage.removeItem(draft)
    act.hidden = !box.value.trim() && !files.length
    mic.hidden = !listening && (!Speech || denied || refused)
    mic.ariaLabel = listening ? "Stop dictation" : "Dictate"
    mic.ariaPressed = String(!!listening)
    mic.replaceChildren(icon(listening ? "stop" : "mic"))
  }
  const add = (more: File[]) => {
    for (const f of more) {
      files.push(f)
      const x = h("button", { type: "button", className: "btn icon x", ariaLabel: `Remove ${f.name}` }, icon("close"))
      const chip = f.type.startsWith("image/")
        ? h("span", { className: "attach chip img", role: "img", ariaLabel: f.name }, h("img", { src: URL.createObjectURL(f), alt: "" }), x)
        : h("span", { className: "attach chip" }, icon("file"), h("span", { className: "n" }, h("b", null, f.name), h("small", null, `${kind(f)} · ${size(f.size)}`)), x)
      x.onclick = () => {
        files.splice(files.indexOf(f), 1)
        chip.remove()
        chips.hidden = !files.length
        update()
        box.focus()
      }
      chips.append(chip)
    }
    chips.hidden = !files.length
    update()
    box.focus()
  }
  const why: Record<string, string> = {
    "not-allowed": micOff,
    "service-not-allowed": ios ? "Dictation is off: turn it on in Settings > General > Keyboard > Enable Dictation" : "Dictation is not allowed: allow Speech Recognition for the browser, and turn on Dictation, in the device's settings",
    "audio-capture": "Dictation found no microphone",
    "network": "Dictation needs the network",
    "language-not-supported": `Dictation does not know ${navigator.language}`,
  }
  // Dictation listens until a tap on stop, a send, or 2 minutes with no words. A browser ends recognition after
  // a pause or a while (iOS, Android): a new one starts at once, and what it hears goes on at the caret. It ends
  // on a hard error, with its chat not shown or the page in the background, and when 3 in a row end in under a
  // second with no words (a loop). An engine falls behind as speech goes on with no pause (Chrome's by 4 s after
  // 40 s, by a minute after 100 s), and Safari's hears nothing after about a minute: one recognition hears at most
  // 20 s, and it ends at the first pause after 10 s (40 s and 15 s with no overlap, where a cut costs a word). The next one starts as it stops, not at its end, where
  // the browser can (overlap): its last words can take 10 s. One that sends no words for 8 s after it heard some is taken for stuck, and a new one starts.
  let on = false, quick = 0, idle = 0, last = ""
  let live: Recognition[] = [] // the one that listens, and stopped ones whose last words are still to come
  const wait = () => (clearTimeout(idle), (idle = setTimeout(() => (say("Dictation stopped after 2 minutes with no words"), end()), 120e3)))
  const drop = () => live.splice(0).forEach(r => ((r.onresult = r.onerror = null), r.abort()))
  const end = (now = false) => ((on = false), clearTimeout(idle), now ? drop() : listening?.stop())
  document.addEventListener("visibilitychange", () => document.hidden && end(true))
  // What is heard goes in at the caret: the box shows results from from on at at..at+len, and cut is where
  // the first one not yet final starts. A key typed after them keeps what is final; the one still changing
  // is held where it is until it is final, and what is heard after it goes in at the caret then. A key typed
  // anywhere else keeps all that is there, and what is heard next goes in at the caret.
  let at = 0, len = 0, from = 0, cut = 0, hold = -1, chars = 0
  let heard: Result[][] = [] // the results of each recognition
  // Chrome starts a later result with a space, Safari does not: gap alone decides.
  const words = (l: Result[]) => l.map(x => x[0].transcript.replace(/^ +| +$/g, "")).reduce((a, t) => a + gap(a, t) + t, "").trim()
  const put = (upto: number) => {
    const list = heard.flat().slice(from, upto), open = list.findIndex(x => !x.isFinal), fin = open < 0 ? list.length : open
    const head = box.value.slice(0, at), tail = box.value.slice(at + len)
    let text = words(list)
    const pad = gap(head, text)
    if (text) text = pad + text + gap(text, tail)
    const c = box.selectionStart
    box.value = head + text + tail
    const to = c >= at + len ? c + text.length - len : c // the caret stays where it was in the text
    box.setSelectionRange(to, to)
    len = text.length
    cut = fin < list.length && fin ? at + pad.length + words(list.slice(0, fin)).length : fin ? at + len : at
    chars = box.value.length
  }
  const hear = (i: number, list: Result[]) => {
    const next = heard.slice(0, i + 1).flat().length, more = i < heard.length - 1 ? list.length - heard[i].length : 0
    if (from >= next) from += more
    if (hold >= next) hold += more
    heard[i] = list
    if (hold >= 0 && heard.flat()[hold]?.isFinal) {
      put(hold + 1)
      ;(from = hold + 1), (at = box.selectionStart), (len = 0), (hold = -1)
    }
    put(heard.flat().length)
    update()
  }
  box.addEventListener("input", () => {
    if (!live.length) return
    const d = box.value.length - chars, c = box.selectionStart, all = heard.flat(), k = all.findIndex((x, i) => i >= from && !x.isFinal)
    if (c - Math.max(d, 0) >= at + len && k >= 0) (hold = from = k), (len = at + len - cut), (at = cut)
    else (from = all.length), (at = c), (len = 0), (hold = -1)
    chars = box.value.length
  })
  const dictate = () => {
    if (listening) return end(!on) // a second tap does not wait for the last words
    if (!isSecureContext) return say("Dictation works only on an https page")
    drop()
    ;(on = true), (quick = 0), (note.hidden = true), wait()
    ;(at = cut = box.selectionStart), (len = from = 0), (hold = -1), (heard = []), (chars = box.value.length)
    listen()
  }
  const listen = () => {
    const r = new Speech!(), began = Date.now(), i = heard.push([]) - 1
    let changed = began, stopped = 0
    const tick = setInterval(() => {
      const now = Date.now(), quiet = now - changed, age = now - began, some = heard[i]?.length
      if (!on) stopped ||= now // a tap on stop
      if (stopped ? now - stopped > (on && overlap ? 15e3 : 5e3) : some && quiet > 8e3) return over()
      if (!stopped && (age > (overlap ? 20e3 : 40e3) || (age > (overlap ? 10e3 : 15e3) && some && quiet > 1e3))) (stopped = now), r.stop(), overlap && listen()
    }, 250)
    // over ends one that does not end by itself: what it heard stays in the box.
    const over = () => ((r.onresult = r.onerror = r.onend = null), r.abort(), ended())
    r.lang = navigator.language
    r.interimResults = true
    r.continuous = true
    r.onresult = e => {
      if (form.hidden || !form.isConnected) return end(true) // its chat is no longer shown
      ;(changed = Date.now()), wait()
      hear(i, Array.from(e.results))
    }
    const ended = () => {
      clearInterval(tick)
      if (live.includes(r)) {
        live = live.filter(x => x !== r)
        hear(i, heard[i].map(x => ({ 0: x[0], length: 1, isFinal: true }))) // nothing in it changes now
      }
      if (listening !== r) return
      quick = !heard[i]?.length && Date.now() - began < 1000 ? quick + 1 : 0
      if (on && quick < 3 && !document.hidden && !form.hidden && form.isConnected) return listen()
      if (on && quick >= 3) say(why[last] ?? "Dictation keeps stopping")
      ;(on = false), clearTimeout(idle), (listening = null)
      update()
    }
    r.onend = ended
    // Safari ends with an error and no end event when it is not allowed; Chrome sends both.
    r.onerror = e => {
      if (listening !== r) return r.onend?.() // a new one listens
      const off = e.error === "not-allowed" || (ios && e.error === "service-not-allowed")
      if (off) refused = true
      last = e.error
      // A pause, a lost network, or the end of a segment (Safari ends one stopped with no words with "aborted"): a new one starts.
      if (e.error === "no-speech" || e.error === "network" || (stopped && on && e.error === "aborted")) return r.onend?.()
      if (on && e.error !== "aborted") say(why[e.error] ?? `Dictation stopped: ${e.error}`, off || e.error === "service-not-allowed" ? 10000 : 5000)
      on = false
      r.onend?.()
    }
    listening = r
    live.push(r)
    r.start()
    update()
  }
  // A touch on Send does not take the focus from the box, so the keyboard stays up for the next message.
  // A mouse click is as it was: the focus goes to the button.
  let keep = false
  act.onpointerdown = e => {
    keep = act.type === "submit" && e.pointerType !== "mouse" && document.activeElement === box
    if (keep) e.preventDefault()
  }
  act.onclick = () => {
    if (keep) box.focus()
    keep = false
  }
  mic.onclick = dictate

  // One message's posts end before the next one's begin: its last post wakes the agent to all of its parts.
  let queue: Promise<unknown> = Promise.resolve()
  let back = "" // the texts of failed sends put back at the head of the box
  form.onsubmit = async e => {
    e.preventDefault()
    if (!box.value.trim() && !files.length) return
    const typed = box.value, was = to, sending = files.splice(0)
    const text = was && typed.trim() ? `Replying to: "${was}"\n\n${typed}` : typed
    end(true) // what it would still hear would go in the emptied box
    // Each part is one post and one message record: the text, then each file with its type, photos shrunk.
    // A post at a time stays far under the bound of one; all but the last say more follow, so the agent
    // wakes once, to all of them. left is what has not reached the harness.
    let left: (string | File)[] = [...(text.trim() ? [text] : []), ...sending]
    const sent = queue.then(async () => {
      for (const [i, f] of sending.entries()) left[left.length - sending.length + i] = await shrink(f) // one at a time: a phone has little memory for big pictures
      const big = left.find(p => typeof p !== "string" && p.size > limit) as File | undefined
      if (big) throw new Error(`${big.name} is ${size(big.size)}, over the limit of ${limit >> 20} MiB for one post`)
      while (left.length) {
        const p = left[0], body = new FormData()
        if (typeof p !== "string") body.append("file", p, p.name)
        // A post that hangs (a phone that lost its network) ends in two minutes, so the next message is not held up for good.
        const signal = AbortSignal.timeout(120e3)
        await api(`${path(paths.AgentRecords, agent)}?via=web${left.length > 1 ? "&more=1" : ""}`, typeof p === "string" ? { text: p, signal } : { form: body, signal })
        left.shift()
      }
    })
    queue = sent.catch(() => {})
    // The box is free for the next message at once, and a chat shows this one while it is on its way.
    dispatchEvent(new CustomEvent("sending", { detail: { agent, text, files: sending, sent } }))
    box.value = back = ""
    replying("")
    chips.replaceChildren()
    chips.hidden = true
    update()
    try {
      await sent
      acted()
    } catch (err) {
      // What did not go is back in the composer, and the files. The text goes after texts put back before it,
      // in the order they were sent, and ahead of a next message begun since; its quote goes in it when the box quotes another.
      if (left[0] === text) {
        const head = box.value.startsWith(back) ? back : "", draft = box.value.slice(head.length).replace(/^\n+/, "")
        if (!box.value) replying(was)
        back = [head, was && was !== to ? text : typed].filter(Boolean).join("\n\n")
        box.value = draft ? `${back}\n\n${draft}` : back
        update()
      }
      add(sending.slice(sending.length - left.filter(p => typeof p !== "string").length))
      const some = left.length < sending.length + (text.trim() ? 1 : 0) ? " (what went before it waits for the rest)" : ""
      alert(`Not sent: ${(err as Error).message}${some}`)
    }
  }
  box.oninput = update
  box.onfocus = () => (box.enterKeyHint = fingers() ? "enter" : "send") // the on-screen key reads return, or send
  box.onkeydown = e => {
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || fingers()) return
    e.preventDefault()
    form.requestSubmit()
  }
  form.addEventListener("files", e => add((e as CustomEvent<File[]>).detail))
  box.onpaste = e => {
    const pasted = [...(e.clipboardData?.files ?? [])]
    if (pasted.length) {
      e.preventDefault()
      add(pasted)
    }
  }
  // A composer kept in the page while another one of its chat was written in shows what that one left.
  form.addEventListener("show", () => {
    end(true)
    box.value = sessionStorage.getItem(draft) ?? ""
    update()
  })
  update()
  // The composer floats (iOS glass): what is above goes on under it, padded by its height.
  // A kept project's composer hidden behind another view says nothing: its 0 would unpad the one shown.
  new ResizeObserver(() => {
    if (form.hidden || !form.isConnected) return end(true) // nothing listens for a chat not shown
    form.parentElement?.style.setProperty("--composer-h", form.offsetHeight + "px")
  }).observe(form)
  return form
}
