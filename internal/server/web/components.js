// Shared Preact pieces for the screens: the page head, the scope chip and the pickers.
import { html, useRef, useLayoutEffect, useState, useEffect } from '/static/ui.js';
import { api } from '/static/common.js';
import { scope, Picker, TagPicker, clearScope } from '/static/scope.js';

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

// Clear filters shows while any filter is on: a tag, cluster or namespace pick, or one of the screen's
// own (filtered), which onClear resets. It runs before the scope is cleared, whose redraw shows both.
export function Pickers({ clusters, namespaces = null, namespaced = true, filtered = false, onClear = null }) {
  const { byCluster, byTag, manage } = tagInfo();
  const nsShown = !!namespaces && namespaced;
  const on = filtered || scope.tags.size > 0 || scope.clusters.size > 0 || (nsShown && scope.namespaces.size > 0);
  const clear = () => {
    // A search box still focused keeps its text through the redraw (WebKit doesn't move focus to a
    // clicked button), so let go of it first.
    document.activeElement?.blur?.();
    onClear?.();
    clearScope({ keepNamespaces: !namespaces });
  };
  return html`<${TagPicker} tagMap=${byTag} onManage=${manage} />
    <${Picker} kind="clusters" options=${clusters.map((value) => ({ value, tags: byCluster[value] }))} />
    ${namespaces && html`<${Picker} kind="namespaces" options=${namespaces.map((value) => ({ value }))} disabled=${!namespaced}
      note="This kind is cluster-wide, so the namespace filter doesn't apply" />`}
    ${on && html`<button type="button" class="btn sm clear-filters" data-clear-filters title="Show everything again: no tag, cluster or namespace picked, and this screen's own filters off" onClick=${clear}>✕ Clear filters</button>`}`;
}

// The app waiting to pair, from the latest summary: shown with the other notifications ("Needs a
// look", Alerts, the panel) until it's answered, times out, or the app stops waiting.
export const pairing = { request: null };

// PairAlertRow is a pairing request as an alert entry: Approve / Deny and the time left. It's
// styled like the alerts around it (variant "panel" for the menu bar panel's list).
export function PairAlertRow({ kr, variant = 'overview' }) {
  const [now, setNow] = useState(Date.now());
  const [busy, setBusy] = useState(false);
  useEffect(() => { const t = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(t); }, []);
  const left = Math.max(0, Math.round((new Date(kr.expiresAt) - now) / 1000));
  const clock = left > 0 ? `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')} left` : 'time is up';
  const answer = async (e, allow) => {
    e.stopPropagation();
    setBusy(true);
    try {
      await api(`/api/mcp/pair-request/${encodeURIComponent(kr.id)}`, { method: 'POST', body: JSON.stringify({ allow }) });
      window.buddyToast?.(allow ? `Paired ${kr.app}` : `Didn't pair ${kr.app}`);
    } catch (err) { window.buddyToast?.(err.message.replace(/^\d+ /, '')); setBusy(false); }
  };
  const title = `“${kr.app}” wants to pair with k8s-buddy to read your clusters through MCP`;
  const detail = 'A program on this computer asked, and named itself. Approve only if you just started it: it gets its own read-only key, which you can take back in Settings → MCP.';
  const buttons = html`<button class=${variant === 'panel' ? '' : 'btn sm primary'} data-pair="approve" disabled=${busy || left === 0} onClick=${(e) => answer(e, true)}>Approve</button>
    <button class=${variant === 'panel' ? '' : 'btn sm'} data-pair="deny" disabled=${busy} onClick=${(e) => answer(e, false)}>Deny</button>`;
  if (variant === 'panel') {
    return html`<div class="item sev-warning open pair-item" data-pair-id=${kr.id}>
      <div class="bar"></div>
      <div class="meta"><span class="chip">pairing</span><span>${clock}</span></div>
      <div class="title">${title}</div>
      <div><div class="detail">${detail}</div><div class="more"><div class="actions">${buttons}</div></div></div>
    </div>`;
  }
  return html`<div class="alert warning pair-alert" data-pair-id=${kr.id}>
    <div class="stripe"></div>
    <div>
      <div class="meta"><span class="pill warn">pairing</span><span>a program on this computer asked</span><span>${clock}</span></div>
      <div class="title">${title}</div>
      <div class="detail">${detail}</div>
    </div>
    <div class="actions">${buttons}</div></div>`;
}
