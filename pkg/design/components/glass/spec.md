# Glass
The material of controls that float over content: the page under them is bent at the rim, frosted and lit. class="glass" (clear: class="glass clear").

Matched native iOS 27.2 glass (.regular and .clear) by measurement: structured-light patterns behind seven glass shapes were captured in light and dark, decoded into per-pixel bend, blur and colour fields, and every number here was fitted to those fields.

## CSS notes
- `.glass` alone is CSS and needs no script: the backdrop frosted (a tight lobe plus a broad one for regular) and colour-mapped, a 0.5 px edge and a 1 px shine. No bend. Numbers are those of a 44 px control; every glass control is that size or smaller.
- Inside `<mp-glass-host>`, on a browser with WebGPU, the shader draws the glass instead: bend, the two frost lobes, the colour map and the rim light, sized per control.
  - Tier A (WebGPU + HTML-in-canvas, Chromium): the host's other children are drawn into a texture at each paint. They stay real DOM: clicks, selection, focus and scrolling work.
  - Tier M (WebGPU): a host whose content is one img, canvas or video reads it directly.
  - Else the CSS glass.
- The host draws only when its content paints or a glass moves. Nothing runs while the page is still.
- A glass must not be inside the host's content: the host keeps every child that is or holds a glass outside the drawn content.
- The glass uses its own ::before and ::after.
- Reduce Transparency: the solid floating fill. Increase Contrast: the solid contrast glass with its strong edge.
- A host picks its tier when it connects. A later change of those settings reaches the CSS glass at once and a host's glasses at the next load.

## Choices
- Chosen: Fitted to native renders. Other option: Port a web library's numbers. (Every number traces to a fit log.)
- Chosen: One material in two variants (regular, clear), as iOS. Other option: A tinted variant. (iOS 27 has none.)
- Chosen: CSS glass without a script. Other option: Script for every tier. (Works in dashboards and before the script loads.)
