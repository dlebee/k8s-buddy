// Shared Preact pieces for the screens: the page head, the scope chip and the pickers.
import { html, useRef, useLayoutEffect } from '/static/ui.js';
import { scope, Picker, TagPicker } from '/static/scope.js';

export function Head({ title, sub, children }) {
  return html`<div class="page-head"><div><h1>${title}</h1>${sub && html`<p>${sub}</p>`}</div><div class="spacer"></div>${children}</div>`;
}

// ScopeChip says how many clusters the scope narrows the screen to, with a one-click reset
// (the click is handled by app.js's delegated [data-scope-clear] listener).
export function ScopeChip({ total }) {
  const n = scope.clusters.size;
  return n > 0 ? html`<div class="scope-chip">Showing ${n} of ${total} clusters <button type="button" data-scope-clear>Show all</button></div>` : null;
}

// Island gives build(el) an element Preact never touches: only for a canvas (the Exposure map). build runs again only when deps change;
// the cleanup it returns, if any, runs before that and when the island goes away.
export function Island({ build, deps = [], tag = 'span', class: cls = '' }) {
  const ref = useRef(null);
  useLayoutEffect(() => build(ref.current), deps);
  return tag === 'div' ? html`<div class=${cls} ref=${ref}></div>` : html`<span class=${`ui-island ${cls}`} ref=${ref}></span>`;
}

// Pickers shows the shared tag, cluster and (with namespaces) namespace pickers. app.js registers
// the clusters' tags and the tag editor, so modules can use them without importing app.js.
let tagInfo = () => ({ byCluster: {}, byTag: {}, manage: () => {} });
export function registerPickers(info) { tagInfo = info; }

export function Pickers({ clusters, namespaces = null, namespaced = true }) {
  const { byCluster, byTag, manage } = tagInfo();
  return html`<${TagPicker} tagMap=${byTag} onManage=${manage} />
    <${Picker} kind="clusters" options=${clusters.map((value) => ({ value, tags: byCluster[value] }))} />
    ${namespaces && html`<${Picker} kind="namespaces" options=${namespaces.map((value) => ({ value }))} disabled=${!namespaced}
      note="This kind is cluster-wide, so the namespace filter doesn't apply" />`}`;
}
