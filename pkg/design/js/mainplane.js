// The Mainplane design system scripts: icons and component behaviors. Served at /web/ds/1/mainplane.js.
import "../icons/icons.js";
import "../components/checkbox/checkbox.js";
import "../components/slider/slider.js";
import "../components/stepper/stepper.js";
import "../components/text-field/text-field.js";
import "../components/search-field/search-field.js";
import "../components/model-picker/model-picker.js";
import "../components/context-menu/context-menu.js";
import "../components/tooltip/tooltip.js";
import "../components/scrollbar/scrollbar.js";
import "../components/composer/composer.js";
import "../components/needs-card/needs-card.js";
// <mp-glass-host> elements get their renderer, glass.js beside this file, only on a page that has one.
if (document.querySelector("mp-glass-host")) import(new URL("glass.js", document.currentScript.src).href);
