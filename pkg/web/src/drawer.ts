// A sheet on a phone moves as an iOS sheet does: it rises and falls on a spring, a pull down
// on its header, or on its body scrolled to the top, takes it down with the finger, and a
// let go far or fast enough closes it. A pull up stretches it a little (rubber band).

const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches

// spring gives the frames of a critically damped spring from y0 to 0 with start velocity v0 (px/ms):
// iOS's default (no bounce), response .5 s. With v0 the finger's speed carries on into the move.
function spring(y0: number, v0: number, response = 500): { frames: Keyframe[]; ms: number } {
  const w = (2 * Math.PI) / response, frames: Keyframe[] = []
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
    const { frames, ms } = spring(y, -v)
    sheet.style.transform = ""
    if (!still()) sheet.animate(frames, { duration: ms, easing: "linear" })
    scrim.style.backgroundColor = ""
    y = 0
  }
  let from: { y: number; at: number; t: number; v: number } | null = null, pulling = false
  sheet.addEventListener("touchstart", e => {
    const t = e.touches[0], target = e.target as Element
    from = phone() && e.touches.length === 1 && !target.closest("input, textarea, .tabs, [role=listbox]") ? { y: t.clientY, at: t.clientY, t: e.timeStamp, v: 0 } : null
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
    from.v = (t.clientY - from.at) / Math.max(1, e.timeStamp - from.t)
    from.at = t.clientY, from.t = e.timeStamp
    place(dy >= 0 ? dy : -h * 0.08 * (1 - 1 / (1 + (-dy / h) * 3))) // up: rubber band, at most 8% of the height
  }, { passive: false })
  const end = () => {
    if (!from || !pulling) return void (from = null)
    const v = from.v
    from = null, pulling = false
    if (y > sheet.offsetHeight * 0.3 || (v > 0.5 && y > 20)) down(v)
    else back(v)
  }
  sheet.addEventListener("touchend", end)
  sheet.addEventListener("touchcancel", end)
  return () => down()
}

// haptic taps the phone once. iOS Safari has no navigator.vibrate, but since iOS 18 a switch
// that flips gives a light tap: a hidden one, flipped through its label.
export function haptic() {
  if (navigator.vibrate) return void navigator.vibrate(10)
  const label = document.createElement("label"), box = document.createElement("input")
  box.type = "checkbox"
  box.setAttribute("switch", "")
  label.append(box)
  label.style.display = "none"
  document.body.append(label)
  label.click()
  label.remove()
}
