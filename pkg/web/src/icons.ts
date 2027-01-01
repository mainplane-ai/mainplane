// The icons of the sections of Settings, one family on a grid of 60: a tile lit from the top, on it a white symbol of
// 4.5 px lines and solid shapes. A hole in a symbol has the tile's own color.
// Gray is the server itself, the accent is what the user connects or controls.

const squircle = (i: number) => { const s = 60 - i, r = 21, k = 5.2; return `M${i + r} ${i}H${s - r}C${s - k} ${i} ${s} ${i + k} ${s} ${i + r}V${s - r}C${s} ${s - k} ${s - k} ${s} ${s - r} ${s}H${i + r}C${i + k} ${s} ${i} ${s - k} ${i} ${s - r}V${i + r}C${i} ${i + k} ${i + k} ${i} ${i + r} ${i}Z` }
const line = 'fill="none" stroke="#fff" stroke-width="4.5" stroke-linecap="round" stroke-linejoin="round"'
const hole = (width: number) => `fill="none" stroke="url(#tile)" stroke-width="${width}" stroke-linecap="round"`

const symbols = {
  general: `<path ${line} d="M15 22.5h11M42 22.5h3M15 37.5h3M34 37.5h11"/><circle cx="34" cy="22.5" r="5.75" ${line}/><circle cx="26" cy="37.5" r="5.75" ${line}/>`, // sliders
  update: `<path ${line} d="M30 14.5v20M21.5 26.5 30 35l8.5-8.5M17 44.5h26"/>`, // an arrow onto a line
  providers: `<path ${line} d="M23.5 13.5v8M36.5 13.5v8M30 40v7"/><path fill="#fff" d="M17 22.5a2.25 2.25 0 0 1 2.25-2.25h21.5A2.25 2.25 0 0 1 43 22.5v5a13 13 0 0 1-26 0z"/>`, // a plug
  workers: `<rect x="13" y="15" width="34" height="13.5" rx="4" fill="#fff"/><rect x="13" y="31.5" width="34" height="13.5" rx="4" fill="#fff"/><path ${hole(4.8)} d="M20.5 21.75h0M20.5 38.25h0"/><path ${hole(3)} d="M31.5 21.75h8.5M31.5 38.25h8.5"/>`, // a rack
  devices: `<path fill="#fff" d="M17 16.5h22a4 4 0 0 1 4 4V36H13V20.5a4 4 0 0 1 4-4z"/><path ${line} d="M10.5 41.25h22"/><rect x="33.5" y="23.5" width="16" height="24.5" rx="4.5" fill="#fff" stroke="url(#tile)" stroke-width="3"/><path ${hole(2.5)} d="M39.75 43.25h3.5"/>`, // a laptop and a phone
  instructions: `<rect x="15.5" y="12" width="29" height="36" rx="5" fill="#fff"/><path ${hole(3.5)} d="M22.5 21.5h15M22.5 29.5h15M22.5 37.5h8"/>`, // a page
  privacy: `<path fill="#fff" d="M30 11.5c4.2 3 8.9 4.6 13.8 4.9.9.05 1.7.8 1.7 1.8v10.6c0 9-6 15.6-14.5 19.3a2.6 2.6 0 0 1-2 0C20.5 44.4 14.5 37.8 14.5 28.8V18.2c0-1 .8-1.75 1.7-1.8 4.9-.3 9.6-1.9 13.8-4.9z"/><path ${hole(8.5)} d="M30 26.5h0"/><path ${hole(3.5)} d="M30 28v7.5"/>`, // a shield with a keyhole
}
export type Tile = keyof typeof symbols

// tile is the icon as a picture of its own: the ids in it are its own too.
export function tile(name: Tile): HTMLImageElement {
  const [top, end] = name === "general" || name === "update" ? ["#8A999F", "#5F7077"] : ["#2BADCB", "#00809C"]
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 60 60"><linearGradient id="tile" gradientUnits="userSpaceOnUse" x1="0" y1="0" x2="0" y2="60"><stop stop-color="${top}"/><stop offset="1" stop-color="${end}"/></linearGradient><path fill="url(#tile)" d="${squircle(0)}"/><path fill="none" stroke="#fff" stroke-opacity=".22" d="${squircle(0.5)}"/>${symbols[name]}</svg>`
  return Object.assign(new Image(), { className: "tile", alt: "", src: "data:image/svg+xml," + encodeURIComponent(svg) })
}
