// Preact rendering for the screens that have moved to it. Templates are htm tagged templates
// (html`<div class=${x}>…</div>`), so there is still no build step: the files in vendor/ are the
// Preact, Preact hooks and htm releases from npm (see vendor/README.md).
//
// Preact updates the DOM in place instead of replacing it, so a screen that refreshes every few
// seconds keeps what the user has open in it (a picker, focus, a hovered card).
import { h, render, Fragment } from '/static/vendor/preact.js';
import htm from '/static/vendor/htm.js';

export { Fragment };
import { useRef, useLayoutEffect } from '/static/vendor/preact-hooks.js';
export { useState, useEffect, useLayoutEffect, useRef, useMemo, useCallback } from '/static/vendor/preact-hooks.js';
export const html = htm.bind(h);

// unzoom turns on-screen pixels (getBoundingClientRect, clientX, innerWidth) into CSS pixels for a
// style. They differ only when the page scales itself with CSS zoom (Display size in a browser; the
// Mac app zooms its web view instead, where this returns v unchanged).
export const unzoom = (v) => v / (parseFloat(document.documentElement.style.zoom) || 1);

const mounted = new WeakSet();

// mount renders a Preact tree into el, updating what an earlier mount put there.
// An element Preact doesn't hold yet is emptied first, so HTML a string-based screen left in it
// doesn't stay behind.
export function mount(el, vnode) {
  if (!mounted.has(el)) el.replaceChildren();
  mounted.add(el);
  render(vnode, el);
}

// unmount removes a Preact tree from el and runs its cleanups.
export function unmount(el) {
  if (!el || !mounted.has(el)) return;
  mounted.delete(el);
  render(null, el);
}

// mountScreen renders a whole screen into the page's view. Screens that haven't moved to Preact
// still replace view.innerHTML, which detaches the Preact root; the next Preact screen then
// unmounts that old root and starts a fresh one. The root is display:contents, so the page lays
// out exactly as when the screen's HTML sat directly in the view.
let screenRoot = null;
export function mountScreen(view, vnode) {
  if (!screenRoot || screenRoot.parentNode !== view) {
    if (screenRoot) unmount(screenRoot);
    screenRoot = document.createElement('div');
    screenRoot.className = 'ui-screen';
    view.replaceChildren(screenRoot);
  }
  mount(screenRoot, vnode);
}

// Layer renders its children into an element at the end of <body>, for popovers and dialogs that
// must sit above everything (position: fixed would be thrown off by a transformed ancestor).
export function Layer({ children }) {
  const host = useRef(null);
  if (!host.current) { host.current = document.createElement('div'); host.current.className = 'ui-layer'; }
  useLayoutEffect(() => { document.body.appendChild(host.current); return () => { render(null, host.current); host.current.remove(); }; }, []);
  useLayoutEffect(() => { render(children, host.current); });
  return null;
}
