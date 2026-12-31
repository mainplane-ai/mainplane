// What an account has used of its plan: a small dial for each limit in the list, a large one on the account's page.

import { get, h, icon } from "./api"
import { type AccountInfo, type PlanUsage, type UsageWindow, path, paths } from "./api.gen"
import { row, section } from "./page"
import { changed } from "./server"

// vendors are the offers that are a plan, with the page where its vendor shows the usage.
const vendors: Record<string, string> = {
  "claude-code": "https://claude.ai/settings/usage",
  chatgpt: "https://chatgpt.com/settings/usage",
  "xai-oauth": "https://grok.com/dashboard/usage",
  "opencode-go": "https://opencode.ai/console",
}
const names: Record<string, [string, string]> = { "5h": ["5hr", "5 Hours"], week: ["Week", "Week"], fable_week: ["Fable", "Fable Week"], month: ["Month", "Month"] }

// used is what the server last said of an account. A page that shows it asks again each minute, and is drawn again with the
// answer. A vendor that gives none has no dials.
const known = new Map<string, PlanUsage & { asked: number }>()
export function used(offer: string, provider: string, a: AccountInfo): PlanUsage {
  const u = known.get(a.id) ?? { windows: [], asked: 0 }
  if (vendors[offer] && Date.now() - u.asked > 60e3) {
    known.set(a.id, { ...u, asked: Date.now() })
    void get<PlanUsage>(path(paths.ProviderUsage, provider) + "?account=" + a.id).catch((): PlanUsage => ({ windows: [] })).then(now => {
      known.set(a.id, { ...now, asked: Date.now() })
      changed()
    })
  }
  return u
}

// when is a reset's time: the hour of one that is near, else the day.
function when(resets: string, hour: string) {
  const d = new Date(resets), away = +d - Date.now(), at = (o: Intl.DateTimeFormatOptions) => d.toLocaleString(undefined, o)
  if (away < 12 * 36e5 || d.toDateString() === new Date().toDateString()) return at({ hour: "numeric", minute: d.getMinutes() ? "2-digit" : undefined })
  return away < 6.5 * 864e5 ? at({ weekday: "short" }) + (hour && " " + at({ hour: "numeric" })) : at({ month: "short", day: "numeric" })
}

const full = (w: UsageWindow) => w.percent === 100
function arc({ percent }: UsageWindow) {
  const el = h("span", { className: "arc" }), line = (more: string) => `<path d="M7.4 24.6A12 12 0 1 1 24.6 24.6"${more}/>`
  el.innerHTML = `<svg viewBox="0 0 32 32" aria-hidden="true">${line("")}${percent === undefined ? "" : line(` pathLength="100" stroke-dasharray="${percent || .01} 200"`)}</svg>`
  return el
}

export const meters = (windows: UsageWindow[]) => !windows.length ? "" : h("span", { className: "meters" }, ...windows.map(w =>
  h("span", { className: full(w) ? "full" : "", role: "img", ariaLabel: `${names[w.name][1]} ${w.percent ?? "unknown"}${w.percent === undefined ? "" : "%"}` },
    arc(w), h("small", null, full(w) && w.resets ? when(w.resets, "") : names[w.name][0]))))

// usage is the large dials, and the way to the vendor's own page.
export const usage = (offer: string, windows: UsageWindow[]) => section(windows.length ? "Usage" : "",
  ...(windows.length ? [h("div", { className: "usage" }, ...windows.map(w => h("div", { className: full(w) ? "full" : "" },
    h("span", { className: "dial" }, arc(w), h("b", null, String(w.percent ?? "–"), ...(w.percent === undefined ? [] : [h("i", null, "%")]))),
    h("b", null, names[w.name][1]), ...(w.resets ? [h("small", null, "Resets " + when(w.resets, "hour"))] : []))))] : []),
  ...(vendors[offer] ? [row("Manage Usage", icon("external"), { to: vendors[offer], cls: "link" })] : []))
