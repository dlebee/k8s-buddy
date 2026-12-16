// Shared Preact pieces for the screens: the page head, the scope chip, and islands for the parts
// that still build their own DOM (the cluster/namespace pickers, charts).
import { html, useRef, useLayoutEffect } from '/static/ui.js';
import { scope } from '/static/scope.js';

export function Head({ title, sub, children }) {
  return html`<div class="page-head"><div><h1>${title}</h1>${sub && html`<p>${sub}</p>`}</div><div class="spacer"></div>${children}</div>`;
}

// ScopeChip says how many clusters the scope narrows the screen to, with a one-click reset
// (the click is handled by app.js's delegated [data-scope-clear] listener).
export function ScopeChip({ total }) {
  const n = scope.clusters.size;
  return n > 0 ? html`<div class="scope-chip">Showing ${n} of ${total} clusters <button type="button" data-scope-clear>Show all</button></div>` : null;
}

// Island gives build(el) an element Preact never touches. build runs again only when deps change;
// the cleanup it returns, if any, runs before that and when the island goes away.
export function Island({ build, deps = [], tag = 'span', class: cls = '' }) {
  const ref = useRef(null);
  useLayoutEffect(() => build(ref.current), deps);
  return tag === 'div' ? html`<div class=${cls} ref=${ref}></div>` : html`<span class=${`ui-island ${cls}`} ref=${ref}></span>`;
}

// Pickers shows the shared tag, cluster and (with namespaces) namespace pickers. app.js registers
// how they're built (it knows the clusters' tags), so modules can use them without importing app.js.
let mountPickers = null, pickersKey = () => '';
export function registerPickers(mount, key) { mountPickers = mount; pickersKey = key; }

export function Pickers({ clusters, namespaces = null, namespaced = true }) {
  // Rebuilt when the choices, the clusters' tags or the scope change, so the buttons' text is current.
  const key = [clusters.join('\n'), namespaces?.join('\n'), namespaced, pickersKey(),
    [...scope.clusters].join('\n'), [...scope.namespaces].join('\n'), [...scope.tags].join('\n')].join('|');
  return html`<${Island} deps=${[key]} build=${(el) => {
    el.innerHTML = '<span data-pick="clusters"></span>' + (namespaces ? '<span data-pick="namespaces"></span>' : '');
    mountPickers(el, clusters, namespaces || [], { namespaced });
  }} />`;
}
