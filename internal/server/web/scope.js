// The cluster/namespace scope shared by every screen, remembered across reloads, plus its picker.
import { html, Layer, useState, useRef, useLayoutEffect, useEffect } from '/static/ui.js';
import { cssZoom } from '/static/common.js';

const KEY = 'buddyScope';
// tags: the tag filter. Picking tags selects the clusters carrying them (so every screen, which
// filters by clusters, follows); picking clusters by hand clears the tag filter.
export const scope = { clusters: new Set(), namespaces: new Set(), tags: new Set() };

try {
  const saved = JSON.parse(localStorage.getItem(KEY) || '{}');
  scope.clusters = new Set(saved.clusters || []);
  scope.namespaces = new Set(saved.namespaces || []);
  scope.tags = new Set(saved.tags || []);
} catch { /* storage unavailable: start unscoped */ }

function save(notify = true) {
  try { localStorage.setItem(KEY, JSON.stringify({ clusters: [...scope.clusters], namespaces: [...scope.namespaces], tags: [...scope.tags] })); } catch { /* ignore */ }
  if (notify) document.dispatchEvent(new CustomEvent('buddy:scope'));
}

export function setScope(kind, values, { notify = true } = {}) {
  scope[kind] = new Set(values);
  if (kind === 'clusters') scope.tags = new Set();
  save(notify);
}

// clearScope drops the tag and cluster filters, and the namespace filter too unless keepNamespaces
// (a screen without a namespace picker leaves the one it can't show alone). One save, one redraw.
export function clearScope({ keepNamespaces = false } = {}) {
  scope.tags = new Set();
  scope.clusters = new Set();
  if (!keepNamespaces) scope.namespaces = new Set();
  save();
}

// setTags filters to the clusters carrying any of `tags`. tagMap: tag → cluster names.
export function setTags(tags, tagMap, { notify = true } = {}) {
  scope.tags = new Set(tags);
  scope.clusters = new Set([...scope.tags].flatMap((t) => tagMap[t] || []));
  save(notify);
}

// refreshTags re-derives the cluster selection after tags were edited (a cluster gained or lost one).
export function refreshTags(tagMap) {
  if (!scope.tags.size) return;
  const keep = [...scope.tags].filter((t) => tagMap[t]);
  setTags(keep, tagMap, { notify: false });
}

// Only one picker is open at a time: opening another closes this one (without applying it).
let closeOpen = null;

// Popover holds a picker's dropdown: placed under its button, closed by a click outside (which
// applies it) or Escape (which doesn't).
function Popover({ anchor, cls, onOutside, onEscape, children }) {
  const ref = useRef(null);
  useLayoutEffect(() => {
    const r = anchor.getBoundingClientRect(), pop = ref.current, z = cssZoom();
    pop.style.top = `${(r.bottom + 6) / z}px`;
    pop.style.left = `${Math.max(8, Math.min(r.left, innerWidth - pop.offsetWidth * z - 8)) / z}px`;
  }, []);
  useEffect(() => {
    const outside = (e) => { if (ref.current && !ref.current.contains(e.target) && !anchor.contains(e.target)) onOutside(); };
    const keys = (e) => onEscape && onEscape(e);
    document.addEventListener('mousedown', outside, true);
    document.addEventListener('keydown', keys, true);
    return () => { document.removeEventListener('mousedown', outside, true); document.removeEventListener('keydown', keys, true); };
  });
  return html`<${Layer}><div class=${cls} ref=${ref}>${children}</div><//>`;
}

// useDraft keeps a picker's ticks in a ref, so Apply right after another click sees that click's
// change even before the popover has re-rendered.
function useDraft(initial) {
  const ref = useRef(null);
  if (!ref.current) ref.current = new Set(initial);
  const [, redraw] = useState(0);
  const set = (fn) => { const n = new Set(ref.current); fn(n); ref.current = n; redraw((x) => x + 1); };
  return [ref, set];
}

// usePopover: open state for a picker, with the one-at-a-time rule.
function usePopover() {
  const [open, setOpen] = useState(false);
  const close = () => { setOpen(false); if (closeOpen === close) closeOpen = null; };
  useEffect(() => () => { if (closeOpen === close) closeOpen = null; }, []);
  const show = () => { closeOpen?.(); closeOpen = close; setOpen(true); };
  return [open, show, close];
}

// TagPicker: a "# Tags" button that filters every screen by your cluster tags. With no tags yet it
// opens the tag editor instead. tagMap: tag → cluster names.
export function TagPicker({ tagMap, onManage }) {
  const ref = useRef(null);
  const [open, show, close] = usePopover();
  const tags = Object.keys(tagMap).sort();
  const sel = [...scope.tags].filter((t) => tagMap[t]);
  const text = !tags.length ? 'Tags' : !sel.length ? 'All tags' : sel.length === 1 ? '#' + sel[0] : `${sel.length} tags`;
  const click = (e) => { e.stopPropagation(); if (!tags.length) return onManage(); open ? close() : show(); };
  return html`<div class="ms" ref=${ref}><button type="button" class=${`input ms-btn ${sel.length ? 'active' : ''}`} title=${tags.length ? 'Filter by your cluster tags' : 'Tag your clusters to filter by them'} onClick=${click}>
    <span class="ms-ico">#</span><span class="ms-text">${text}</span><span class="ms-chev">${tags.length ? '▾' : '+'}</span></button>
    ${open && html`<${TagPop} anchor=${ref.current} tags=${tags} tagMap=${tagMap} sel=${sel} close=${close} onManage=${onManage} />`}</div>`;
}

function TagPop({ anchor, tags, tagMap, sel, close, onManage }) {
  const [ref, set] = useDraft(sel);
  const draft = ref.current;
  const changed = (d) => d.size !== sel.length || [...d].some((t) => !sel.includes(t));
  const apply = (d = ref.current) => { close(); if (changed(d)) setTags([...d], tagMap); };
  const toggle = (t, on) => set((n) => (on ? n.add(t) : n.delete(t)));
  return html`<${Popover} anchor=${anchor} cls="ms-pop" onOutside=${() => apply()}>
    <div class="ms-actions"><button type="button" data-all onClick=${() => set((n) => n.clear())}>All tags</button><span class="ms-count">${draft.size ? `${draft.size} selected` : 'showing all clusters'}</span></div>
    <div class="ms-list">${tags.map((t) => html`<label class="ms-item" key=${t}><input type="checkbox" value=${t} checked=${draft.has(t)} onChange=${(e) => toggle(t, e.target.checked)} /><span class="ms-name">#${t}</span><small>${tagMap[t].length} cluster${tagMap[t].length === 1 ? '' : 's'}</small><button type="button" class="ms-only" data-only=${t} onClick=${(e) => { e.preventDefault(); apply(new Set([t])); }}>only</button></label>`)}</div>
    <div class="ms-foot"><button type="button" class="btn sm" data-manage onClick=${() => { close(); onManage(); }}>Manage tags…</button><span class="spacer"></span><button type="button" class="btn sm primary" data-apply onClick=${() => apply()}>Apply</button></div>
  <//>`;
}

export const scopeParam = (kind) => [...scope[kind]].join(',');
export const inScope = (kind, value) => !scope[kind].size || !value || scope[kind].has(value);

// pruneClusters drops selected clusters that no longer exist (removed from kubeconfig or excluded).
export function pruneClusters(names) {
  const valid = new Set(names);
  const kept = [...scope.clusters].filter((c) => valid.has(c));
  if (kept.length !== scope.clusters.size) setScope('clusters', kept, { notify: false });
}

const NOUN = { clusters: 'cluster', namespaces: 'namespace' };

// Picker is a button that opens a searchable multi-select. Changes apply when it closes, so
// ticking several boxes reloads the view once. options: [{ value, sub, tags }]
export function Picker({ kind, options, disabled = false, note = '' }) {
  const ref = useRef(null);
  const [open, show, close] = usePopover();
  const sel = scope[kind];
  const text = !sel.size ? `All ${NOUN[kind]}s` : sel.size === 1 ? [...sel][0] : `${sel.size} ${NOUN[kind]}s`;
  return html`<div class="ms" ref=${ref}><button type="button" class=${`input ms-btn ${sel.size ? 'active' : ''}`} disabled=${disabled}
      title=${disabled ? note : [...sel].join(', ') || `All ${NOUN[kind]}s`} onClick=${(e) => { e.stopPropagation(); open ? close() : show(); }}>
      <span class="ms-ico">${kind === 'clusters' ? '⎈' : '▤'}</span><span class="ms-text">${text}</span><span class="ms-chev">▾</span></button>
    ${open && html`<${PickerPop} anchor=${ref.current} kind=${kind} options=${options} close=${close} />`}</div>`;
}

function PickerPop({ anchor, kind, options, close }) {
  const [ref, set] = useDraft(scope[kind]);
  const draft = ref.current;
  const [q, setQ] = useState('');
  const search = useRef(null);
  useLayoutEffect(() => { search.current.focus(); }, []);
  // Keep selections that this screen has no data for, so they aren't lost on the next screen.
  const extra = [...scope[kind]].filter((v) => !options.some((o) => o.value === v)).map((value) => ({ value, sub: 'not in this view' }));
  const all = [...extra, ...options];
  // Tags (your own labels per cluster, from Settings) select every cluster that carries them.
  const tagMap = new Map();
  for (const o of all) for (const t of o.tags || []) { if (!tagMap.has(t)) tagMap.set(t, []); tagMap.get(t).push(o.value); }
  const ql = q.toLowerCase();
  const shown = all.filter((o) => !ql || o.value.toLowerCase().includes(ql) || (o.tags || []).some((t) => t.includes(ql.replace(/^#/, ''))));
  const changed = (d) => d.size !== scope[kind].size || [...d].some((v) => !scope[kind].has(v));
  const apply = (d = ref.current) => { close(); if (changed(d)) setScope(kind, d); };
  const keys = (e) => {
    if (e.key === 'Escape') { e.stopPropagation(); close(); }
    if (e.key === 'Enter' && document.activeElement === search.current) { e.preventDefault(); apply(); }
  };
  return html`<${Popover} anchor=${anchor} cls=${`ms-pop ms-pop-${kind}`} onOutside=${() => apply()} onEscape=${keys}>
    <input class="ms-search" placeholder=${`Filter ${NOUN[kind]}s…`} spellcheck=${false} ref=${search} value=${q} onInput=${(e) => setQ(e.target.value)} />
    <div class="ms-actions"><button type="button" data-all onClick=${() => set((n) => n.clear())}>All ${NOUN[kind]}s</button><span class="ms-count">${draft.size ? `${draft.size} selected` : 'showing all'}</span></div>
    <div class="ms-tags" hidden=${!tagMap.size}>${[...tagMap].sort().map(([t, vs]) => html`<button type="button" key=${t} class=${`ms-tag ${vs.every((v) => draft.has(v)) ? 'on' : ''}`} data-tag=${t} title=${vs.join(', ')}
      onClick=${() => set((n) => { if (vs.every((v) => n.has(v))) vs.forEach((v) => n.delete(v)); else vs.forEach((v) => n.add(v)); })}>#${t} <small>${vs.length}</small></button>`)}</div>
    <div class="ms-list">${shown.length ? shown.map((o) => html`
      <label class=${`ms-item ${o.sub === 'not in this view' ? 'dim' : ''}`} key=${o.value}>
        <input type="checkbox" value=${o.value} checked=${draft.has(o.value)} onChange=${(e) => set((n) => (e.target.checked ? n.add(o.value) : n.delete(o.value)))} />
        <span class="ms-main"><span class="ms-name" title=${o.value}>${o.value}</span>${o.sub && html`<small>${o.sub}</small>`}
          ${(o.tags || []).length > 0 && html`<span class="ms-meta">${o.tags.map((t) => html`<span class="ms-chip">#${t}</span>`)}</span>`}</span>
        <button type="button" class="ms-only" data-only=${o.value} onClick=${(e) => { e.preventDefault(); apply(new Set([o.value])); }}>only</button>
      </label>`) : html`<div class="ms-empty">No ${NOUN[kind]}s match</div>`}</div>
    <div class="ms-foot"><button type="button" class="btn sm" data-cancel onClick=${close}>Cancel</button><button type="button" class="btn sm primary" data-apply onClick=${() => apply()}>Apply</button></div>
  <//>`;
}
