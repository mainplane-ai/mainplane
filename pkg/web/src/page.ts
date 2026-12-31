// The parts of a settings page, each made here only: a page is a title, then groups of rows.

import { h, icon } from "./api"
import { type Server, needs, server } from "./server"

// Page is one page of Settings. A page with a card has its title there, and in the bar once the card is scrolled away.
// One that is kept is not drawn again when the server says something new: it holds what the user does in it.
export type Page = { title: string; body: HTMLElement[]; card?: boolean; kept?: boolean }

type Row = { icon?: Element; sub?: string; to?: string; act?: (e: Event) => void; cls?: string }
// row is its name, then a value or a control. With to it is a link, with act a button.
export function row(name: string, end: Element | string = "", o: Row = {}): HTMLElement {
  const tag = o.to ? "a" : o.act ? "button" : end instanceof Element && end.matches("input, textarea") ? "label" : "div"
  const el = h(tag as "a", { className: "form-row " + (o.cls ?? "") },
    ...(o.icon ? [h("span", { className: "lead" }, o.icon)] : []),
    h("span", { className: "row-main" }, h("b", null, name), ...(o.sub ? [h("small", null, o.sub)] : [])),
    ...(end instanceof Element ? [end] : end ? [h("span", { className: "value" }, end)] : []))
  if (o.to) el.href = o.to
  if (o.act) el.onclick = o.act
  return el
}

// link is the row of a page of Settings, with the badge of what waits there.
export function link(name: string, route: string, end = "", o: Row = {}): HTMLElement {
  const el = row(name, end, { ...o, to: "/settings/" + route })
  const why = needs().filter(([r]) => r === route || r.startsWith(route + "/")).map(([, words]) => words)
  if (why.length) {
    el.append(h("span", { className: "badge danger" }, String(why.length)))
    el.ariaLabel = [name, ...new Set(why)].join(", ")
  }
  el.append(Object.assign(icon("chevron-right"), { className: "chev" }))
  return el
}

export const section = (label: string, ...rows: HTMLElement[]) => [...(label ? [h("p", { className: "section-l", hidden: !rows.length }, label)] : []), h("div", { className: "form", hidden: !rows.length }, ...rows)]
export const note = (text: string) => h("p", { className: "note" }, text)
export const card = (tile: Element, title: string, words: string) => h("div", { className: "card" }, tile, h("h1", null, title), h("p", null, words))
export const actions = (...buttons: HTMLElement[]) => h("div", { className: "actions" }, ...buttons)

// notice is what is wrong with the page's thing, over its rows.
export const notice = (text: string, ...act: HTMLElement[]) => section("", h("div", { className: "form-row notice" }, h("span", { className: "badge danger" }, "!"), h("span", { className: "row-main" }, h("b", null, text)), ...act))

// of is a page made of parts of the server. Until they came it says so, or why one did not.
export const of = (page: (name: string) => Page | null, ...parts: (keyof Server)[]) => (name: string): Page | null => {
  const missing = parts.filter(p => !server[p]), why = missing.map(p => server.wrong[p]).find(Boolean)
  return !missing.length ? page(name) : why ? { title: "", body: notice(why) } : { title: "Loading…", body: [] }
}

// attempt runs what a form or a button does, and shows what went wrong.
export const attempt = (fn: () => Promise<unknown>) => (e: Event) => {
  e.preventDefault()
  fn().catch(alert)
}
