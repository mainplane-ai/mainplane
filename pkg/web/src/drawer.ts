// A sheet on a phone moves as an iOS sheet does: it rises and falls on a spring, a pull down
// on its header, or on its body scrolled to the top, takes it down with the finger. On let go
// the finger's direction decides: a flick down closes it and a flick up puts it back, from
// anywhere; a slow let go closes it only past 30% of its height. A pull up stretches it a
// little (rubber band).

const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches

// spring gives the frames of a critically damped spring from y0 to 0 with start velocity v0 (px/ms):
// iOS's default (no bounce), response .5 s. With v0 the finger's speed carries on into the move,
// at most as fast as keeps it from passing 0: from below, the sheet's bottom would lift off the
// screen's; from a rubber band above, it would bounce past its place.
function spring(y0: number, v0: number, response = 500): { frames: Keyframe[]; ms: number } {
  const w = (2 * Math.PI) / response, frames: Keyframe[] = []
  v0 = y0 >= 0 ? Math.max(v0, -w * y0) : Math.min(Math.max(v0, 0), -w * y0)
  let t = 0
  for (; ; t += 1000 / 60) {
    const y = (y0 + (v0 + w * y0) * t) * Math.exp(-w * t)
    frames.push({ transform: `translateY(${y}px)` })
    if (t > 60 && Math.abs(y) < 0.5) break
  }
  frames.push({ transform: "translateY(0)" })
  return { frames, ms: t }
}

// drawer makes the sheet in scrim draggable. shut takes the sheet's path away once it is down.
export function drawer(scrim: HTMLElement, shut: () => void): () => void {
  const sheet = scrim.querySelector<HTMLElement>(".sheet")!, body = sheet.querySelector<HTMLElement>(".body")!
  const phone = () => matchMedia("(max-width: 700px)").matches && !scrim.classList.contains("push")
  let y = 0
  const place = (to: number) => {
    y = to
    sheet.style.transform = `translateY(${to}px)`
    scrim.style.backgroundColor = `color-mix(in srgb, var(--color-scrim) ${100 * Math.max(0, 1 - to / sheet.offsetHeight)}%, transparent)`
  }
  // down slides the sheet off from where it is, at the finger's speed if it was let go moving.
  let closing = false // a second Esc or tap while it goes down does nothing
  const down = (v = 0) => {
    if (closing) return
    closing = true
    if (!phone() || still()) return shut()
    const h = sheet.offsetHeight, ms = Math.min(400, Math.max(180, v > 0 ? (h - y) / v : 320))
    scrim.style.pointerEvents = "none"
    sheet.animate([{ transform: `translateY(${y}px)` }, { transform: `translateY(${h}px)` }], { duration: ms, easing: v > 0 ? "cubic-bezier(.2,.6,.3,1)" : "cubic-bezier(.4,0,1,1)", fill: "forwards" })
    scrim.animate([{ backgroundColor: getComputedStyle(scrim).backgroundColor }, { backgroundColor: "transparent" }], { duration: ms, fill: "forwards" })
      .finished.then(() => scrim.isConnected && shut(), () => {}) // gone already (a back in the meantime): nothing to shut
  }
  const back = (v: number) => {
    const { frames, ms } = spring(y, v)
    sheet.style.transform = ""
    if (!still()) sheet.animate(frames, { duration: ms, easing: "linear" })
    scrim.style.backgroundColor = ""
    y = 0
  }
  // track keeps the finger's last 100 ms: its speed at the let go is over them, not over one move.
  let from: { y: number; at: number; track: { y: number; t: number }[] } | null = null, pulling = false
  sheet.addEventListener("touchstart", e => {
    const t = e.touches[0], target = e.target as Element
    from = phone() && e.touches.length === 1 && !target.closest("input, textarea, .tabs, [role=listbox]") ? { y: t.clientY, at: t.clientY, track: [] } : null
    pulling = false
  }, { passive: true })
  sheet.addEventListener("touchmove", e => {
    if (!from) return
    const t = e.touches[0], onHead = !(e.target as Element).closest(".body")
    // The body scrolls until it is at its top; then the same pull takes the sheet (scroll handoff).
    if (!pulling) {
      if (t.clientY > from.at && (onHead || body.scrollTop <= 0)) pulling = true, from.y = t.clientY, (document.activeElement as HTMLElement | null)?.blur?.(), sheet.getAnimations().forEach(a => a.cancel()) // a rise or a spring still going gives way to the finger
      else return void (from.at = t.clientY)
    }
    e.preventDefault()
    const dy = t.clientY - from.y, h = sheet.offsetHeight
    from.track.push({ y: t.clientY, t: e.timeStamp })
    while (e.timeStamp - from.track[0].t > 100) from.track.shift()
    place(dy >= 0 ? dy : -h * 0.08 * (1 - 1 / (1 + (-dy / h) * 3))) // up: rubber band, at most 8% of the height
  }, { passive: false })
  // end lets go at the finger's speed (px/ms, + is down); a finger held still 60 ms before it has none.
  const end = (e: TouchEvent) => {
    if (!from || !pulling) return void (from = null)
    const k = from.track, a = k[0], b = k[k.length - 1]
    const v = b && e.timeStamp - b.t < 60 && b.t > a.t ? (b.y - a.y) / (b.t - a.t) : 0
    from = null, pulling = false
    if (v > 0.4 || (v >= -0.4 && y > sheet.offsetHeight * 0.3)) down(v)
    else back(v)
  }
  sheet.addEventListener("touchend", end)
  sheet.addEventListener("touchcancel", end)
  return () => down()
}
