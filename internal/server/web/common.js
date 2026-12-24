import { html, mount, unmount } from '/static/ui.js';
// The API token arrives once in the page URL: as the token itself in the app's own web views, or
// as a one-time code (?c=) in a regular browser, swapped here for the token so the token never
// lands in browser history. Keep it in this tab's session storage, take it out of the address bar,
// then send it as a header.
async function redeem(code) {
  try {
    const r = await fetch('/api/session', { method: 'POST', body: JSON.stringify({ code }) });
    return r.ok ? (await r.json()).token || '' : '';
  } catch { return ''; }
}

async function takeToken() {
  const params = new URLSearchParams(location.search);
  let token = params.get('t') || '';
  if (!token && params.get('c')) token = await redeem(params.get('c'));
  try {
    if (token) sessionStorage.setItem('buddyToken', token);
    else token = sessionStorage.getItem('buddyToken') || '';
  } catch { /* storage unavailable: keep it in memory only */ }
  if (params.has('t') || params.has('c')) {
    params.delete('t');
    params.delete('c');
    const qs = params.toString();
    history.replaceState(null, '', location.pathname + (qs ? '?' + qs : '') + location.hash);
  }
  return token;
}
export const TOKEN = await takeToken();

export async function api(path, opts = {}) {
  const r = await fetch(new URL(path, location.origin), { ...opts, headers: { ...(opts.headers || {}), 'X-Buddy-Token': TOKEN } });
  if (!r.ok) throw new Error(`${r.status} ${await r.text()}`);
  return r.status === 204 ? null : r.json();
}

// The build's version for display: "v1.2.3" for releases, "dev build" (full string on hover) otherwise.
export const isRelease = (v) => /^\d+\.\d+\.\d+$/.test(v || '');
export function showVersion(el, v) {
  if (!el) return;
  el.textContent = !v ? '' : isRelease(v) ? `v${v}` : 'dev build';
  el.title = v ? `k8s-buddy ${v}` : '';
}

export const post = (path) => api(path, { method: 'POST' });

export function stream(handlers) {
  const es = new EventSource(`/api/stream?t=${encodeURIComponent(TOKEN)}`);
  for (const [name, fn] of Object.entries(handlers)) {
    es.addEventListener(name, (e) => fn(JSON.parse(e.data)));
  }
  return es;
}

export const RANK = { info: 0, notice: 1, warning: 2, critical: 3 };

export function ago(ts) {
  if (!ts) return '';
  const s = Math.max(0, (Date.now() - new Date(ts).getTime()) / 1000);
  if (s < 60) return `${Math.floor(s)}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 172800) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

export async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
  }
}

// The returned function has cancel(), which drops a call still waiting.
export function debounce(fn, ms) {
  let t;
  const d = (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
  d.cancel = () => clearTimeout(t);
  return d;
}

// askDialog shows an in-page question (the Mac app's web view doesn't show window.confirm) and
// resolves with the key of the button picked, or null for Escape, the ✕ or a click outside.
// buttons: [{ key, label, kind: 'primary' | 'danger' | '' }], in display order.
let askOpen = null; // the open dialog's close function
export function askDialog({ title, text, buttons }) {
  askOpen?.(null); // a newer question replaces an open one, which counts as Cancel
  const prev = document.activeElement;
  const m = document.createElement('div');
  m.className = 'ask-modal';
  document.body.appendChild(m);
  return new Promise((resolve) => {
    const done = (k) => { askOpen = null; unmount(m); m.remove(); document.removeEventListener('keydown', key, true); prev?.focus?.(); resolve(k || null); };
    askOpen = done;
    const key = (e) => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); done(null); }
      if (e.key === 'Tab') { // keep focus inside
        const bs = [...m.querySelectorAll('button')];
        const i = bs.indexOf(document.activeElement);
        e.preventDefault();
        bs[(i + (e.shiftKey ? -1 : 1) + bs.length) % bs.length].focus();
      }
    };
    document.addEventListener('keydown', key, true);
    mount(m, html`<div class="tag-scrim" data-k="" onClick=${() => done(null)}></div>
      <div class="tag-box ask-box" role="alertdialog" aria-modal="true" aria-labelledby="askT" aria-describedby="askD">
        <div class="tag-head"><b id="askT">${title}</b><span class="muted" id="askD">${text}</span></div>
        <div class="tag-foot"><span class="spacer"></span>${buttons.map((b) => html`<button class=${`btn sm ${b.kind || ''}`} data-k=${b.key} onClick=${() => done(b.key)}>${b.label}</button>`)}</div>
      </div>`);
    (m.querySelector('.btn.primary') || m.querySelector('.btn'))?.focus();
  });
}

// Display size (Settings → Appearance): makes the overview, its drawers and the panel smaller or
// larger. In the app's own windows the web view zooms (window.buddyNative; crisp text, and the
// app sizes its windows for it); in a browser the page zooms itself with CSS, and whatever is
// placed at mouse or element coordinates divides by cssZoom().
export const DISPLAY_SIZES = [67, 75, 80, 90, 100, 110, 125, 150, 175, 200];
// On Windows the pages show 12% larger at 100%: they are sized for macOS (13.5px text in SF Pro),
// which reads small at Windows' 96 dpi. The app's web views do it natively, a browser with CSS.
const onWindows = /^win/i.test(navigator.userAgentData?.platform || navigator.platform || '');
export function applyDisplaySize(pct) {
  const p = DISPLAY_SIZES.includes(pct) ? pct : 100;
  window.buddyDisplaySize = p;
  if (window.buddyNative) return;
  const z = (p / 100) * (onWindows ? 1.12 : 1);
  document.documentElement.style.zoom = z === 1 ? '' : String(z);
  window.buddyCssZoom = z;
}
// cssZoom is the page's own CSS zoom (1 in the app's windows): screen pixels in, page pixels out.
export const cssZoom = () => window.buddyCssZoom || 1;
