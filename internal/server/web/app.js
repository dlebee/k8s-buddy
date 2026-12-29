import { api, post, stream, ago, copy, debounce, RANK, TOKEN, showVersion, askDialog, DISPLAY_SIZES, applyDisplaySize, cssZoom } from '/static/common.js';
import { logsTab } from '/static/logs.js';
import { costView } from '/static/cost.js';
import { quotasView } from '/static/quotas.js';
import { spikesView } from '/static/spikes.js';
import { upgradeView } from '/static/upgrade.js';
import { loadReleases, ver } from '/static/versions.js';
import { html, mountScreen, mount, unmount, useRef, useLayoutEffect, useMemo, useState, useEffect, Fragment } from '/static/ui.js';
import { Head, ScopeChip, Pickers, Island, registerPickers, pairing, PairAlertRow } from '/static/components.js';
import { renderSummary } from '/static/summary.js';
import { mountForwardsDock } from '/static/forwards.js';
import { scope, setScope, scopeParam, inScope, pruneClusters, refreshTags } from '/static/scope.js';
import { openTagEditor } from '/static/tags.js';
import { mountExposure } from '/static/exposure.js';
import { collectedView } from '/static/collected.js';
import { useUpdate, UPDATE_TIP } from '/static/update.js';
import { loadListViews, listView, setListView, columnOrder, moveColumn } from '/static/lists.js';

const view = document.getElementById('view');
const VIEWS = ['overview', 'resources', 'exposure', 'upgrade', 'alerts', 'history', 'doctor', 'quotas', 'spikes', 'logs', 'cost', 'settings'];
const SEV_PILL = { critical: 'bad', warning: 'warn', notice: 'notice', info: '' };
let current = null;
let kinds = [];
let clustersCache = null;

// ---------- routing ----------
function route() {
  const [name, qs] = location.hash.slice(1).split('?');
  return { name: VIEWS.includes(name) ? name : 'overview', params: new URLSearchParams(qs || '') };
}
export function go(name, params = {}) {
  const qs = new URLSearchParams(Object.entries(params).filter(([, v]) => v !== '' && v != null && v !== false)).toString();
  location.hash = name + (qs ? '?' + qs : '');
}
window.buddyShowTab = (tab) => go(VIEWS.includes(tab) ? tab : 'overview');

// leaveGuard, when set, is asked before another view (or another Settings tab) replaces this one;
// it resolves false to stay. Settings sets it while there are unsaved changes to ask about.
let leaveGuard = null;
let shownHash = location.hash;
let renderGen = 0;
async function render() {
  const gen = ++renderGen;
  if (leaveGuard) {
    const ok = await leaveGuard();
    if (gen !== renderGen) return; // a newer navigation took over while asking
    if (!ok) { history.replaceState(null, '', shownHash || '#settings'); return; }
  }
  leaveGuard = null;
  let r = route();
  if (r.params.has('cluster') || r.params.has('namespace')) {
    if (r.params.get('cluster')) setScope('clusters', [r.params.get('cluster')], { notify: false });
    if (r.params.get('namespace')) setScope('namespaces', [r.params.get('namespace')], { notify: false });
    r.params.delete('cluster'); r.params.delete('namespace');
    const qs = r.params.toString();
    history.replaceState(null, '', `#${r.name}${qs ? '?' + qs : ''}`);
    r = route();
  }
  shownHash = location.hash;
  document.querySelectorAll('nav a[data-view]').forEach((a) => a.classList.toggle('on', a.dataset.view === r.name));
  subnav.hidden = r.name !== 'resources';
  current = r.name;
  document.querySelector('main').classList.toggle('fill', current === 'resources'); // the list scrolls, not the page
  closeDrawer();
  exposureHandle?.destroy(); exposureHandle = null;
  try {
    await ({ overview, resources, exposure, alerts: () => alertsView('active'), history: () => alertsView('all'), doctor, settings: (p) => settings(p), cost: costPage, quotas: quotasPage, spikes: spikesPage, upgrade: upgradePage, logs: (p) => collectedView(view, { current: () => current, params: p }) })[r.name](r.params);
  } catch (e) {
    mountScreen(view, html`<div class="card empty"><span class="big">⚠️</span>${e.message}</div>`);
  }
}
document.querySelectorAll('nav a[data-view]').forEach((a) => a.addEventListener('click', () => go(a.dataset.view)));
window.addEventListener('hashchange', render);
document.addEventListener('buddy:scope', () => { if (drawer.hidden) render(); });
document.addEventListener('click', (e) => { if (e.target.closest('[data-scope-clear]')) setScope('clusters', []); });

registerPickers(() => ({
  byCluster: Object.fromEntries((clustersCache?.clusters || []).map((c) => [c.name, c.tags || []])),
  byTag: tagMap(),
  manage: () => editTags(),
}));

// tagMap: tag → clusters carrying it (excluded clusters left out).
function tagMap() {
  const m = {};
  for (const c of clustersCache?.clusters || []) if (c.status !== 'excluded') for (const t of c.tags || []) (m[t] ||= []).push(c.name);
  return m;
}
function editTags(focus) {
  openTagEditor({ clusters: (clustersCache?.clusters || []).filter((c) => c.status !== 'excluded'), focus }).catch((e) => toast(e.message));
}
// After tags change: reload clusters, keep a tag filter in sync, redraw the screen.
document.addEventListener('buddy:tags', async () => { await loadClusters(); refreshTags(tagMap()); toast('Tags saved'); render(); });
document.addEventListener('click', (e) => { const b = e.target.closest('[data-tag-edit]'); if (b) { e.stopPropagation(); e.preventDefault(); editTags(b.dataset.tagEdit); } }, true);

// ---------- resizable sidebar ----------
(() => {
  const root = document.documentElement;
  const handle = document.getElementById('sbResize');
  const set = (w) => root.style.setProperty('--sidebar-w', `${Math.max(180, Math.min(520, w))}px`);
  try { const w = +localStorage.getItem('sidebarWidth'); if (w) set(w); } catch { /* storage unavailable */ }
  handle.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    document.body.classList.add('resizing');
    const move = (ev) => set(ev.clientX / cssZoom());
    const up = () => {
      handle.removeEventListener('pointermove', move);
      document.body.classList.remove('resizing');
      try { localStorage.setItem('sidebarWidth', parseInt(getComputedStyle(root).getPropertyValue('--sidebar-w'), 10)); } catch { /* ignore */ }
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', up, { once: true });
  });
  handle.addEventListener('dblclick', () => { root.style.removeProperty('--sidebar-w'); try { localStorage.removeItem('sidebarWidth'); } catch { /* ignore */ } });
})();

// ---------- helpers ----------
function toast(msg) {
  const t = document.getElementById('toast');
  t.textContent = msg; t.classList.add('on');
  clearTimeout(t._h); t._h = setTimeout(() => t.classList.remove('on'), 1400);
}
window.buddyToast = toast;
async function copyCmd(text) { await copy(text); toast('Copied to clipboard'); }
const clusterHealth = (c) => c.status === 'excluded' ? 'neutral' : c.status === 'error' ? 'bad' : c.status === 'signin' ? 'warn'
  : (c.stats && (c.stats.nodesReady < c.stats.nodes || c.stats.podsProblem || c.stats.pvcPending || c.stats.lbPending)) || c.alerts ? 'warn' : 'ok';
const statusLabel = { connected: 'Connected', syncing: 'Syncing', connecting: 'Connecting', error: 'Unreachable', excluded: 'Not monitored', signin: 'Needs Azure sign-in' };
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;

async function loadClusters() { clustersCache = await api('/api/clusters'); return clustersCache; }

// ---------- exposure ----------
let exposureHandle = null, exposureGen = 0;
async function exposure(params) {
  const ov = clustersCache || await loadClusters();
  if (current !== 'exposure') return;
  const monitored = ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name);
  pruneClusters(monitored);
  // render() destroys the previous map before every navigation, so each call builds a fresh one.
  const gen = ++exposureGen;
  const build = (el) => {
    const h = mountExposure(el, {
      clusters: monitored.filter((n) => inScope('clusters', n)),
      params,
      onState: (p) => {
        const qs = new URLSearchParams(Object.entries(p).filter(([, v]) => v)).toString();
        history.replaceState(null, '', '#exposure' + (qs ? '?' + qs : ''));
      },
      openResource: (kind, t) => openRelated(kind, t),
    });
    exposureHandle = h;
    return () => { if (exposureHandle === h) { h.destroy(); exposureHandle = null; } };
  };
  mountScreen(view, html`
    <${Head} title="Exposure" sub="What each cluster exposes to the outside and where that traffic lands: entry point → ingress → service → workload → pod.">
      <${Pickers} clusters=${monitored} />
    <//>
    <${ScopeChip} total=${monitored.length} />
    <${Island} tag="div" key=${gen} deps=${[gen]} build=${build} />`);
}

// ---------- overview ----------
// The overview is a Preact screen: its 8-second refresh updates the cards in place, so an open
// cluster picker or a version card under the pointer stays put.
async function overview() {
  const [ov, pending] = await Promise.all([loadClusters(), api('/api/alerts?' + new URLSearchParams({ scope: 'pending', limit: '3000', cluster: scopeParam('clusters') })), loadReleases()]);
  if (current !== 'overview') return;
  pruneClusters(ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name));
  mountScreen(view, html`<${Overview} ov=${ov} pending=${pending} />`);
}

function Overview({ ov, pending }) {
  const allMonitored = ov.clusters.filter((c) => c.status !== 'excluded');
  const monitored = allMonitored.filter((c) => inScope('clusters', c.name));
  const shown = ov.clusters.filter((c) => inScope('clusters', c.name));
  const latest = pending.slice(0, 6);
  const pair = pairing.request;
  const sum = { pending: pending.length + (pair ? 1 : 0), clusters: new Set(pending.map((a) => a.cluster)).size };
  const up = monitored.filter((c) => c.stats);
  const total = (k) => up.reduce((n, c) => n + (c.stats[k] || 0), 0);
  const unreachable = monitored.filter((c) => c.status === 'error').length;
  const signin = monitored.filter((c) => c.status === 'signin').length;
  const nodes = total('nodes'), nodesReady = total('nodesReady'), unhealthy = total('podsProblem');
  const sub = html`${plural(allMonitored.length, 'cluster')} monitored${unreachable ? html` · <span style="color:var(--bad)">${unreachable} unreachable</span>` : ''}`;
  return html`
    <${Head} title="Overview" sub=${sub}>
      <${Pickers} clusters=${allMonitored.map((c) => c.name)} />
      <button class="btn" onClick=${() => go('doctor')}>✚ Run doctor</button>
    <//>
    <${ScopeChip} total=${allMonitored.length} />
    ${ov.kubeconfigError && html`<div class="card empty" style="color:var(--bad)">Kubeconfig error: ${ov.kubeconfigError}</div>`}
    <div class="stats">
      <div class=${`card stat ${sum.pending ? 'warn' : ''}`}><div class="label">Needs a look</div><div class="value">${sum.pending}</div><div class="foot">on ${plural(sum.clusters, 'cluster')}</div></div>
      <div class="card stat"><div class="label">Clusters online</div><div class="value">${up.length}<small> / ${monitored.length}</small></div><div class="foot">${[unreachable && plural(unreachable, 'unreachable'), signin && `${signin} waiting for Azure sign-in`].filter(Boolean).join(' · ') || 'all reachable'}</div></div>
      <div class=${`card stat ${nodesReady < nodes ? 'bad' : ''}`}><div class="label">Nodes ready</div><div class="value">${nodesReady}<small> / ${nodes}</small></div><div class="foot">across all clusters</div></div>
      <div class="card stat"><div class="label">Pods running</div><div class="value">${total('podsRunning')}<small> / ${total('pods') - total('podsDone')}</small></div><div class="foot">+ ${total('podsDone')} completed · ${total('warnings1h')} warnings/1h</div></div>
      <div class=${`card stat ${unhealthy ? 'bad' : ''}`}><div class="label">Unhealthy pods</div><div class="value">${unhealthy}</div><div class="foot">${total('pvcPending')} PVC · ${total('lbPending')} LB pending</div></div>
    </div>
    ${(latest.length > 0 || pair) && html`
      <div class="section-title">Needs a look <small>most important first</small><span class="spacer" style="flex:1"></span><a style="font-weight:500;font-size:12.5px;cursor:pointer" onClick=${() => go('alerts')}>See all →</a></div>
      <div class="card alerts">${pair && html`<${PairAlertRow} key=${'pair-' + pair.id} kr=${pair} />`}${latest.map((a) => html`<${AlertRow} key=${a.id} a=${a} />`)}</div>`}
    <div class="section-title">Clusters <small>click one to browse its resources</small></div>
    <div class="clusters">${shown.map((c) => html`<${ClusterCard} key=${c.name} c=${c} />`)}</div>`;
}

function AlertRow({ a, after = render }) {
  const act = async (e, name) => {
    e.stopPropagation();
    if (name === 'open') return alertDrawer(a);
    if (name === 'mute') return (await muteAlert(a)) && after();
    try {
      await (name === 'unmute' ? api('/api/alerts/unmute', { method: 'POST', body: JSON.stringify({ key: `${a.cluster}|${a.key}` }) }) : post(`/api/alerts/${a.id}/${name}`));
    } catch (ex) { toast(ex.message.replace(/^\d+ /, '')); return; }
    toast(name === 'ack' ? 'Snoozed' : 'Unmuted');
    after();
  };
  return html`<div class=${`alert ${a.severity} ${a.resolved ? 'resolved' : ''}`} data-id=${a.id} style="cursor:pointer" onClick=${() => alertDrawer(a)}>
    <div class="stripe"></div>
    <div>
      <div class="meta"><span class=${`pill ${SEV_PILL[a.severity]}`}>${a.severity}</span><b style="color:var(--text)">${a.cluster}</b>${a.namespace && html`<span>${a.namespace}</span>`}
        ${' '}<span>${a.resolved ? 'resolved ' + ago(a.resolvedAt) + ' ago' : 'seen ' + ago(a.lastSeen) + ' ago'}</span>${a.count > 1 && html`<span>×${a.count}</span>`}${a.snoozed && html`<span class="pill">snoozed</span>`}${a.muted && html`<span class="pill" title=${a.mutedUntil ? `Until ${untilText(a.mutedUntil)}` : 'For good'}>muted${a.mutedUntil && ` · ${timeLeft(new Date(a.mutedUntil))} left`}</span>`}</div>
      <div class="title">${a.title}</div>
      ${a.detail && html`<div class="detail">${a.detail}</div>`}
      ${a.mutedNote && html`<div class="detail">Muted because: <i>${a.mutedNote}</i></div>`}
    </div>
    <div class="actions">
      <button class="btn sm primary" data-act="open" onClick=${(e) => act(e, 'open')}>Open</button>
      ${!a.resolved && !a.snoozed && !a.muted && html`<button class="btn sm" data-act="ack" onClick=${(e) => act(e, 'ack')}>Snooze</button>`}
      ${a.muted ? html`<button class="btn sm" data-act="unmute" title="Show and count this alert again" onClick=${(e) => act(e, 'unmute')}>Unmute</button>`
        : html`<button class="btn sm" data-act="mute" title="Hide this alert for some days, or for good" onClick=${(e) => act(e, 'mute')}>Mute…</button>`}
    </div></div>`;
}

function ClusterCard({ c }) {
  const h = clusterHealth(c), s = c.stats;
  const active = s ? s.pods - s.podsDone : 0;
  const podPct = active ? (s.podsRunning / active) * 100 : 0, badPct = active ? (s.podsProblem / active) * 100 : 0;
  const flags = s && [
    s.podsProblem > 0 && html`<span class="pill bad">${plural(s.podsProblem, 'unhealthy pod')}</span>`,
    s.pvcPending > 0 && html`<span class="pill warn">${s.pvcPending} PVC pending</span>`,
    s.lbPending > 0 && html`<span class="pill warn">${s.lbPending} LB pending</span>`,
    c.alerts > 0 && html`<span class="pill accent">${plural(c.alerts, 'alert')}</span>`,
    c.resourceErrors && html`<span class="pill warn" title=${accessTooltip(c.resourceErrors)}>limited access</span>`,
  ].filter(Boolean);
  const open = () => {
    if (c.status === 'signin') { main.scrollTo({ top: 0, behavior: 'smooth' }); return; }
    if (c.status === 'excluded' || c.status === 'error') { go('settings'); return; }
    setScope('clusters', [c.name], { notify: false });
    go('resources', { kind: 'pods' });
  };
  return html`<div class=${`card cluster h-${h}`} data-name=${c.name} data-status=${c.status} onClick=${open}>
    <div class="top"><span class=${`dot ${c.status === 'connected' ? h : c.status}`}></span><span class="name" title=${c.name}>${c.name}</span>${ver(c.version)}</div>
    ${c.goneSince && html`<div class="gone" title="The context is no longer in your kubeconfig. k8s-buddy keeps watching it with the details it had, in case it comes back, then lets it go. Its settings are kept for 90 days.">Not in your kubeconfig · shown until ${new Date(c.keepUntil).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</div>`}
    <div class="ctags">${(c.tags || []).map((t) => html`<span class="ms-chip">#${t}</span>`)}<button class="ctag-add" data-tag-edit=${c.name} title="Tag this cluster">${c.tags?.length ? '✎' : '+ tag'}</button></div>
    ${s ? html`<div class="metrics">
        <div><b class=${s.nodesReady < s.nodes ? 'bad' : ''}>${s.nodesReady}/${s.nodes}</b>nodes</div>
        <div title=${`${s.podsDone} completed job pods not counted`}><b>${s.podsRunning}/${s.pods - s.podsDone}</b>pods${s.podsDone ? ` · ${s.podsDone} done` : ''}</div>
        <div><b>${s.warnings1h}</b>warnings/1h</div></div>
      <div class="bar"><span style=${`width:${podPct - badPct}%;background:var(--ok)`}></span><span style=${`width:${badPct}%;background:var(--bad)`}></span></div>
      <div class="flags">${flags.length ? flags : html`<span class="muted" style="font-size:12px">All good</span>`}</div>`
    : html`<div class="muted" style="margin-top:8px;font-size:12.5px">${statusLabel[c.status] || c.status}</div>${c.error && html`<div class="err">${c.error}</div>`}`}
  </div>`;
}

function accessTooltip(errs) {
  const entries = Object.entries(errs);
  const denied = entries.filter(([, e]) => /forbidden/i.test(e)).map(([r]) => r);
  const other = entries.filter(([, e]) => !/forbidden/i.test(e));
  const lines = [];
  if (denied.length) lines.push(`No access to: ${denied.join(', ')}`);
  for (const [r, e] of other) lines.push(`${r}: ${e.replace(/^.*?: /, '').slice(0, 140)}`);
  const sample = entries.find(([, e]) => /forbidden/i.test(e));
  if (sample) lines.push('', sample[1].replace(/^.*?forbidden: /i, '').slice(0, 200));
  return lines.join('\n');
}

// ---------- resources ----------
let crds = [];
let crdsAt = 0;
const subnav = document.getElementById('subnav');

async function loadKinds() {
  if (!kinds.length) kinds = await api('/api/kinds');
  if (Date.now() - crdsAt > 5 * 60 * 1000) {
    crdsAt = Date.now();
    crds = await api('/api/crds').catch(() => crds);
  }
}

const crKind = (c) => `cr:${c.group}/${c.resource}`;
function kindLabel(id) {
  const k = kinds.find((x) => x.id === id);
  if (k) return k.label;
  const c = crds.find((x) => crKind(x) === id);
  return c ? `${c.kind}s` : id.replace(/^cr:/, '');
}

// The kinds menu beside the Resources list. It stays mounted, so the CRD filter keeps its text
// and focus while the list changes.
function renderSubnav(active) { mount(subnav, html`<${Subnav} active=${active} kinds=${kinds} crds=${crds} />`); }

function Subnav({ active, kinds, crds }) {
  const [filter, setFilter] = useState('');
  const ref = useRef(null);
  const onFilter = useMemo(() => debounce((v) => setFilter(v.toLowerCase()), 150), []);
  useLayoutEffect(() => { ref.current?.querySelector('a.on')?.scrollIntoView({ block: 'nearest' }); }, [active]);
  const sections = [...new Set(kinds.map((k) => k.section))];
  const groups = {};
  crds.forEach((c) => (groups[c.group] ||= []).push(c));
  const groupNames = Object.keys(groups).sort().filter((g) => !filter || g.includes(filter) || groups[g].some((c) => c.kind.toLowerCase().includes(filter)));
  const pick = (kind) => {
    const p = route().params;
    go('resources', { kind, problems: p.get('problems') || '' });
  };
  return html`<div class="ui-screen" ref=${ref}>
    ${sections.map((sec) => html`<div class="sub-section">${sec}</div>
      ${kinds.filter((k) => k.section === sec).map((k) => html`<a key=${k.id} data-kind=${k.id} class=${k.id === active ? 'on' : ''} onClick=${() => pick(k.id)}>${k.label}</a>`)}`)}
    <div class="sub-section">Custom resources ${crds.length > 0 && html`<span class="muted">${crds.length}</span>`}</div>
    ${crds.length ? html`<${SearchInput} class="sub-filter" id="crdFilter" placeholder="Filter CRDs…" value="" spellcheck=${false} onInput=${onFilter} />` : html`<div class="sub-empty">None found</div>`}
    ${groupNames.map((g) => {
      const items = groups[g].filter((c) => !filter || g.includes(filter) || c.kind.toLowerCase().includes(filter));
      const open = !!filter || items.some((c) => crKind(c) === active);
      return html`<details class="sub-group" key=${g} open=${open}><summary title=${g}>${g}</summary>
        ${items.map((c) => html`<a key=${crKind(c)} data-kind=${crKind(c)} class=${crKind(c) === active ? 'on' : ''} title=${`${c.kind} · on ${c.clusters.length} cluster(s)`} onClick=${() => pick(crKind(c))}>${c.kind}<span class="muted">${c.clusters.length}</span></a>`)}
      </details>`;
    })}</div>`;
}

// ---------- CPU / memory cells (pods, nodes) ----------
const fmtCPU = (m) => (m >= 1000 ? `${+(m / 1000).toFixed(m >= 10000 ? 0 : 1)} core${m === 1000 ? '' : 's'}` : `${m}m`);
const fmtMem = (b) => { const u = ['B', 'Ki', 'Mi', 'Gi', 'Ti']; let i = 0; while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; } return `${b >= 100 || i === 0 ? Math.round(b) : b.toFixed(1)}${u[i]}`; };
function UsageCell({ used, req, lim, fmt, isMem }) {
  const has = used >= 0;
  const ref = lim > 0 ? lim : req > 0 ? req : 0;
  const pct = has && ref ? Math.min(100, (used / ref) * 100) : 0;
  const tone = !has ? '' : lim > 0 && used >= lim * 0.9 ? 'bad' : req > 0 && used > req ? (isMem ? 'warn' : 'over') : 'ok';
  const tip = [has ? `using ${fmt(used)}` : 'no live sample', req > 0 ? `request ${fmt(req)}` : 'no request', lim > 0 ? `limit ${fmt(lim)}` : 'no limit',
    has && ref ? `${Math.round((used / ref) * 100)}% of ${lim > 0 ? 'limit' : 'request'}` : ''].filter(Boolean).join(' · ');
  return html`<td class=${`uc ${tone}`} title=${tip}><span>${has ? fmt(used) : req > 0 ? html`<span class="muted">req ${fmt(req)}</span>` : html`<span class="muted">–</span>`}</span>${ref > 0 && html`<i><b style=${`width:${pct}%`}></b>${lim > 0 && req > 0 && html`<u style=${`left:${Math.min(100, (req / lim) * 100)}%`}></u>`}</i>`}</td>`;
}
const usageCells = (u, which) => !u ? html`<td></td>` : which === 'cpu' ? html`<${UsageCell} used=${u.cpu} req=${u.cpuReq} lim=${u.cpuLim} fmt=${fmtCPU} />` : html`<${UsageCell} used=${u.mem} req=${u.memReq} lim=${u.memLim} fmt=${fmtMem} isMem />`;

// NodeUsageCell: live usage against allocatable (bar), with the pods' requests as a tick. On node
// rows the server puts allocatable in the lim fields. Without metrics it falls back to requests.
function NodeUsageCell({ used, req, alloc, fmt }) {
  const has = used >= 0;
  const pct = (v) => (alloc > 0 && v >= 0 ? Math.min(100, (v / alloc) * 100) : 0);
  const shown = has ? used : req;
  const tone = !has ? 'reqonly' : pct(used) >= 90 ? 'bad' : pct(used) >= 75 ? 'warn' : 'ok';
  const tip = [has ? `using ${fmt(used)} (${Math.round(pct(used))}% of allocatable)` : 'no live sample',
    req >= 0 ? `pods request ${fmt(req)} (${Math.round(pct(req))}%)` : '', alloc > 0 ? `allocatable ${fmt(alloc)}` : ''].filter(Boolean).join(' · ');
  const text = has ? html`${fmt(used)}<span class="muted"> ${Math.round(pct(used))}%</span>` : req >= 0 ? html`<span class="muted">req ${fmt(req)}</span>` : html`<span class="muted">–</span>`;
  return html`<td class=${`uc ${tone}`} title=${tip}><span>${text}</span>${alloc > 0 && shown >= 0 && html`<i><b style=${`width:${pct(shown)}%`}></b>${has && req > 0 && html`<u style=${`left:${pct(req)}%`}></u>`}</i>`}</td>`;
}
const nodeUsageCells = (u, which) => !u ? html`<td></td>` : which === 'cpu' ? html`<${NodeUsageCell} used=${u.cpu} req=${u.cpuReq} alloc=${u.cpuLim} fmt=${fmtCPU} />` : html`<${NodeUsageCell} used=${u.mem} req=${u.memReq} alloc=${u.memLim} fmt=${fmtMem} />`;

// diskCell colours "3/16" as the node nears its attach limit.
function diskCell(v) {
  const [a, l] = String(v).split('/').map(Number);
  const tone = l > 0 ? (a >= l ? 'bad' : a >= l * 0.8 ? 'warn' : '') : '';
  return html`<td class=${`dkc ${tone}`} title=${l > 0 ? `${a} disks attached of ${l} the node can take` : `${a} disks attached (no attach limit advertised)`}>${v}</td>`;
}

const HealthPill = ({ h, text }) => html`<span class=${`pill ${h === 'ok' ? 'ok' : h === 'bad' ? 'bad' : h === 'warn' ? 'warn' : ''}`}>${text}</span>`;

// ---------- column picker ----------
// Columns hidden by default per kind; everything else shows. People's own picks override these.
const DEFAULT_HIDDEN = { pods: ['c:IP'], nodes: ['c:OS image', 'c:Kernel'] };
// Columns that came after people had saved their picks, which don't mention them: hidden until
// they are turned on, which the saved order then shows.
const ADDED_HIDDEN = { nodes: ['c:Kernel'] };
const hiddenColumns = (kind) => {
  const v = listView(kind);
  if (!v.hidden) return new Set(DEFAULT_HIDDEN[kind] || []);
  return new Set([...v.hidden, ...(ADDED_HIDDEN[kind] || []).filter((id) => !v.order?.includes(id))]);
};

// Statuses left out at first. A Deployment keeps up to ten old ReplicaSets without pods.
const DEFAULT_HIDE_STATUS = { replicasets: ['Empty'] };
const hiddenStatusesOf = (kind) => listView(kind).hideStatus || DEFAULT_HIDE_STATUS[kind] || [];
// hideStatuses keeps the choice; one that is the same as at first isn't stored.
const hideStatuses = (kind, l) => setListView(kind, { hideStatus: [...l].sort().join() === (DEFAULT_HIDE_STATUS[kind] || []).join() ? undefined : l });

// Which render of the list is the latest: a search still waiting to go out, or a slow answer, from an
// older one (another kind, before "Only problems") is dropped.
let listRender = 0;

async function resources(params) {
  const mine = ++listRender;
  const latest = () => mine === listRender && current === 'resources';
  await Promise.all([loadKinds(), loadReleases(), loadListViews()]);
  if (!clustersCache) await loadClusters();
  if (!latest()) return;
  const kind = params.get('kind') || 'pods';
  const f = { kind, q: params.get('q') || '', problems: params.get('problems') === '1' };
  renderSubnav(kind);
  const crd = crds.find((c) => crKind(c) === kind);
  let list = null;
  const draw = () => {
    if (!latest() || route().params.get('kind') && route().params.get('kind') !== f.kind) return;
    // Every watched cluster, also one that is still loading or can't be reached.
    const clusterNames = clustersCache.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name);
    mountScreen(view, html`<${Resources} key=${kind} f=${f} list=${list} crd=${crd} clusterNames=${clusterNames} load=${load} draw=${draw} latest=${latest} />`);
  };
  let asked = 0;
  async function load() {
    const n = ++asked;
    const lv = listView(f.kind);
    const qs = new URLSearchParams({ kind: f.kind, cluster: scopeParam('clusters'), namespace: scopeParam('namespaces'), q: f.q, problems: f.problems ? '1' : '', sort: lv.sort || '', reverse: lv.reverse ? '1' : '' });
    for (const s of hiddenStatusesOf(f.kind)) qs.append('hideStatus', s);
    // The clusters again too: right after a start, or a kubeconfig change, more of them turn up.
    const [got] = await Promise.all([api('/api/resources?' + qs), loadClusters().catch(() => {})]);
    if (n !== asked || !latest()) return; // a newer search or sort is on its way
    // A kind with nothing listed yet (a custom resource with no objects) can come back with null lists.
    for (const k of ['items', 'columns', 'namespaces', 'unavailable']) got[k] ||= [];
    if (route().params.get('kind') && route().params.get('kind') !== f.kind) return;
    list = got;
    draw();
    if (list.unavailable.some((u) => u.reason === 'loading')) setTimeout(() => current === 'resources' && resources.refresh?.(), 2500);
  }
  draw();
  await load();
  if (latest()) resources.refresh = load;
}

const resourcesHash = (f) => '#resources?' + new URLSearchParams(Object.entries({ ...f, problems: f.problems ? '1' : '' }).filter(([, v]) => v));

// Columns are descriptors so people can pick which ones show; the choice is kept per kind.
function columnsFor(f, list) {
  const usage = list.items.some((r) => r.usage);
  const nodes = f.kind === 'nodes' || f.kind === 'clusters'; // a cluster row sums its nodes
  // After Restarts, which it belongs with: next to Age it was past the edge of most windows.
  const started = { id: 'started', label: 'Last start', tip: 'When its containers last started: a crash, an OOM kill or a node reboot restarts them without changing the age. Click to sort newest first',
    td: (r) => html`<td class="muted" title=${r.started ? new Date(r.started).toLocaleString() : ''}>${ago(r.started)}</td>` };
  const cols = [
    { id: 'health', label: '', fixed: true, td: (r) => html`<td style="width:18px"><span class=${`dot ${r.health}`}></span></td>` },
    { id: 'name', label: 'Name', fixed: true, td: (r) => html`<td class="name" title=${r.name}>${r.name}</td>` },
    ...(list.namespaced ? [{ id: 'namespace', label: 'Namespace', td: (r) => html`<td>${r.namespace}</td>` }] : []),
    ...(f.kind === 'clusters' ? [] : [{ id: 'cluster', label: 'Cluster', td: (r) => html`<td class="muted">${r.cluster}</td>` }]),
    { id: 'status', label: 'Status', td: (r) => html`<td><${HealthPill} h=${r.health} text=${r.status} /></td>` },
    ...(usage ? [
      { id: 'cpu', label: 'CPU', usage: true, td: (r) => (nodes ? nodeUsageCells : usageCells)(r.usage, 'cpu') },
      { id: 'memory', label: 'Memory', usage: true, td: (r) => (nodes ? nodeUsageCells : usageCells)(r.usage, 'mem') },
    ] : []),
    ...list.columns.flatMap((label, ci) => [{
      id: 'c:' + label, label,
      td: (r) => {
        const v = r.cols[ci] ?? '';
        if (nodes && label === 'Version') return html`<td>${ver(v)}</td>`;
        if (nodes && label === 'Disks') return diskCell(v);
        if (f.kind === 'nodes' && label === 'OS image') return html`<td title=${`${v}\nKernel ${r.cols[list.columns.indexOf('Kernel')] || 'not reported'}`}>${v}</td>`;
        return html`<td title=${v}>${v}</td>`;
      },
    }, ...(f.kind === 'pods' && label === 'Restarts' ? [started] : [])]),
    { id: 'age', label: 'Age', td: (r) => html`<td class="muted">${ago(r.created)}</td>` },
  ];
  const hidden = hiddenColumns(f.kind);
  const [dot, ...rest] = cols; // the health dot stays in front
  const order = columnOrder(listView(f.kind).order, rest.map((c) => c.id));
  rest.sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id));
  cols.splice(0, cols.length, dot, ...rest);
  return { order, all: cols, shown: cols.filter((c) => c.fixed || !hidden.has(c.id)) };
}

const SEARCH_TIP = `Finds rows where the name, namespace, status or a column contains every word.
web*  starts with web (* stands for any text)
name:web  looks only at the name; also ns:, cluster:, status: and any column, like node:
-status:completed  leaves matches out
A cluster's name only counts with cluster:`;

function Resources({ f, list, crd, clusterNames, load, draw, latest }) {
  const [refreshing, setRefreshing] = useState(false);
  const search = useMemo(() => {
    const send = debounce(async () => {
      if (!latest()) return;
      history.replaceState(null, '', resourcesHash(f));
      await load();
      if (latest()) listToTop();
    }, 250);
    return (v) => { f.q = v; send(); };
  }, [f]);
  const refresh = async () => {
    setRefreshing(true);
    try { await load(); } catch (e) { toast(e.message.replace(/^\d+ /, '').slice(0, 140)); }
    setRefreshing(false);
  };
  const cols = list && columnsFor(f, list);
  const hiddenStatuses = (listView(f.kind).hideStatus || []).length; // those left out at first aren't a filter
  // The scope change Clear filters makes next redraws the screen from this address.
  const clearOwn = () => {
    if (hiddenStatuses) setListView(f.kind, { hideStatus: undefined });
    history.replaceState(null, '', resourcesHash({ kind: f.kind }));
  };
  return html`
    <${Head} title=${kindLabel(f.kind)} sub=${crd ? html`<code>${crd.group}/${crd.version}</code> · custom resource on ${plural(crd.clusters.length, 'cluster')}` : 'Across all your clusters.'} />
    <div class="toolbar">
      <span id="fPickers"><${Pickers} clusters=${clusterNames} namespaces=${list?.namespaces || []} namespaced=${list ? list.namespaced : true}
        filtered=${!!f.q || f.problems || hiddenStatuses > 0} onClear=${clearOwn} /></span>
      <${SearchInput} class="input search" id="fQ" placeholder="Search, web*, name:web…" title=${SEARCH_TIP} value=${f.q} autocomplete="off" spellcheck=${false} onInput=${search} />
      <label class="toggle"><input type="checkbox" role="switch" id="fProblems" checked=${f.problems} onChange=${(e) => go('resources', { ...f, problems: e.target.checked ? '1' : '' })} /> Only problems</label>
      <${StatusPicker} f=${f} list=${list} load=${load} draw=${draw} />
      <${ColumnPicker} f=${f} cols=${cols} load=${load} draw=${draw} />
      <button class="btn sm" id="fRefresh" title="Refresh now (the list also updates on its own every 8s)" disabled=${refreshing} onClick=${refresh}>↻ Refresh</button>
      <span class="spacer" style="flex:1"></span><span class="muted" id="resCount">${list && `${list.total.toLocaleString()} ${list.total === 1 ? 'item' : 'items'}${list.problems ? ` · ${list.problems} with problems` : ''}${list.hidden ? ` · ${list.hidden.toLocaleString()} hidden by status` : ''}`}</span>
    </div>
    <div class="card list-card"><div class="table-wrap" id="resTable">${list ? html`<${ResourceTable} f=${f} list=${list} cols=${cols} load=${load} draw=${draw} />` : html`<div class="empty">Loading…</div>`}</div>
      <${ResourceFoot} list=${list} cols=${cols} /></div>`;
}

// Dropdown is a toolbar button with a menu that closes on a click elsewhere or with Escape.
function Dropdown({ id, label, title, children }) {
  const [open, setOpen] = useState(false);
  const ref = useRef(null);
  useEffect(() => {
    if (!open) return;
    const close = (e) => { if (!ref.current?.contains(e.target)) setOpen(false); };
    // Before the page's own Escape, which would close an open drawer as well.
    const key = (e) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopImmediatePropagation();
      setOpen(false);
      ref.current?.firstElementChild.focus();
    };
    document.addEventListener('click', close, true);
    document.addEventListener('keydown', key, true);
    return () => { document.removeEventListener('click', close, true); document.removeEventListener('keydown', key, true); };
  }, [open]);
  // The menu opens to the left of its button's right edge, unless it would leave the page there.
  useLayoutEffect(() => {
    const menu = ref.current.lastElementChild;
    menu.classList.remove('to-right');
    if (open && menu.getBoundingClientRect().left < document.querySelector('main').getBoundingClientRect().left) menu.classList.add('to-right');
  }, [open]);
  return html`<span class="colpick" ref=${ref}><button class="btn sm" id=${id} title=${title} aria-expanded=${open} onClick=${() => setOpen(!open)}>${label}</button>
    <div class="colpick-menu" id=${id + 'Menu'} hidden=${!open}>${children}</div></span>`;
}

// The rows are about to come in another order: start at the first one again.
const listToTop = () => document.getElementById('resTable')?.scrollTo({ top: 0 });
const reload = (load) => load().catch((e) => toast(e.message.replace(/^\d+ /, '').slice(0, 140)));

// StatusPicker leaves rows out by status (finished CronJob pods); the choice is kept per kind.
function StatusPicker({ f, list, load, draw }) {
  const hidden = hiddenStatusesOf(f.kind);
  const statuses = [...new Set([...Object.keys(list?.statuses || {}), ...hidden])].sort();
  if (statuses.length < 2 && !hidden.length) return null;
  const set = (next) => { hideStatuses(f.kind, next); draw(); reload(load); };
  return html`<${Dropdown} id="fStatus" title="Choose which statuses to list" label=${hidden.length ? `Status · ${hidden.length} hidden` : 'Status'}>
    <div class="colpick-head">Status<button class="btn sm" data-all onClick=${() => set([])}>Show all</button></div>
    ${statuses.map((s) => html`<label key=${s}><input type="checkbox" data-status=${s} checked=${!hidden.includes(s)} onChange=${(e) => set(e.target.checked ? hidden.filter((x) => x !== s) : [...hidden, s])} /> ${s || '(none)'}<span class="muted n">${(list?.statuses[s] || 0).toLocaleString()}</span></label>`)}
  <//>`;
}

function ColumnPicker({ f, cols, load, draw }) {
  const hidden = hiddenColumns(f.kind);
  const toggle = (id, on) => {
    on ? hidden.delete(id) : hidden.add(id);
    // Sorted by a column that no longer shows, the order would look random.
    const unsort = !on && listView(f.kind).sort === id;
    setListView(f.kind, { hidden: [...hidden], ...(ADDED_HIDDEN[f.kind] ? { order: cols.order } : {}), ...(unsort ? { sort: undefined, reverse: undefined } : {}) });
    draw();
    if (unsort) reload(load);
  };
  const defaults = () => {
    setListView(f.kind, { hidden: undefined, order: undefined, widths: undefined, sort: undefined, reverse: undefined, hideStatus: undefined });
    draw();
    listToTop();
    reload(load);
  };
  return html`<${Dropdown} id="fCols" title="Choose columns" label="Columns">
    <div class="colpick-head">Columns<button class="btn sm" data-reset title="This list as it was at first: its columns, their order and widths, the sort, and every status shown" onClick=${defaults}>Defaults</button></div>
    ${cols?.all.filter((c) => !c.fixed).map((c) => html`<label key=${c.id}><input type="checkbox" data-col=${c.id} checked=${!hidden.has(c.id)} onChange=${(e) => toggle(c.id, e.target.checked)} /> ${c.label}</label>`)}
    <div class="colpick-note">Drag a column's title to move it, its right edge to resize it.</div>
  <//>`;
}

const DOT_WIDTH = 42, NEW_COL_WIDTH = 130, MIN_COL_WIDTH = 48;

// The clusters whose nodes are shown under them; kept while the app's page is open.
const openClusters = new Set();

// ClusterNodes are a cluster's nodes, under its row in the list of clusters, with the columns and the
// order picked for the list of nodes. It asks again whenever the list around it is refreshed.
function ClusterNodes({ cluster, stamp }) {
  const [got, setGot] = useState({});
  const asked = useRef(0);
  useEffect(() => {
    const n = ++asked.current, lv = listView('nodes');
    api('/api/resources?' + new URLSearchParams({ kind: 'nodes', cluster, sort: lv.sort || '', reverse: lv.reverse ? '1' : '' }))
      .then((list) => { if (n === asked.current) setGot({ list }); })
      .catch((e) => { if (n === asked.current) setGot((old) => ({ ...old, error: e.message.replace(/^\d+ /, '').slice(0, 140) })); });
  }, [cluster, stamp]);
  useEffect(() => () => { asked.current++; }, []);
  const { list, error } = got;
  if (!list) return html`<div class="muted">${error ? `Couldn't load the nodes: ${error}` : 'Loading the nodes…'}</div>`;
  if (!list.items.length) {
    const u = (list.unavailable || [])[0];
    return html`<div class="muted">${!u ? 'This cluster has no nodes.' : u.reason === 'loading' ? 'Loading the nodes…' : `The nodes can't be listed: ${u.reason}.`}</div>`;
  }
  const shown = columnsFor({ kind: 'nodes' }, list).shown.filter((c) => c.id !== 'cluster');
  return html`${error && html`<div class="muted">Couldn't refresh the nodes: ${error}</div>`}<table>
    <thead><tr>${shown.map((c) => html`<th key=${c.id}>${c.label}</th>`)}</tr></thead>
    <tbody>${list.items.map((r) => html`<tr key=${r.name} onClick=${() => resourceDrawer('nodes', r, list.columns)}>${shown.map((c) => c.td(r))}</tr>`)}</tbody></table>`;
}

function ResourceTable({ f, list, cols, load, draw }) {
  const { shown } = cols;
  const lv = listView(f.kind);
  const table = useRef(null);
  const dragged = useRef(false); // the click that ends a drag doesn't sort
  // Widths while an edge is being dragged; saved when it's let go.
  const [live, setLive] = useState(null);
  const stop = useRef(null);
  useEffect(() => () => stop.current?.(), []);
  const { items } = list;
  const widths = live || lv.widths;
  const width = (c) => (c.id === 'health' ? DOT_WIDTH : widths[c.id] || NEW_COL_WIDTH);
  const open = (r) => { if (f.kind === 'events') eventDrawer(r); else resourceDrawer(f.kind, r, list.columns); };
  const [opened, setOpened] = useState(0);
  const toggle = (e, name) => {
    e.stopPropagation(); // a click on the row itself opens the cluster's details
    if (!openClusters.delete(name)) openClusters.add(name);
    setOpened(opened + 1);
  };
  const row = (r, key, idx) => {
    const fill = widths && html`<td class="fill"></td>`;
    if (f.kind !== 'clusters') return html`<tr key=${key} data-idx=${idx} onClick=${() => open(r)}>${shown.map((c) => c.td(r))}${fill}</tr>`;
    const on = openClusters.has(r.name), tip = on ? 'Hide its nodes' : 'Show its nodes';
    return html`<${Fragment} key=${key}><tr class=${on ? 'opened' : ''} data-idx=${idx} onClick=${() => open(r)}>${shown.map((c) => (c.id !== 'name' ? c.td(r)
      : html`<td class="name" title=${r.name}><button class="row-chev" type="button" aria-expanded=${on} aria-label=${`${tip}: ${r.name}`} title=${tip} onClick=${(e) => toggle(e, r.name)}><svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4.5 2.5 8 6l-3.5 3.5" /></svg></button>${r.name}</td>`))}${fill}</tr>
      ${on && html`<tr class="nested"><td colspan=${shown.length + (widths ? 1 : 0)}><div><${ClusterNodes} cluster=${r.name} stamp=${list} /></div></td></tr>`}<//>`;
  };
  // Only the widths change while an edge is dragged: the rows are kept as they are.
  const rows = useMemo(() => {
    const seen = new Map();
    const rowKey = (r) => { const k = `${r.cluster}/${r.namespace}/${r.name}`; const n = seen.get(k) || 0; seen.set(k, n + 1); return n ? `${k}#${n}` : k; };
    return items.map((r, idx) => row(r, rowKey(r), idx));
  }, [list, shown.map((c) => c.id).join('\n'), !!widths, opened]);
  if (!items.length) {
    const waiting = list.unavailable.some((u) => u.reason === 'loading');
    const denied = list.unavailable.length && list.unavailable.every((u) => u.reason === 'no access');
    const away = list.unavailable.length && list.unavailable.every((u) => u.reason === 'unreachable' || u.reason === 'sign-in');
    const showAll = () => { hideStatuses(f.kind, []); draw(); reload(load); };
    if (!waiting && list.hidden) return html`<div class="empty"><span class="big">🔍</span>${list.hidden === 1 ? 'The only match is' : `All ${list.hidden.toLocaleString()} matches are`} hidden by status. <button class="btn sm" onClick=${showAll}>Show all statuses</button></div>`;
    return html`<div class="empty"><span class="big">${waiting ? '⏳' : denied ? '🔒' : away ? '🔌' : f.problems ? '✨' : '🔍'}</span>${waiting ? 'Loading…' : denied ? "You don't have access to list these on any cluster." : away ? 'Nothing here from the clusters that can be reached.' : f.problems ? 'No problems here.' : 'Nothing here.'}</div>`;
  }
  // First click sorts, the second turns it around, the third goes back to the usual order. The
  // server sorts, so it covers every row and not only the ones shown.
  const sortBy = (c) => {
    if (dragged.current) { dragged.current = false; return; }
    setListView(f.kind, lv.sort !== c.id ? { sort: c.id, reverse: undefined } : !lv.reverse ? { reverse: true } : { sort: undefined, reverse: undefined });
    draw();
    listToTop();
    reload(load);
  };
  // track follows the pointer until it's let go. done(false) means it was interrupted.
  const track = (e, move, done) => {
    const el = e.currentTarget;
    el.setPointerCapture(e.pointerId);
    const end = (ok) => {
      stop.current = null;
      el.removeEventListener('pointermove', move);
      el.removeEventListener('pointerup', up);
      el.removeEventListener('pointercancel', cancel);
      document.removeEventListener('lostpointercapture', cancel);
      done(ok);
    };
    const up = () => end(true), cancel = () => end(false);
    stop.current = cancel;
    el.addEventListener('pointermove', move);
    el.addEventListener('pointerup', up);
    el.addEventListener('pointercancel', cancel);
    // On the document: when a refresh took the title away, the event can't reach the title itself.
    document.addEventListener('lostpointercapture', cancel);
  };
  const startMove = (e, c) => {
    dragged.current = false;
    if (e.button !== 0 || c.id === 'health') return;
    const x0 = e.clientX, th = e.currentTarget;
    let target = null;
    const mark = (el, side) => { target?.removeAttribute('data-drop'); target = el; el?.setAttribute('data-drop', side); };
    track(e, (ev) => {
      if (!dragged.current && Math.abs(ev.clientX - x0) < 6) return;
      dragged.current = true;
      document.body.classList.add('col-moving');
      th.setAttribute('data-moving', '');
      const over = document.elementFromPoint(ev.clientX, ev.clientY)?.closest('#resTable th[data-id]');
      const ok = over && over !== th && over.dataset.id !== 'health';
      mark(ok ? over : null, ok && over.cellIndex < th.cellIndex ? 'before' : 'after');
    }, (ok) => {
      const to = target?.dataset.id;
      mark(null);
      th.removeAttribute('data-moving');
      document.body.classList.remove('col-moving');
      if (dragged.current) setTimeout(() => { dragged.current = false; }); // let go outside the title: no click follows
      if (!ok || !to) return;
      setListView(f.kind, { order: moveColumn(cols.order, c.id, to), ...(lv.hidden ? { hidden: [...hiddenColumns(f.kind)] } : {}) });
      draw();
    });
  };
  // Widening one column mustn't squeeze the others, so the first resize fixes every column at the
  // width it has now.
  const startResize = (e, c) => {
    e.stopPropagation();
    if (e.button !== 0) return;
    const x0 = e.clientX;
    let next = null;
    // Laying out a thousand rows takes longer than the mouse needs for its next move. One update per
    // frame, with the latest width, keeps the moves from queueing up behind each other.
    let frame = 0;
    const from = { ...lv.widths };
    for (const th of table.current.querySelectorAll('th[data-id]')) if (th.dataset.id !== 'health') from[th.dataset.id] ??= th.offsetWidth + 1;
    track(e, (ev) => {
      const dx = (ev.clientX - x0) / cssZoom();
      if (!next && Math.abs(dx) < 3) return;
      document.body.classList.add('resizing');
      next = { ...from, [c.id]: Math.max(MIN_COL_WIDTH, Math.round(from[c.id] + dx)) };
      frame ||= requestAnimationFrame(() => { frame = 0; setLive(next); });
    }, (ok) => {
      cancelAnimationFrame(frame);
      document.body.classList.remove('resizing');
      if (ok && next) setListView(f.kind, { widths: next });
      setLive(null);
    });
  };
  const usageTip = f.kind === 'nodes' ? 'Live usage against allocatable; the tick marks what pods on the node request. Click to sort heaviest first'
    : f.kind === 'clusters' ? 'Live usage of all nodes against their allocatable; the tick marks what pods request. Click to sort heaviest first' : 'Click to sort heaviest first';
  return html`<table ref=${table} class=${widths ? 'sized' : ''} style=${widths ? `width:max(100%, ${shown.reduce((n, c) => n + width(c), 0)}px)` : ''}>
    ${widths && html`<colgroup>${shown.map((c) => html`<col key=${c.id} style=${`width:${width(c)}px`} />`)}<col /></colgroup>`}
    <thead><tr>${shown.map((c) => html`<th key=${c.id} data-id=${c.id} class=${lv.sort === c.id ? 'sorted' + (lv.reverse ? ' asc' : '') : ''} title=${c.usage ? usageTip : c.tip} onPointerDown=${(e) => startMove(e, c)} onClick=${() => sortBy(c)}>${c.label}${c.id !== 'health' && html`<span class="col-grip" title="Drag to resize · double-click for automatic widths" onPointerDown=${(e) => startResize(e, c)} onClick=${(e) => e.stopPropagation()} onDblClick=${(e) => { e.stopPropagation(); setListView(f.kind, { widths: undefined }); draw(); }}></span>`}</th>`)}${widths && html`<th class="fill"></th>`}</tr></thead>
    <tbody>${rows}</tbody></table>`;
}

function ResourceFoot({ list, cols }) {
  if (!list) return html`<div class="table-foot" id="resFoot" hidden></div>`;
  const usage = cols.shown.some((c) => c.usage);
  const notes = [];
  if (list.total > list.items.length) notes.push(`Showing first ${list.items.length.toLocaleString()} of ${list.total.toLocaleString()} — narrow it down with filters.`);
  const by = (r) => list.unavailable.filter((u) => u.reason === r).map((u) => u.cluster);
  if (by('loading').length) notes.push(`Loading from ${plural(by('loading').length, 'cluster')}… (first look at this kind takes a few seconds)`);
  if (by('unreachable').length) notes.push(`Can't reach ${by('unreachable').join(', ')}`);
  if (by('sign-in').length) notes.push(`Waiting for you to sign in: ${by('sign-in').join(', ')}`);
  if (by('no access').length) notes.push(`No access on ${by('no access').join(', ')}`);
  if (by('error').length) notes.push(`Errors on ${by('error').join(', ')}`);
  if (usage && list.noMetrics?.length) notes.push(`No live usage from ${list.noMetrics.join(', ')} (metrics API unavailable) — showing requests only`);
  return html`<div class="table-foot" id="resFoot" hidden=${!notes.length} title=${list.unavailable.filter((u) => u.detail).map((u) => `${u.cluster}: ${u.detail}`).join('\n')}>${notes.join(' · ')}</div>`;
}

// ---------- drawer ----------
const drawer = document.getElementById('drawer');
let drawerSeq = 0;
// The open tab's cleanup (a log stream, a timer) runs when another tab or drawer replaces it.
let drawerCleanup = null;
const runDrawerCleanup = () => { const f = drawerCleanup; drawerCleanup = null; f?.(); };
let drawerGo = () => {};
// drawerRefresh reloads the open tab. The ↻ button calls it; the 8s timer calls it with auto for tabs
// marked live (the Summary), which then re-render only when their data changed.
let drawerRefresh = null;
// setBody shows a tab's content, a Preact tree.
function setBody(content) { mount(document.getElementById('dBody'), content); }

// eyebrow is the line above the drawer's title: a pill, then where the object lives.
const eyebrow = (tone, pill, cluster, namespace) => html`<span class=${`pill ${tone}`}>${pill}</span>${cluster}${namespace && ' · ' + namespace}`;

function openDrawer({ eyebrow, title, tabs }) {
  runDrawerCleanup();
  const seq = ++drawerSeq;
  mount(document.getElementById('dEyebrow'), eyebrow);
  document.getElementById('dTitle').textContent = title;
  const tabsEl = document.getElementById('dTabs');
  const body = document.getElementById('dBody');
  const refreshBtn = document.getElementById('dRefresh');
  const paintTabs = (on) => mount(tabsEl, html`${tabs.map((t, i) => html`<button key=${i} data-i=${i} class=${i === on ? 'on' : ''} onClick=${() => show(i)}>${t.label}</button>`)}`);
  codeQuery = '';
  // A tab whose load failed shows the error instead of its content.
  const failed = (e) => html`<div class="empty" style="color:var(--bad)">${e.message}</div>`;
  const paint = (t) => {
    setBody(t.html);
    drawerCleanup = t.cleanup || null;
  };
  let active = 0, refreshing = false, queued = false;
  const show = async (i) => {
    runDrawerCleanup();
    active = i;
    paintTabs(i);
    const t = tabs[i];
    refreshBtn.disabled = !t.load;
    body.scrollTop = 0;
    if (t.load && t.html == null) {
      setBody(html`<div class="empty">Loading…</div>`);
      try { t.html = await t.load(); t.failed = false; } catch (e) { t.html = failed(e); t.failed = true; }
      if (seq !== drawerSeq || active !== i) return;
    }
    paint(t);
  };
  // busy: the user is in the middle of something a re-render would throw away: a revealed secret,
  // shown Helm values, an open picker or question, the Scale form, a field with focus, or text they
  // are selecting. Auto refresh waits for the next tick.
  const busy = () => {
    if (document.querySelector('.rv-menu, .ask-modal')) return true;
    if (body.querySelector('.sv-val:not([hidden]), [data-hv-out]:not(:empty), [data-scale]')) return true;
    const a = document.activeElement;
    if (body.contains(a) && /^(INPUT|SELECT|TEXTAREA)$/.test(a.tagName)) return true;
    const sel = getSelection();
    return !!sel && !sel.isCollapsed && body.contains(sel.anchorNode);
  };
  drawerRefresh = async ({ auto = false } = {}) => {
    const i = active, t = tabs[i];
    if (!t.load || t.html == null || (auto && (!t.live || busy()))) return;
    // A click while a timer refresh is running is kept and runs right after it, as a full refresh.
    if (refreshing) { if (!auto) { queued = true; refreshBtn.classList.add('spin'); } return; }
    refreshing = true;
    if (!auto) refreshBtn.classList.add('spin');
    let content, bad = false;
    try { content = await t.load({ ifChanged: auto }); } catch (e) { if (!auto) { content = failed(e); bad = true; } }
    refreshing = false;
    refreshBtn.classList.remove('spin');
    const stale = seq !== drawerSeq || active !== i;
    if (!stale && content != null && !(auto && busy())) {
      // A manual refresh also drops the other tabs' cached content, so they load again when opened.
      if (!auto) tabs.forEach((x, j) => { if (j !== i && x.load) x.html = null; });
      t.html = content;
      t.failed = bad;
      const top = body.scrollTop;
      runDrawerCleanup();
      paint(t);
      body.scrollTop = top;
    }
    if (queued) { queued = false; if (seq === drawerSeq) drawerRefresh(); }
  };
  // ↻ also refreshes the list behind the drawer, so both show the same moment.
  refreshBtn.onclick = () => { drawerRefresh?.(); if (current === 'resources') resources.refresh?.(); };
  // Lets a tab open another one (Summary's "Previous logs" opens Logs) or reload itself.
  drawerGo = (label, preset) => {
    const i = tabs.findIndex((t) => t.label === label);
    if (i < 0 || seq !== drawerSeq) return;
    if (preset) tabs[i].preset = preset;
    if (tabs[i].load) tabs[i].html = null;
    show(i);
  };
  show(0);
  drawer.hidden = false;
}
// Bumping drawerSeq makes a load still in flight for the closed drawer drop its result.
// Copy buttons ([data-copy]) and Azure sign-in in any drawer tab, string or Preact, handled once here
// so buttons a re-render adds work too.
document.getElementById('dBody').addEventListener('click', (e) => {
  const c = e.target.closest('[data-copy]');
  if (c) return void copyCmd(c.dataset.copy);
  if (e.target.closest('[data-azure-login]')) { startAzureLogin(); closeDrawer(); }
});
function closeDrawer() { runDrawerCleanup(); unmount(document.getElementById('dBody')); drawerRefresh = null; drawerSeq++; drawer.hidden = true; }

// The drawer's width follows the grip on its left edge and is remembered between sessions.
(() => {
  const grip = drawer.querySelector('.drawer-grip');
  const set = (w) => { drawer.style.setProperty('--drawer-w', `${Math.round(w)}px`); };
  try { const w = +localStorage.getItem('buddy.drawer.w'); if (w >= 360) set(w); } catch { /* storage unavailable */ }
  grip.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    grip.setPointerCapture(e.pointerId);
    drawer.classList.add('resizing');
    const move = (ev) => { const z = cssZoom(); set(Math.min(Math.max((window.innerWidth - ev.clientX) / z, 360), window.innerWidth * 0.96 / z)); };
    const up = () => {
      grip.removeEventListener('pointermove', move);
      drawer.classList.remove('resizing');
      const w = parseInt(drawer.style.getPropertyValue('--drawer-w'), 10);
      try { if (w) localStorage.setItem('buddy.drawer.w', String(w)); } catch { /* ignore */ }
    };
    grip.addEventListener('pointermove', move);
    grip.addEventListener('pointerup', up, { once: true });
  });
  grip.addEventListener('dblclick', () => { drawer.style.removeProperty('--drawer-w'); try { localStorage.removeItem('buddy.drawer.w'); } catch { /* ignore */ } });
})();
drawer.querySelectorAll('[data-close]').forEach((el) => el.onclick = closeDrawer);
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !drawer.hidden) closeDrawer();
  // Cmd/Ctrl+F in a drawer tab with searchable text focuses its search box.
  // Not while a question is open over the page: focus would go behind it.
  if ((e.metaKey || e.ctrlKey) && e.key?.toLowerCase() === 'f' && !drawer.hidden && !document.querySelector('.ask-modal')) {
    const s = document.querySelector('#dBody [data-cs-input]');
    if (s) { e.preventDefault(); s.focus(); s.select(); }
  }
  if (e.key === '/' && current === 'resources' && document.activeElement?.tagName !== 'INPUT') { e.preventDefault(); view.querySelector('#fQ')?.focus(); }
});

async function describeText(kind, r) {
  const u = new URL('/api/describe', location.origin);
  Object.entries({ cluster: r.cluster, kind, namespace: r.namespace || '', name: r.name }).forEach(([k, v]) => u.searchParams.set(k, v));
  const res = await fetch(u, { headers: { 'X-Buddy-Token': TOKEN } });
  const text = await res.text();
  if (!res.ok) throw new Error(text.trim() || res.statusText);
  return text;
}

const RUNNABLE = /^(kubectl|helm|cmctl)\s/;
// shQuote quotes a value for display in a command line (kubeconfig context names can contain anything).
const shQuote = (s) => /^[A-Za-z0-9_.\/:@-]+$/.test(s) ? s : `'${String(s).replace(/'/g, `'\\''`)}'`;
const consoleHistory = [];

// consoleTab renders suggested commands with Run buttons plus a free-form prompt; output stays in the tab.
function consoleTab(cmds, cluster, namespace) {
  const prefill = `kubectl --context ${shQuote(cluster)}${namespace ? ' -n ' + shQuote(namespace) : ''} `;
  return { label: 'Console', html: html`<${Console} lines=${cmds.filter((c) => c.trim())} prefill=${prefill} />` };
}

function Console({ lines, prefill }) {
  // Each run is a block: { command, state: 'running'|'confirm'|'done'|'cancelled', out, res, answer }.
  const [blocks, setBlocks] = useState([]);
  const input = useRef(null), log = useRef(null);
  const hist = useRef(consoleHistory.length);
  const patch = (b, p) => { Object.assign(b, p); setBlocks((all) => [...all]); };
  useLayoutEffect(() => { log.current?.lastElementChild?.scrollIntoView({ block: 'nearest' }); }, [blocks]);
  const run = async (command) => {
    const b = { id: blocks.length + Math.random(), command, state: 'running' };
    setBlocks((all) => [...all, b]);
    consoleHistory.push(command); hist.current = consoleHistory.length;
    const exec = (confirm) => api('/api/exec', { method: 'POST', body: JSON.stringify({ command, confirm }) });
    try {
      let res = await exec(false);
      if (res.needsConfirm) {
        // In-page confirmation: the Mac app's web view doesn't show window.confirm dialogs.
        const ok = await new Promise((resolve) => patch(b, { state: 'confirm', reason: res.confirmReason, answer: resolve }));
        if (!ok) return patch(b, { state: 'cancelled' });
        patch(b, { state: 'running' });
        res = await exec(true);
      }
      patch(b, { state: 'done', res, out: res.error ? res.error : (res.output || '(no output)') + (res.truncated ? '\n… output truncated' : ''), bad: res.exitCode !== 0 });
    } catch (e) { patch(b, { state: 'done', out: e.message, bad: true }); }
  };
  const onKey = (e) => {
    const el = input.current;
    if (e.key === 'ArrowUp' && hist.current > 0) { el.value = consoleHistory[--hist.current]; e.preventDefault(); }
    if (e.key === 'ArrowDown' && hist.current < consoleHistory.length) { el.value = consoleHistory[++hist.current] ?? prefill; e.preventDefault(); }
  };
  useLayoutEffect(() => { input.current.value = prefill; }, []);
  return html`<p class="muted" style="margin-top:0">Runs on this Mac with your kubeconfig. Read-only commands run right away; anything that changes the cluster asks first.</p>
    ${lines.map((c) => RUNNABLE.test(c)
      ? html`<div class="cmd"><pre class="code">${c}</pre><button class="btn sm" data-copy=${c}>Copy</button><button class="btn sm primary" data-run=${c} onClick=${() => run(c)}>Run</button></div>`
      : html`<p class="muted">${c}</p>`)}
    <div class="console">
      <div class="console-log" id="cLog" ref=${log}>${blocks.map((b) => html`<div class="console-block" key=${b.id}>
        <div class="console-cmd">$ ${b.command}${b.res && html`<span class=${`console-meta ${b.res.exitCode === 0 ? 'ok' : 'bad'}`}>${b.res.error && b.res.exitCode === -1 ? 'blocked' : 'exit ' + b.res.exitCode}${b.res.durationMs ? ' · ' + (b.res.durationMs / 1000).toFixed(1) + 's' : ''}</span>`}</div>
        ${b.state === 'confirm'
          ? html`<pre class="console-out"><span class="console-warn">⚠ ${b.reason}</span>
              <span class="console-confirm"><button class="btn sm danger" data-yes onClick=${() => b.answer(true)}>Run it</button><button class="btn sm" data-no onClick=${() => b.answer(false)}>Cancel</button></span></pre>`
          : html`<pre class=${`console-out ${b.state === 'cancelled' ? 'muted' : b.bad ? 'bad' : ''}`}>${b.state === 'running' ? 'running…' : b.state === 'cancelled' ? 'cancelled' : b.out}</pre>`}
      </div>`)}</div>
      <form class="console-prompt" id="cForm" onSubmit=${(e) => { e.preventDefault(); const c = input.current.value.trim(); if (c) run(c); }}><span>$</span><input id="cIn" ref=${input} spellcheck=${false} autocomplete="off" onKeyDown=${onKey} /><button class="btn sm primary">Run</button></form>
    </div>`;
}

// Maps an object kind (as found on alerts and doctor findings) to a describable resource id.
const KIND_IDS = {
  Pod: 'pods', Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets', ReplicaSet: 'replicasets',
  Job: 'jobs', CronJob: 'cronjobs', Service: 'services', Ingress: 'ingresses', PersistentVolumeClaim: 'pvcs', PersistentVolume: 'pvs',
  Node: 'nodes', ConfigMap: 'configmaps', HorizontalPodAutoscaler: 'hpas', PodDisruptionBudget: 'pdbs',
  ServiceAccount: 'serviceaccounts', Role: 'roles', RoleBinding: 'rolebindings', ClusterRole: 'clusterroles', ClusterRoleBinding: 'clusterrolebindings',
  Certificate: 'cr:cert-manager.io/certificates', Issuer: 'cr:cert-manager.io/issuers', ClusterIssuer: 'cr:cert-manager.io/clusterissuers',
};

// codeView shows read-only text (YAML, describe output) with a search bar and Copy.
const codeView = (text, key) => html`<${CodeView} key=${key} text=${text} />`;

// The search text is kept across ↻ and tab switches within one drawer, and cleared when a drawer opens.
let codeQuery = '';
const MAX_CODE_HITS = 5000;

// codeHits finds q in text: case-insensitive, unless lowercasing changes the length (some Unicode
// letters do), which would shift the match offsets; then it searches as typed.
function codeHits(text, q) {
  if (!q) return { at: [], capped: false };
  const folds = text.toLowerCase().length === text.length;
  const hay = folds ? text.toLowerCase() : text, needle = folds ? q.toLowerCase() : q;
  const at = [];
  for (let i = hay.indexOf(needle); i !== -1; i = hay.indexOf(needle, i + needle.length)) {
    if (at.length >= MAX_CODE_HITS) return { at, capped: true };
    at.push(i);
  }
  return { at, capped: false };
}

function CodeView({ text }) {
  // q: the search being shown. cur: the match in focus, or -1 when a search carried over from
  // another tab hasn't been stepped through yet (the first step lands on the first match).
  const [q, setQ] = useState(codeQuery);
  const [cur, setCur] = useState(-1);
  const input = useRef(null), pre = useRef(null), timer = useRef(0), scroll = useRef(false);
  const { at, capped } = useMemo(() => codeHits(text, q), [text, q]);
  useLayoutEffect(() => { input.current.value = codeQuery; }, []);
  useEffect(() => () => clearTimeout(timer.current), []);
  useLayoutEffect(() => {
    if (scroll.current && cur >= 0) pre.current.querySelector('mark.cs-hit.on')?.scrollIntoView({ block: 'center', inline: 'nearest' });
    scroll.current = false;
  });
  const run = (v) => { clearTimeout(timer.current); codeQuery = v; setQ(v); const n = codeHits(text, v).at.length; setCur(n ? 0 : -1); scroll.current = true; };
  // Typing searches after a short pause. Enter, Esc and ↑/↓ cancel that pending search and run it
  // now: otherwise it would fire after the step and jump back to the first match.
  const step = (d) => {
    clearTimeout(timer.current);
    if (input.current.value !== q) return run(input.current.value);
    if (!at.length) return;
    scroll.current = true;
    setCur(cur < 0 ? (d > 0 ? 0 : at.length - 1) : (cur + d + at.length) % at.length);
  };
  const onKey = (e) => {
    if (e.isComposing || e.keyCode === 229) return; // Enter that confirms IME input isn't a search step
    if (e.key === 'Enter') { e.preventDefault(); step(e.shiftKey ? -1 : 1); }
    else if (e.key === 'Escape' && input.current.value) {
      // First Esc clears the search; the next one reaches the document handler and closes the drawer.
      e.preventDefault(); e.stopPropagation();
      input.current.value = ''; run('');
    }
  };
  const count = !q ? '' : !at.length ? 'no matches' : cur < 0 ? `${at.length}${capped ? '+' : ''} match${at.length === 1 ? '' : 'es'}` : `${cur + 1} / ${at.length}${capped ? '+' : ''}`;
  const parts = [];
  let from = 0;
  at.forEach((i, n) => {
    parts.push(text.slice(from, i), html`<mark class=${`cs-hit ${n === cur ? 'on' : ''}`}>${text.slice(i, i + q.length)}</mark>`);
    from = i + q.length;
  });
  parts.push(text.slice(from));
  return html`<div class="cs-bar">
      <input class="input cs-input" data-cs-input type="search" placeholder="Search" aria-label="Search this text" title="Enter: next · Shift+Enter: previous · Esc: clear" spellcheck=${false} autocomplete="off" ref=${input}
        onInput=${(e) => { clearTimeout(timer.current); const v = e.target.value; timer.current = setTimeout(() => run(v), 120); }} onKeyDown=${onKey} />
      <span class="muted cs-count" data-cs-count>${count}</span>
      <button class="btn sm" data-cs-prev title="Previous match (Shift+Enter)" disabled=${!at.length} onClick=${() => step(-1)}>↑</button>
      <button class="btn sm" data-cs-next title="Next match (Enter)" disabled=${!at.length} onClick=${() => step(1)}>↓</button>
      <button class="btn sm" data-copy=${text}>Copy</button>
    </div><pre class="code yaml" data-cs-text ref=${pre}>${parts}</pre>`;
}

function describeTab(kindId, target) {
  return { label: 'Describe', load: async () => codeView(await describeText(kindId, target), 'describe') };
}

// routingTab draws every ingress that shares a host with the given one: which is served, which is
// ignored, and where an ignored ingress's paths really end up.
function routingTab(cluster, namespace, name) {
  return { label: 'Routing', load: async () => {
    const hosts = await api('/api/ingress-routes?' + new URLSearchParams({ cluster, namespace, name }));
    if (!hosts.length) return html`<p class="muted">This ingress has no host rules.</p>`;
    return html`<${RoutingMap} hosts=${hosts} namespace=${namespace} me=${`${namespace}/${name}`} />`;
  } };
}

function RoutingMap({ hosts, namespace, me }) {
  return hosts.map((h) => html`
    <div class="rm">
      <div class="rm-host"><span class="rm-globe">🌐</span><b>${h.host}</b><span class="muted">class ${h.class || '—'}${h.controller && ' · ' + h.controller}</span></div>
      <div class="rm-list">
      ${h.ingresses.map((ri) => {
        const id = `${ri.namespace}/${ri.name}`;
        const ok = ri.served && !ri.reason;
        return html`<div class=${`rm-ing ${ok ? 'ok' : 'bad'} ${id === me ? 'me' : ''}`}>
          <div class="rm-ing-head">
            <span class=${`dot ${ok ? 'ok' : 'bad'}`}></span><b title=${id}>${ri.name}</b>
            <span class="pill">${ri.type}</span>${ri.tls && html`<span class="pill">TLS</span>`}
            <span class="rm-state">${ok ? `served · ${ri.address}` : 'ignored'}</span>
          </div>
          ${ri.namespace !== namespace && html`<div class="muted" style="font-size:12px">namespace ${ri.namespace}</div>`}
          ${ri.paths.length ? ri.paths.map((p) => html`
            <div class="rm-path">
              <code>${p.path}</code><span class=${`rm-arrow ${ok ? '' : 'dead'}`}>${ok ? '──▶' : '─ ─▶'}</span>
              <span class=${`rm-svc ${ok ? '' : 'dead'}`}>${p.service || '—'}${p.port && ':' + p.port}</span>
            </div>
            ${p.fallsTo ? html`<div class="rm-fall">↳ actually answered by <b>${p.fallsTo.ingress.split('/')[1]}</b> <code>${p.fallsTo.path}</code> ──▶ <span class="rm-svc">${p.fallsTo.service}</span></div>`
              : !ok && html`<div class="rm-fall bad">↳ no served route matches: requests get a 404</div>`}`)
          : html`<div class="muted" style="font-size:12.5px">${ri.type === 'master' ? 'master: holds TLS and server settings, paths come from minions' : 'no paths'}</div>`}
          ${ri.ignoredAnnotations?.length > 0 && html`<div class="rm-ignored">not applied by this controller: ${ri.ignoredAnnotations.map((a, i) => html`${i > 0 && ' '}<span class="pill warn">${a}</span>`)}</div>`}
          ${ri.reason && html`<div class="rm-reason">${ri.reason}</div>`}
        </div>`;
      })}
      </div>
    </div>`);
}

const objectQuery = (kind, t) => new URLSearchParams({ cluster: t.cluster, kind, namespace: t.namespace || '', name: t.name });

// summaryFingerprint identifies what a summary shows, leaving out fields that tick without a real
// change (resourceVersion, node heartbeats). Events count by name and count (cols[2]); their age is
// worked out when drawn, so it isn't part of the fingerprint.
const summaryFingerprint = (d, events) => JSON.stringify([d, (events || []).map((e) => [e.name, e.cols?.[2]])],
  (k, v) => (k === 'resourceVersion' || k === 'lastHeartbeatTime' ? undefined : v));

// summaryTab leads every drawer: a per-kind summary built from the live object (see summary.js).
// It's live: while the drawer is open it reloads on the refresh timer and re-renders when the
// fingerprint changes (load({ ifChanged: true }) answers null otherwise).
function summaryTab(kindId, target, { row, detail, fallback }) {
  const tab = { label: 'Summary', live: true };
  let loads = 0, seen = null;
  tab.load = async ({ ifChanged = false } = {}) => {
    const again = loads++ > 0;
    const [d, events] = await Promise.all([
      api('/api/object?' + objectQuery(kindId, target)).catch((e) => ({ error: e })),
      detail && !again ? Promise.resolve(detail.events) : api('/api/resource?' + objectQuery(kindId, target)).then((x) => x.events, () => []),
    ]);
    const key = d.error ? 'error:' + d.error.message : summaryFingerprint(d, events);
    if (ifChanged && key === seen) return null;
    seen = key;
    if (d.error) {
      const msg = d.error.message.replace(/^\d+ /, '');
      const gone = /not found/i.test(msg), denied = /forbidden/i.test(msg);
      const note = html`<p class="muted">${gone ? '🔍 This object no longer exists.' : denied ? "🔒 You don't have access to read this object." : msg}</p>`;
      return fallback ? html`${note}${fallback}` : html`<div class="empty">${note}</div>`;
    }
    // The list row is a snapshot from when the drawer opened, so only the first render uses it.
    const res = renderSummary(kindId, d, { row: again ? null : row, events, open: openRelated, fallback,
      showLogs: (preset) => drawerGo('Logs', preset), reload: () => drawerGo('Summary') });
    return res.html;
  };
  return tab;
}

const singular = (l) => l.replace(/ies$/, 'y').replace(/(sses|ches|shes|xes)$/, (m) => m.slice(0, -2)).replace(/s$/, '');

const LOG_KINDS = new Set(['pods', 'deployments', 'statefulsets', 'daemonsets', 'jobs']);

// eventsTab lists every event about a pod, or a workload with its ReplicaSets and pods, Normal ones
// included: scheduled, pulled, started, killed, backoff... newest first.
function eventsTab(kind, t) {
  return { label: 'Events', load: async () => html`<${EventList} evs=${await api('/api/object-events?' + objectQuery(kind, t))} />` };
}

// replicaSetsTab lists a Deployment's ReplicaSets, one per revision, read when the tab is opened.
function replicaSetsTab(t) {
  return { label: 'ReplicaSets', load: async () => {
    const sets = await api('/api/replicasets?' + new URLSearchParams({ cluster: t.cluster, namespace: t.namespace || '', name: t.name }));
    return html`<${ReplicaSetList} sets=${sets} t=${t} />`;
  } };
}

function ReplicaSetList({ sets, t }) {
  const open = (s) => resourceDrawer('replicasets', { cluster: t.cluster, namespace: t.namespace, name: s.name, status: s.status, health: s.health, created: s.created,
    cols: [s.desired, s.pods, s.ready, t.name, s.revision].map(String) }, ['Desired', 'Current', 'Ready', 'Deployment', 'Revision']).catch((e) => toast(e.message.replace(/^\d+ /, '').slice(0, 140)));
  const old = sets.filter((s) => s.status === 'Empty' && !s.current).length;
  return html`<div class="ev-bar"><span class="muted rv-small">${plural(sets.length, 'ReplicaSet')}${old > 0 ? ` · ${old} without pods, kept to roll back to` : ''}</span><span class="spacer"></span>
      <button class="btn sm" data-rs-refresh onClick=${() => drawerGo('ReplicaSets')}>Refresh</button></div>
    ${sets.length ? html`<div class="table-wrap"><table class="rs-list"><thead><tr><th>Revision</th><th>Name</th><th>Status</th><th>Ready</th><th>Images</th><th>Age</th></tr></thead>
      <tbody>${sets.map((s) => html`<tr key=${s.name} class=${s.status === 'Empty' && !s.current ? 'old' : ''} title="Open this ReplicaSet" onClick=${() => open(s)}>
        <td>${s.revision || '–'}${s.current && html` <span class="pill ok">current</span>`}</td><td class="name" title=${s.name}>${s.name}</td>
        <td title=${s.message || ''}><${HealthPill} h=${s.health} text=${s.status} />${s.message && html`<div class="rs-why">${s.message}</div>`}</td>
        <td>${s.ready}/${s.desired}</td><td class="rs-images">${s.images.map((i) => html`<div title=${i}>${i}</div>`)}</td><td class="muted" title=${new Date(s.created).toLocaleString()}>${ago(s.created)}</td></tr>`)}</tbody></table></div>`
      : html`<div class="empty"><p class="muted">This Deployment has no ReplicaSets yet.</p></div>`}`;
}

function EventList({ evs }) {
  const [warnOnly, setWarnOnly] = useState(false);
  const many = new Set(evs.map((e) => e.object)).size > 1;
  return html`<div class="ev-bar"><label class="lg-chk"><input type="checkbox" role="switch" data-ev-warn checked=${warnOnly} onChange=${(e) => setWarnOnly(e.target.checked)} /> Warnings only</label><span class="spacer"></span>
      <span class="muted rv-small">${evs.length} event${evs.length === 1 ? '' : 's'} · Kubernetes keeps about an hour of them</span>
      <button class="btn sm" data-ev-refresh onClick=${() => drawerGo('Events')}>Refresh</button></div>
    ${evs.length ? html`<div class="ev-list">${evs.map((e) => html`<div class=${`ev-row ${e.type === 'Warning' ? 'warn' : 'normal'}`} hidden=${warnOnly && e.type !== 'Warning'}>
      <span class="ev-when" title=${`${new Date(e.last).toLocaleString()}${e.count > 1 ? ` · first ${new Date(e.first).toLocaleString()}` : ''}`}>${ago(e.last)}</span>
      <span class=${`pill ${e.type === 'Warning' ? 'warn' : ''}`}>${e.reason || e.type}</span>
      <div class="ev-msg">${many && html`<b>${e.object}</b> `}${e.message}${e.count > 1 && html` <span class="muted">×${e.count}</span>`}</div>
    </div>`)}</div>` : html`<div class="empty"><p class="muted">No events right now. Kubernetes drops them after about an hour.</p></div>`}`;
}

// openRelated opens the drawer for an object linked from a summary (a pod, node, volume...).
function openRelated(kind, t) {
  resourceDrawer(kind, { cluster: t.cluster, namespace: t.namespace || '', name: t.name, health: '', status: '', cols: [] }, [])
    .catch((e) => toast(e.message.replace(/^\d+ /, '').slice(0, 140)));
}

// objectDrawer opens summary + describe + details + console for something that points at a Kubernetes
// object; ingresses lead with the routing map.
function objectDrawer({ eyebrow, title, details, cluster, namespace, kind, name, commands }) {
  const kindId = KIND_IDS[kind];
  const tabs = [];
  if (kind === 'Ingress' && name) tabs.push(routingTab(cluster, namespace, name));
  if (kindId && name) {
    const target = { cluster, namespace, name };
    tabs.push(summaryTab(kindId, target, { fallback: details }));
    if (LOG_KINDS.has(kindId)) tabs.push(logsTab(kindId, target), eventsTab(kindId, target));
    if (kindId === 'deployments') tabs.push(replicaSetsTab(target));
    tabs.push(describeTab(kindId, target));
  }
  tabs.push({ label: 'Details', html: details });
  tabs.push(consoleTab(commands, cluster, namespace));
  openDrawer({ eyebrow, title, tabs });
}

async function resourceDrawer(kind, r, columns) {
  const d = await api('/api/resource?' + objectQuery(kind, r));
  const kv = [...(r.status ? [['Status', html`<${HealthPill} h=${r.health} text=${r.status} />`]] : []), ['Cluster', r.cluster], ...(r.namespace ? [['Namespace', r.namespace]] : []),
    ...columns.map((c, i) => [c, r.cols[i] || '–']), ...(r.created ? [['Created', `${new Date(r.created).toLocaleString()} (${ago(r.created)} ago)`]] : []),
    ...(r.started ? [['Last start', `${new Date(r.started).toLocaleString()} (${ago(r.started)} ago)`]] : [])];
  const generic = html`<dl class="kv">${kv.map(([k, v]) => html`<dt>${k}</dt><dd>${v}</dd>`)}</dl>
    <div class="section-title" style="margin-top:6px">Recent warnings</div>
    ${d.events.length ? html`<div class="card alerts">${d.events.map((e) => html`<div class="alert warning"><div class="stripe"></div><div><div class="meta"><b>${e.status}</b><span>${ago(e.created)} ago</span><span>×${e.cols[2]}</span></div><div class="detail">${e.cols[1]}</div></div><div></div></div>`)}</div>`
      : html`<p class="muted">No warning events for this object.</p>`}`;
  const tabs = [summaryTab(kind, r, { row: r.status ? r : null, detail: d, fallback: generic })];
  if (LOG_KINDS.has(kind)) tabs.push(logsTab(kind, r), eventsTab(kind, r));
  if (kind === 'deployments') tabs.push(replicaSetsTab(r));
  if (kind !== 'helm' && kind !== 'clusters') tabs.push(describeTab(kind, r));
  let yamlFrom = d; // the first YAML render reuses the response above; ↻ fetches a fresh one
  tabs.push(
    { label: kind === 'helm' ? 'Release' : 'YAML', load: async () => {
      const x = yamlFrom || await api('/api/resource?' + objectQuery(kind, r));
      yamlFrom = null;
      return codeView(x.yaml, 'yaml');
    } },
    consoleTab(d.commands, r.cluster, r.namespace),
  );
  openDrawer({
    eyebrow: eyebrow('accent', singular(kindLabel(kind)), r.cluster, r.namespace),
    title: r.name,
    tabs,
  });
}

function eventDrawer(r) {
  openDrawer({
    eyebrow: eyebrow('warn', 'Warning event', r.cluster, r.namespace),
    title: r.status + ' · ' + r.cols[0],
    tabs: [{ label: 'Summary', html: html`<dl class="kv"><dt>Object</dt><dd>${r.cols[0]}</dd><dt>Count</dt><dd>${r.cols[2]}</dd><dt>Last seen</dt><dd>${r.cols[3]} ago</dd></dl><pre class="code">${r.cols[1]}</pre>` },
      // involvedObject isn't validated by the API server: only suggest a command for plain names.
      consoleTab(/^[a-z][a-z0-9]{0,62}\/[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$/.test(r.cols[0])
        ? [`kubectl --context ${shQuote(r.cluster)} -n ${shQuote(r.namespace)} describe ${r.cols[0]}`] : [], r.cluster, r.namespace)],
  });
}

// ---------- alerts ----------
function alertDrawer(a) {
  const details = html`<dl class="kv">
      <dt>Severity</dt><dd><span class=${`pill ${SEV_PILL[a.severity]}`}>${a.severity}</span></dd>
      <dt>Cluster</dt><dd>${a.cluster}</dd>${a.namespace && html`<dt>Namespace</dt><dd>${a.namespace}</dd>`}
      ${a.kind && html`<dt>Object</dt><dd>${a.kind}${a.name && ' / ' + a.name}</dd>`}
      <dt>First seen</dt><dd>${new Date(a.firstSeen).toLocaleString()} (${ago(a.firstSeen)} ago)</dd>
      <dt>Last seen</dt><dd>${ago(a.lastSeen)} ago${a.count > 1 && ` · ×${a.count}`}</dd>
      <dt>State</dt><dd>${a.resolved ? 'resolved ' + ago(a.resolvedAt) + ' ago' : a.muted ? (a.mutedUntil ? `muted until ${untilText(a.mutedUntil)}` : 'muted for good') : a.snoozed ? 'snoozed' : 'open'}</dd>
      ${a.mutedNote && html`<dt>Muted because</dt><dd>${a.mutedNote}</dd>`}
    </dl>
    ${a.detail && html`<pre class="code">${a.detail}</pre>`}
    ${a.source === 'azure' && !a.resolved && html`<p><button class="btn primary" data-azure-login>Sign in to Azure</button></p>`}
    <p class="muted mono" style="margin-top:14px">key: ${a.key}</p>`;
  objectDrawer({
    eyebrow: eyebrow(SEV_PILL[a.severity], a.severity, a.cluster, a.namespace),
    title: a.title, details, cluster: a.cluster, namespace: a.namespace, kind: a.kind, name: a.name,
    commands: (a.hint || '').split('\n'),
  });
}

// SearchInput is a search box whose text Preact doesn't control: a re-render while the user types
// (the list catching up with an earlier keystroke) can't put older text back or move the caret.
// It takes value from the URL only when it isn't being typed in (Back, or a link).
function SearchInput({ value, onInput, ...rest }) {
  const ref = useRef(null);
  useLayoutEffect(() => { if (document.activeElement !== ref.current) ref.current.value = value; }, [value]);
  useLayoutEffect(() => { if (value) { ref.current.focus(); ref.current.setSelectionRange(value.length, value.length); } }, []);
  return html`<input ...${rest} ref=${ref} onInput=${(e) => onInput(e.target.value)} />`;
}

const SEVERITIES = [['', 'All'], ['notice', 'Notice+'], ['warning', 'Warning+'], ['critical', 'Critical']];

async function alertsView(scope) {
  const p = route().params;
  const f = { sev: p.get('sev') || '', q: p.get('q') || '', snoozed: p.get('snoozed') || '', muted: p.get('muted') || '' };
  const ov = clustersCache || await loadClusters();
  const all = await api('/api/alerts?' + new URLSearchParams({ scope, muted: '1', limit: '3000', cluster: scopeParam('clusters') }));
  const name = scope === 'all' ? 'history' : 'alerts';
  if (current !== name) return;
  mountScreen(view, html`<${AlertsScreen} key=${name} name=${name} all=${all} f=${f} ov=${ov} />`);
}

function AlertsScreen({ name, all, f, ov }) {
  const history = name === 'history';
  const needle = f.q.toLowerCase();
  const namespaces = [...new Set(all.map((a) => a.namespace).filter(Boolean))].sort();
  const matching = all.filter((a) => inScope('namespaces', a.namespace) && (!f.sev || RANK[a.severity] >= RANK[f.sev]) &&
    (!needle || [a.cluster, a.namespace, a.title, a.detail, a.category].join(' ').toLowerCase().includes(needle)));
  // Snoozed and muted alerts stay off the Alerts page until asked for. History lists the snoozed ones.
  const snoozed = history ? 0 : matching.filter((a) => a.snoozed).length;
  const muted = matching.filter((a) => a.muted).length;
  const items = history ? matching : matching.filter((a) => (f.snoozed || !a.snoozed) && (f.muted || !a.muted));
  const upd = (patch) => go(name, { ...f, ...patch });
  // These two add alerts instead of leaving any out, so they aren't filters to clear: the
  // Clear filters button showing up would push the checkboxes away from the mouse.
  const search = useMemo(() => debounce((q) => go(name, { ...Object.fromEntries(route().params), q }), 300), [name]);
  const ackAll = async () => { await post('/api/alerts/ack-all?' + new URLSearchParams({ cluster: scopeParam('clusters') })); toast('Snoozed'); render(); };
  return html`
    <${Head} title=${history ? 'History' : 'Alerts'} sub=${history ? 'Everything k8s-buddy has seen, including resolved and snoozed.' : 'Open problems across your clusters.'}>
      ${!history && html`<button class="btn" id="ackAll" onClick=${ackAll}>Snooze all</button>`}
    <//>
    <div class="toolbar">
      <${Pickers} clusters=${ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name)} namespaces=${namespaces}
        filtered=${!!f.sev || !!f.q} onClear=${() => { search.cancel(); window.history.replaceState(null, '', '#' + name + '?' + ['snoozed', 'muted'].filter((k) => f[k]).map((k) => k + '=1').join('&')); }} />
      <div class="seg" id="aSev">${SEVERITIES.map(([v, l]) => html`<button data-v=${v} class=${f.sev === v ? 'on' : ''} onClick=${() => upd({ sev: v })}>${l}</button>`)}</div>
      <${SearchInput} class="input search" id="aQ" placeholder="Search alerts…" value=${f.q} onInput=${search} />
      ${!history && html`<label class="toggle"><input type="checkbox" role="switch" id="aSnoozed" checked=${!!f.snoozed} onChange=${(e) => upd({ snoozed: e.target.checked ? '1' : '' })} /> Show snoozed${snoozed > 0 && ` (${snoozed})`}</label>
        <label class="toggle" title="Muted problems that are still going on"><input type="checkbox" role="switch" id="aMuted" checked=${!!f.muted} onChange=${(e) => upd({ muted: e.target.checked ? '1' : '' })} /> Show muted${muted > 0 && ` (${muted})`}</label>`}
      <span class="spacer" style="flex:1"></span><span class="muted" style="min-width:80px;text-align:right">${plural(items.length, 'alert')}${pairing.request ? ' · 1 pairing request' : ''}</span>
    </div>
    <div class="card alerts">${pairing.request && html`<${PairAlertRow} key=${'pair-' + pairing.request.id} kr=${pairing.request} />`}${items.length ? items.map((a) => html`<${AlertRow} key=${a.id} a=${a} />`)
      : !pairing.request && html`<div class="empty"><span class="big">${history ? '🗂️' : '😌'}</span>${history ? 'No history yet.' : 'Nothing needs your attention.'}</div>`}</div>`;
}

// ---------- doctor ----------
let doctorPoll;
// Finding groups start collapsed; remember the ones the user opened across re-renders and re-runs.
const doctorOpen = new Set();
// How findings are listed: grouped by check, or one list by when they were first seen. Remembered.
let doctorOrder = 'check';
try { doctorOrder = localStorage.getItem('buddy.doctor.order') || 'check'; } catch { /* no storage */ }
// Beta features: turned on in Settings; their nav items stay hidden until then.
let beta = new Set();
async function loadBeta() {
  try {
    const s = await api('/api/settings');
    beta = new Set(s.beta || []);
    document.getElementById('navLogs').hidden = !s.logCollection?.enabled && current !== 'logs';
  } catch { /* keep what we had */ }
  document.getElementById('navCost').hidden = !beta.has('cost');
  return beta;
}
loadBeta();

async function spikesPage() {
  const ov = clustersCache || await loadClusters();
  if (current !== 'spikes') return;
  const monitored = ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name);
  pruneClusters(monitored);
  await spikesView(view, { current: () => current, monitored, openWorkload: (r) => openRelated(KIND_IDS[r.kind] || 'pods', { cluster: r.cluster, namespace: r.namespace, name: r.workload }) });
}

async function upgradePage() {
  const ov = clustersCache || await loadClusters();
  if (current !== 'upgrade') return;
  const monitored = ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name);
  pruneClusters(monitored);
  await upgradeView(view, { current: () => current, monitored, open: openRelated, drawer: openDrawer, toast, count: refreshUpgrades });
}

// The sidebar counts the clusters being upgraded, whatever screen is open.
async function refreshUpgrades() {
  if (document.hidden) return;
  try {
    const n = (await api('/api/upgrades')).filter((c) => !c.marked && ['upgrading', 'draining', 'finishing'].includes(c.state)).length;
    document.getElementById('navUpgrade').textContent = n ? String(n) : '';
  } catch { /* the next one */ }
}
refreshUpgrades();
setInterval(refreshUpgrades, 15000);

async function quotasPage() {
  const ov = clustersCache || await loadClusters();
  if (current !== 'quotas') return;
  const monitored = ov.clusters.filter((c) => c.status !== 'excluded').map((c) => c.name);
  pruneClusters(monitored);
  await quotasView(view, { current: () => current, monitored, openWorkload: (r) => openRelated(KIND_IDS[r.kind] || 'pods', { cluster: r.cluster, namespace: r.namespace, name: r.workload }) });
}

async function costPage() {
  if (!(await loadBeta()).has('cost')) {
    if (current === 'cost') mountScreen(view, html`<${Head} title="Cost" sub="A beta feature." /><div class="card empty"><span class="big">🧪</span>Cost is a beta feature.<br /><span class="muted">Turn it on in Settings → Beta features.</span><br /><a class="btn sm" style="margin-top:10px" href="#settings">Open Settings</a></div>`);
    return;
  }
  await costView(view, () => current);
}

// doctorNext: " Next automatic checkup in 5 h." (empty when the schedule is off).
function doctorNext(rep) {
  if (!rep.nextAt) return ' Automatic checkups are off (Settings).';
  const mins = Math.max(1, Math.round((new Date(rep.nextAt) - Date.now()) / 60000));
  return ` Next automatic checkup in ${mins < 60 ? `${mins} min` : `${Math.round(mins / 60)} h`}.`;
}

async function doctor() {
  const rep = await api('/api/doctor');
  if (current !== 'doctor') return;
  document.getElementById('navDoctor').textContent = rep.finishedAt ? String(rep.findings.length) : '';
  mountScreen(view, html`<${Doctor} rep=${rep} />`);
  clearTimeout(doctorPoll);
  if (rep.running) doctorPoll = setTimeout(() => current === 'doctor' && doctor(), 700);
}

// ---------- doctor: ignore and snooze ----------
// A finding someone leaves as it is on purpose (an unused claim kept so a workload scales back up
// fast) can be ignored for good or snoozed for some days, with a note saying why. It's stored with
// the app's settings; nothing changes on the cluster.
const SNOOZE_DAYS = [1, 7, 30, 90];
const untilText = (t) => new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });

// DayPicker: 1, 7, 30, 90 or any number of days, and 0 for good where that is offered (forGood).
// It tells onPick the number, or null while what is typed isn't 1 to 365.
function DayPicker({ value, forGood, onPick }) {
  const [custom, setCustom] = useState('');
  return html`<div class="ack-days"><div class="seg">${[...SNOOZE_DAYS, ...(forGood ? [0] : [])].map((d) => html`<button type="button" data-days=${d} class=${custom === '' && value === d ? 'on' : ''} onClick=${() => { setCustom(''); onPick(d); }}>${d ? plural(d, 'day') : 'For good'}</button>`)}</div>
    <input class="input" type="number" min="1" max="365" placeholder="Days" aria-label="Custom number of days" id="ackCustom" value=${custom} style="width:80px"
      onInput=${(e) => { const v = e.currentTarget.value, n = Number(v); setCustom(v); onPick(v === '' ? 7 : Number.isInteger(n) && n >= 1 && n <= 365 ? n : null); }} /></div>`;
}

// askForm shows a form over the page and resolves with what it gives done(), false when dismissed.
function askForm(form, focus) {
  const prev = document.activeElement;
  const m = document.createElement('div');
  m.className = 'ask-modal';
  document.body.appendChild(m);
  return new Promise((resolve) => {
    const done = (v) => { unmount(m); m.remove(); document.removeEventListener('keydown', key, true); prev?.focus?.(); resolve(v); };
    const key = (e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); done(false); } };
    document.addEventListener('keydown', key, true);
    mount(m, html`<div class="tag-scrim" onClick=${() => done(false)}></div>${form(done)}`);
    m.querySelector(focus)?.focus();
  });
}

function MuteForm({ a, done }) {
  const [days, setDays] = useState(7);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const submit = async (e) => {
    e.preventDefault();
    if (days === null || busy) return;
    setBusy(true); setErr('');
    try { await api(`/api/alerts/${a.id}/mute${days ? `?days=${days}` : ''}`, { method: 'POST', body: JSON.stringify({ note: note.trim() }) }); done(days ? plural(days, 'day') : 'good'); } catch (e2) { setErr(e2.message.replace(/^\d+ /, '')); setBusy(false); }
  };
  return html`<form class="tag-box ask-box ack-box" role="dialog" aria-modal="true" aria-labelledby="muteT" onSubmit=${submit}>
    <div class="tag-head"><b id="muteT">Mute ${a.title}</b>
      <span class="muted">${days === 0 ? 'Hidden and not counted from now on.' : 'Hidden and not counted for a while. If the problem is still there when the mute ends, it comes back by itself.'} Show muted lists it in the meantime.</span></div>
    <div class="ack-body"><${DayPicker} value=${days} forGood=${true} onPick=${setDays} />
      <input class="input" id="muteNote" maxlength="500" placeholder="Reason (optional), e.g. fixed in the next release" value=${note} onInput=${(e) => setNote(e.currentTarget.value)} />
      ${days === null && html`<span class="muted" style="color:var(--bad)">Mute for 1 to 365 days.</span>`}
      ${err && html`<span style="color:var(--bad)">${err}</span>`}</div>
    <div class="tag-foot"><span class="spacer"></span><button type="button" class="btn sm" onClick=${() => done(false)}>Cancel</button>
      <button type="submit" class="btn sm primary" id="muteOk" disabled=${days === null || busy}>${days === null ? 'Mute' : days ? `Mute for ${plural(days, 'day')}` : 'Mute for good'}</button></div>
  </form>`;
}

// muteAlert asks for how long, and mutes the alert. True when done.
async function muteAlert(a) {
  const how = await askForm((done) => html`<${MuteForm} a=${a} done=${done} />`, '#muteNote');
  if (how) toast(`Muted for ${how}`);
  return !!how;
}
const findingRef = (x) => ({ cluster: x.cluster, check: x.check, kind: x.kind, namespace: x.namespace || '', name: x.name });

function AckForm({ x, snooze, done }) {
  const [days, setDays] = useState(7);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const bad = snooze && days === null;
  const submit = async (e) => {
    e?.preventDefault();
    if (bad || busy) return;
    setBusy(true); setErr('');
    try {
      await api('/api/doctor/ack', { method: 'POST', body: JSON.stringify({ ...findingRef(x), note: note.trim(), days: snooze ? days : 0 }) });
      done(true);
    } catch (e2) { setErr(e2.message.replace(/^\d+ /, '')); setBusy(false); }
  };
  return html`<form class="tag-box ask-box ack-box" role="dialog" aria-modal="true" aria-labelledby="ackT" onSubmit=${submit}>
    <div class="tag-head"><b id="ackT">${snooze ? 'Snooze' : 'Ignore'} ${x.name}</b>
      <span class="muted">${snooze ? 'Hidden and not counted for a while. When the snooze ends it comes back by itself, if the checkup still finds it.'
        : 'Hidden and not counted from now on. It is listed under Ignored and snoozed, where you can un-ignore it.'}</span></div>
    <div class="ack-body">
      ${snooze && html`<${DayPicker} value=${days} onPick=${setDays} />`}
      <input class="input" id="ackNote" maxlength="500" placeholder="Note (optional), e.g. kept for fast scale-up" value=${note} onInput=${(e) => setNote(e.currentTarget.value)} />
      ${bad && html`<span class="muted" style="color:var(--bad)">Snooze for 1 to 365 days.</span>`}
      ${err && html`<span style="color:var(--bad)">${err}</span>`}
    </div>
    <div class="tag-foot"><span class="spacer"></span><button type="button" class="btn sm" onClick=${() => done(false)}>Cancel</button>
      <button type="submit" class="btn sm primary" id="ackOk" disabled=${bad || busy}>${snooze ? `Snooze${bad ? '' : ' for ' + plural(days, 'day')}` : 'Ignore'}</button></div>
  </form>`;
}

// ackFinding asks for a note (and how long, to snooze) and acknowledges the finding. True when done.
const ackFinding = (x, snooze) => askForm((done) => html`<${AckForm} x=${x} snooze=${snooze} done=${done} />`, '#ackNote');

async function ackAndRefresh(x, snooze) {
  if (!(await ackFinding(x, snooze))) return false;
  toast(snooze ? 'Snoozed' : 'Ignored');
  refreshBadges();
  if (current === 'doctor') doctor();
  return true;
}

async function unackFinding(x) {
  try {
    await api('/api/doctor/unack', { method: 'POST', body: JSON.stringify(findingRef(x)) });
  } catch (e) { toast(e.message); return; }
  toast(x.ack.until ? 'Snooze ended' : 'Un-ignored');
  refreshBadges();
  if (current === 'doctor') doctor();
}

// timeLeft: "3 days", "5 hours", "20 minutes" until t, rounded up.
function timeLeft(t) {
  const m = Math.max(1, Math.ceil((t - Date.now()) / 60000));
  return m >= 1440 ? plural(Math.ceil(m / 1440), 'day') : m >= 60 ? plural(Math.ceil(m / 60), 'hour') : plural(m, 'minute');
}

// ackLine: "Ignored by Sam 3d ago · kept for fast scale-up" or "Snoozed … · back Mar 4, 10:00 AM (in 3 days)".
function ackLine(a) {
  const until = a.until && new Date(a.until);
  return html`${until ? 'Snoozed' : 'Ignored'}${a.by && ` by ${a.by}`} ${ago(a.at)} ago${until && html` · back <b>${untilText(until)}</b> (in ${timeLeft(until)})`}${a.note && html` · <i>${a.note}</i>`}`;
}

const DOCTOR_ORDERS = [['check', 'By check'], ['newest', 'Newest first'], ['oldest', 'Oldest first']];

// ScanProgress: a checkup the user started, cluster by cluster (they're checked side by side).
function ScanProgress({ p }) {
  const done = p.total - p.waiting.length;
  const rest = p.waiting.length > 4 ? `${p.waiting.slice(0, 4).join(', ')} and ${p.waiting.length - 4} more` : p.waiting.join(', ');
  return html`<div class="scan"><div class="bar" role="progressbar" aria-label="Clusters checked" aria-valuemin="0" aria-valuemax=${p.total} aria-valuenow=${done}><span style=${`width:${p.total ? (100 * done) / p.total : 0}%`}></span></div>
    <p>${done} of ${plural(p.total, 'cluster')} checked${rest ? ` · still checking ${rest}` : ' · getting the list of kernel flaws'}</p></div>`;
}

const SKIPPED_NAMES = { pdbs: 'disruption budgets', hpas: 'autoscalers', pvs: 'volumes', endpointslices: 'service endpoints' };

// Skipped: what a checkup couldn't look at, in a line. With no connection every read on every cluster
// fails, so the raw errors stay folded.
function Skipped({ errors }) {
  const clusters = errors.filter(([c]) => c !== 'Kernel flaws');
  const what = [...new Set(clusters.flatMap(([, e]) => e.split('; ').map((p) => p.match(/^([a-z]+): /)?.[1]).filter(Boolean)))].map((k) => SKIPPED_NAMES[k] || k);
  return html`<details class="skipped"><summary>${clusters.length > 0 && html`<b>${plural(clusters.length, 'cluster')} couldn't be fully checked</b>, so problems may be missing (${what.join(', ')}). `}
      ${clusters.length < errors.length && html`Couldn't download the list of kernel flaws. `}<u>Click to see why</u></summary>
    <div>${errors.map(([c, e]) => html`<p key=${c}><b>${c}</b> ${e}</p>`)}</div></details>`;
}

function Doctor({ rep }) {
  const findings = rep.findings.filter((x) => inScope('clusters', x.cluster) && inScope('namespaces', x.namespace));
  const byCheck = Object.fromEntries(rep.checks.map((c) => [c.id, []]));
  findings.forEach((x) => (byCheck[x.check] ||= []).push(x));
  const ran = !!rep.finishedAt;
  const resolved = (rep.resolved || []).filter((x) => inScope('clusters', x.cluster) && inScope('namespaces', x.namespace));
  const acked = (rep.acknowledged || []).filter((x) => inScope('clusters', x.cluster) && inScope('namespaces', x.namespace));
  // "new": found by the latest checkup and not before. Not on a first checkup, where everything would be.
  const fresh = (x) => x.firstSeen && new Date(x.firstSeen) >= new Date(rep.startedAt);
  const isNew = rep.findings.some((x) => !fresh(x)) || (rep.resolved || []).length ? fresh : () => false;
  const newCount = rep.findings.filter(isNew).length;
  const clusters = [...new Set(rep.findings.map((x) => x.cluster))].sort();
  const checkTitle = (id) => rep.checks.find((c) => c.id === id)?.title || id;
  const t = (x) => (x.firstSeen ? new Date(x.firstSeen).getTime() : 0);
  const byTime = [...findings].sort((a, b) => (doctorOrder === 'newest' ? t(b) - t(a) : t(a) - t(b)));
  const openFinding = (x) => {
    const check = rep.checks.find((c) => c.id === x.check);
    objectDrawer({
      // Ignore and Snooze sit in the header, so they're at hand on every tab.
      eyebrow: html`${eyebrow(SEV_PILL[x.severity], check?.title || x.check, x.cluster, x.namespace)}
        <span class="ack-acts"><button class="btn sm" data-ack="ignore" title="Leave it as it is: stop showing and counting it" onClick=${async () => { if (await ackAndRefresh(x, false)) closeDrawer(); }}>Ignore</button>
          <button class="btn sm" data-ack="snooze" title="Hide it for some days" onClick=${async () => { if (await ackAndRefresh(x, true)) closeDrawer(); }}>Snooze…</button></span>`,
      title: x.name, cluster: x.cluster, namespace: x.namespace, kind: x.kind, name: x.check === 'leftover-pods' ? '' : x.name,
      details: html`<p>${x.message}</p>${check && html`<p class="muted">${check.description}</p>`}`,
      commands: [x.hint || ''],
    });
  };
  const setOrder = (v) => {
    doctorOrder = v;
    try { localStorage.setItem('buddy.doctor.order', doctorOrder); } catch { /* no storage */ }
    doctor();
  };
  const toggled = (id) => (e) => { e.currentTarget.open ? doctorOpen.add(id) : doctorOpen.delete(id); };
  const row = (x, withCheck) => html`<div class="finding" key=${rep.findings.indexOf(x)}><div class="what">${isNew(x) && html`<span class="pill notice">new</span> `}${x.name} <span class="muted" style="font-weight:400">· ${x.cluster}${x.namespace && ' / ' + x.namespace}${x.firstSeen && ` · since ${ago(x.firstSeen)} ago`}</span></div>
          <div class="msg">${withCheck && html`<b>${checkTitle(x.check)}</b> · `}${x.message}</div>
          <div class="act"><button class="btn sm" data-ignore=${rep.findings.indexOf(x)} title="Leave it as it is: stop showing and counting it" onClick=${() => ackAndRefresh(x, false)}>Ignore</button>
            <button class="btn sm" data-snooze=${rep.findings.indexOf(x)} title="Hide it for some days" onClick=${() => ackAndRefresh(x, true)}>Snooze…</button>
            <button class="btn sm primary" data-finding=${rep.findings.indexOf(x)} onClick=${() => openFinding(x)}>Open</button></div></div>`;
  const errors = Object.entries(rep.errors || {});
  return html`
    <${Head} title="Doctor" sub="A checkup for things that are quietly wrong: runs on its own a few times a day (Settings), or whenever you like." />
    <div class="card hero">
      <div><h2>${rep.running ? 'Examining your clusters…' : ran ? `${plural(rep.findings.length, 'finding')} across ${plural(rep.clusters.length, 'cluster')}${newCount ? ` · ${newCount} new` : ''}` : 'Give your clusters a checkup'}</h2>
        ${(rep.acknowledged || []).length > 0 && html`<p class="muted">${plural(rep.acknowledged.length, 'finding')} ignored or snoozed, not counted. <a href="#" onClick=${(e) => { e.preventDefault(); doctorOpen.add('acknowledged'); doctor(); setTimeout(() => document.querySelector('[data-check="acknowledged"]')?.scrollIntoView({ block: 'start', behavior: 'smooth' }), 50); }}>See them</a></p>`}
        <p>${rep.running ? 'Looking for dangling services, broken ingresses, disruption budgets that block drains, orphaned volumes and more.'
          : ran ? `Last run ${ago(rep.finishedAt)} ago${rep.scheduled ? ' (automatic)' : ''}, took ${Math.max(1, Math.round((new Date(rep.finishedAt) - new Date(rep.startedAt)) / 1000))}s.${doctorNext(rep)}`
          : 'Looks for dangling services and ingresses, PDBs that will block upgrades, orphaned disks, unused claims and leftover pods. Read-only.'}</p></div>
      <div class="spacer"></div>
      <button class="btn primary" id="runDoctor" disabled=${!!rep.running} onClick=${async () => { await post('/api/doctor'); doctor(); }}>${rep.running ? html`<span class="spinner"></span>Running…` : ran ? 'Run again' : 'Run checkup'}</button>
      ${rep.running && !rep.scheduled && rep.progress && html`<${ScanProgress} p=${rep.progress} />`}
    </div>
    ${ran && clusters.length > 0 && html`<div class="toolbar" style="margin-top:16px"><div class="seg" id="docOrder">${DOCTOR_ORDERS.map(([v, l]) => html`<button data-v=${v} class=${doctorOrder === v ? 'on' : ''} onClick=${() => setOrder(v)}>${l}</button>`)}</div>
      <${Pickers} clusters=${clusters} namespaces=${[...new Set(rep.findings.map((x) => x.namespace).filter(Boolean))].sort()} />
      ${findings.length !== rep.findings.length && html`<span class="muted">${findings.length} of ${rep.findings.length} findings in scope</span>`}</div>`}
    ${errors.length > 0 && html`<${Skipped} errors=${errors} />`}
    ${ran && doctorOrder !== 'check' && html`<div class="card check" style="padding-top:4px">${byTime.length ? byTime.map((x) => row(x, true)) : html`<div class="finding muted">Nothing found.</div>`}</div>`}
    ${ran && doctorOrder === 'check' && rep.checks.map((c) => {
      const list = byCheck[c.id] || [];
      const worst = list.reduce((m, x) => Math.max(m, RANK[x.severity]), -1);
      return html`<details class="card check" key=${c.id} data-check=${c.id} open=${list.length > 0 && doctorOpen.has(c.id)} onToggle=${toggled(c.id)}>
        <summary><span class=${`pill ${!list.length ? 'ok' : worst >= 2 ? 'warn' : worst === 1 ? 'notice' : ''}`}>${list.length || '✓'}</span>
          <div><div class="t">${c.title}</div><div class="d">${c.description}</div></div><span class="chev">›</span></summary>
        ${list.map((x) => row(x))}
      </details>`;
    })}
    ${acked.length > 0 && html`<details class="card check" data-check="acknowledged" open=${doctorOpen.has('acknowledged')} onToggle=${toggled('acknowledged')}>
      <summary><span class="pill">${acked.length}</span>
        <div><div class="t">Ignored and snoozed</div><div class="d">Findings you're leaving as they are: not shown above and not counted. Snoozed ones come back when the snooze ends.</div></div><span class="chev">›</span></summary>
      ${acked.map((x) => html`<div class="finding" key=${[x.cluster, x.check, x.kind, x.namespace, x.name].join('|')}><div class="what">${x.name} <span class="muted" style="font-weight:400">· ${x.cluster}${x.namespace && ' / ' + x.namespace}</span></div>
        <div class="msg"><b>${checkTitle(x.check)}</b> · ${x.found ? x.message : html`not found by the latest checkup${x.message && ` (was: ${x.message})`}`}</div>
        <div class="msg">${ackLine(x.ack)}</div>
        <div class="act"><button class="btn sm" data-unack=${x.name} onClick=${() => unackFinding(x)}>${x.ack.until ? 'End snooze' : 'Un-ignore'}</button></div></div>`)}
    </details>`}
    ${ran && resolved.length > 0 && html`<details class="card check" data-check="resolved" open=${doctorOpen.has('resolved')} onToggle=${toggled('resolved')}>
      <summary><span class="pill ok">${resolved.length}</span>
        <div><div class="t">Resolved recently</div><div class="d">Findings a later checkup no longer found, kept for a week.</div></div><span class="chev">›</span></summary>
      ${resolved.map((x) => html`<div class="finding"><div class="what">${x.name} <span class="muted" style="font-weight:400">· ${x.cluster}${x.namespace && ' / ' + x.namespace}</span></div>
        <div class="msg">${checkTitle(x.check)}: resolved ${ago(x.resolvedAt)} ago${x.firstSeen && `, first seen ${ago(x.firstSeen)} ago`}. ${x.message}</div></div>`)}
    </details>`}`;
}

// ---------- settings ----------
const SETTINGS_TABS = [['clusters', 'Clusters'], ['alerts', 'Alerts & buddy'], ['appearance', 'Appearance'], ['doctor', 'Doctor'], ['usage', 'Usage & quotas'], ['logs', 'Log collection'], ['mcp', 'MCP'], ['updates', 'Updates'], ['beta', 'Beta']];
const loadTab = () => { try { return localStorage.getItem('buddy.settings.tab') || 'clusters'; } catch { return 'clusters'; } };
const storeTab = (t) => { try { localStorage.setItem('buddy.settings.tab', t); } catch { /* private mode */ } };

let settingsGen = 0;
async function settings(params) {
  const [s, ov] = await Promise.all([api('/api/settings'), loadClusters(), loadReleases()]);
  if (current !== 'settings') return;
  let tab = params?.get('tab') || loadTab();
  if (!SETTINGS_TABS.some(([k]) => k === tab)) tab = 'clusters';
  storeTab(tab);
  // Each call starts over from what's saved (a fresh key drops the old form's state).
  mountScreen(view, html`<${Settings} key=${++settingsGen} s=${s} ov=${ov} startTab=${tab} />`);
}

const newMCPKey = () => [...crypto.getRandomValues(new Uint8Array(32))].map((b) => b.toString(16).padStart(2, '0')).join('');
const shortDate = (d) => new Date(d).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
const MAX_LOG_NS = 50;

// listedContexts are the contexts Settings lists: the ones in the kubeconfig now.
const listedContexts = (ov) => ov.clusters.filter((c) => !c.goneSince).map((c) => c.name);

// Settings holds every field in state, so a re-render never puts back a value the user changed;
// Save sends it all at once. Leaving with unsaved changes asks Save, Discard or Cancel.
function Settings({ s, ov, startTab }) {
  const [tab, setTab] = useState(startTab);
  const [form, setForm] = useState(() => ({
    excluded: new Set(s.excludedContexts),
    // Tags of contexts not in the kubeconfig right now are carried through unchanged.
    tags: Object.fromEntries([...new Set([...Object.keys(s.clusterTags || {}), ...ov.clusters.map((c) => c.name)])].map((n) => [n, (s.clusterTags?.[n] || []).join(', ')])),
    kubeconfig: s.kubeconfig || '',
    doctorEvery: s.doctorEvery || '6h',
    updateCheck: s.updateCheck !== 'off',
    mcpOn: !!s.mcp?.enabled, mcpPort: String(s.mcp?.port || 7411), mcpKey: s.mcp?.key || '',
    nudgeLevel: s.nudgeLevel,
    showCharacter: !!s.showCharacter, showBubble: !!s.showBubble, buddySize: s.buddySize || 'large',
    appSwitcher: s.appSwitcher || 'menubar',
    displaySize: s.displaySize || 100,
    snoozeHours: String(s.snoozeHours), historySize: String(s.historySize),
    usageHistory: !!s.usageHistory, usageRetentionDays: s.usageRetentionDays,
    logOn: !!s.logCollection?.enabled, logDays: s.logCollection?.retentionDays || 7,
    logNs: Object.fromEntries(Object.entries(s.logCollection?.namespaces || {}).map(([c, v]) => [c, [...v]])),
    beta: new Set(s.beta || []),
    ignoredNamespaces: s.ignoredNamespaces.join('\n'),
    muted: [...s.mutedKeys],
  }));
  const [dirty, setDirty] = useState(false);
  const [dead, setDead] = useState(false); // discarded, being replaced by a fresh page
  const [showKey, setShowKey] = useState(false);
  const [mcpTick, setMcpTick] = useState(0);
  const [reload, setReload] = useState({ busy: false, msg: '' });
  const [usageStats, setUsageStats] = useState('');
  const [logStats, setLogStats] = useState('');
  const [pruning, setPruning] = useState(false);
  const set = (patch) => { setForm((f) => ({ ...f, ...(typeof patch === 'function' ? patch(f) : patch) })); setDirty(true); };
  const field = (k) => (e) => set({ [k]: e.target.type === 'checkbox' ? e.target.checked : e.target.value });
  // The latest state, for the leave guard and save, which run outside a render.
  const live = useRef();
  live.current = { form, dirty, dead };

  // save PUTs every tab's settings at once; resolves whether it worked.
  const save = async () => {
    const { form: f, dead: gone } = live.current;
    if (gone) return false;
    const logCollection = { enabled: f.logOn, retentionDays: +f.logDays, namespaces: Object.fromEntries(Object.entries(f.logNs).filter(([, v]) => v.length)) };
    const next = {
      ...s, nudgeLevel: f.nudgeLevel, unmute: s.mutedKeys.filter((k) => !f.muted.includes(k)),
      // Contexts not listed (missing from the kubeconfig for now) keep their exclusion.
      excludedContexts: [...new Set([...listedContexts(ov).filter((n) => f.excluded.has(n)), ...(s.excludedContexts || []).filter((n) => !listedContexts(ov).includes(n))])],
      kubeconfig: f.kubeconfig.trim(),
      showBubble: f.showBubble, showCharacter: f.showCharacter, buddySize: f.buddySize,
      appSwitcher: f.appSwitcher,
      displaySize: +f.displaySize === 100 ? 0 : +f.displaySize,
      snoozeHours: +f.snoozeHours, historySize: +f.historySize,
      usageHistory: f.usageHistory,
      beta: [...f.beta],
      clusterTags: Object.fromEntries(Object.entries(f.tags).map(([n, v]) => [n, v.split(/[,\s]+/).map((t) => t.trim()).filter(Boolean)]).filter(([, v]) => v.length)),
      usageRetentionDays: +f.usageRetentionDays,
      doctorEvery: f.doctorEvery,
      updateCheck: f.updateCheck ? 'on' : 'off',
      logCollection,
      mcp: { enabled: f.mcpOn, port: +f.mcpPort || 7411, key: f.mcpKey.trim() },
      ignoredNamespaces: f.ignoredNamespaces.split('\n').map((x) => x.trim()).filter(Boolean),
    };
    let saved;
    try { saved = await api('/api/settings', { method: 'PUT', body: JSON.stringify(next) }); } catch (e) { toast(e.message.replace(/^\d+ /, '')); return false; }
    toast('Settings saved');
    s.mutedKeys = f.muted; // unmuted now: saving again must not undo a mute made since
    // The server expands ~ and $HOME: show the file it actually reads.
    if (saved && typeof saved.kubeconfig === 'string') {
      s.kubeconfig = saved.kubeconfig;
      if (live.current.form.kubeconfig.trim() === next.kubeconfig) setForm((g) => ({ ...g, kubeconfig: saved.kubeconfig }));
    }
    setDirty(false);
    applyDisplaySize(+f.displaySize); // a browser zooms the page itself; the app's windows are zoomed for it
    s.logCollection = logCollection;
    setMcpTick((n) => n + 1);
    loadBeta();
    setTimeout(loadClusters, 1500);
    return true;
  };
  // askLeave: with unsaved changes, asks Save, Discard or Cancel. Resolves 'clean', 'saved',
  // 'discarded', or null to stay.
  const askLeave = async () => {
    if (!live.current.dirty) return 'clean';
    const k = await askDialog({ title: 'Save your changes?', text: 'Settings has changes that aren\'t saved yet.',
      buttons: [{ key: 'cancel', label: 'Cancel' }, { key: 'discard', label: 'Discard', kind: 'danger' }, { key: 'save', label: 'Save', kind: 'primary' }] });
    if (k === 'save') return (await save()) ? 'saved' : null;
    if (k === 'discard') { live.current.dirty = false; live.current.dead = true; setDirty(false); setDead(true); return 'discarded'; }
    return null;
  };
  useEffect(() => { leaveGuard = async () => (await askLeave()) !== null; }, []);
  useLayoutEffect(() => { storeTab(tab); history.replaceState(null, '', '#settings?tab=' + tab); shownHash = location.hash; }, [tab]);
  const pickTab = async (t) => {
    if (t === tab || live.current.dead) return;
    const how = await askLeave();
    if (!how || current !== 'settings') return;
    if (how === 'discarded') { storeTab(t); settings(new URLSearchParams({ tab: t })); return; } // start over from what's saved
    setTab(t);
  };

  const drawLogStats = () => api('/api/collected-logs/stats').then((st) => {
    if (!st.available) return setLogStats('unavailable: its file could not be opened');
    const oldest = st.oldest && !st.oldest.startsWith('0001') ? new Date(st.oldest) : null;
    setLogStats(oldest ? `${(st.bytes / 1048576).toFixed(st.bytes > 10485760 ? 0 : 1)} MB · since ${shortDate(oldest)}` : 'nothing collected');
  }).catch(() => {});
  useEffect(() => {
    drawLogStats();
    api('/api/usage/stats').then((st) => {
      if (!st.available) return;
      const mb = (st.bytes / 1048576).toFixed(st.bytes > 10485760 ? 0 : 1);
      setUsageStats(st.samples ? `${mb} MB · since ${shortDate(st.oldest)}` : 'nothing recorded yet');
    }).catch(() => {});
  }, []);

  const prune = async () => {
    const k = await askDialog({ title: 'Delete collected logs?', text: 'Every collected log line is deleted from this computer. This can\'t be undone.',
      buttons: [{ key: 'cancel', label: 'Cancel' }, { key: 'delete', label: 'Delete', kind: 'danger' }] });
    if (k !== 'delete') return;
    setPruning(true);
    try { await post('/api/collected-logs/prune'); toast('Collected logs deleted'); } catch (err) { toast(err.message.replace(/^\d+ /, '')); }
    setPruning(false);
    drawLogStats();
  };
  const reloadKube = async () => {
    setReload({ busy: true, msg: 'Reading the kubeconfig…' });
    let msg;
    try {
      const r = await api('/api/kubeconfig/reload', { method: 'POST' });
      const parts = [`${r.contexts} context${r.contexts === 1 ? '' : 's'}`];
      if (r.added.length) parts.push(`new: ${r.added.join(', ')}`);
      if (r.removed.length) parts.push(`removed: ${r.removed.join(', ')}`);
      msg = r.error ? `Couldn't read it: ${r.error}` : `Reloaded · ${parts.join(' · ')}${r.added.length || r.removed.length ? '' : ' · no changes'}`;
      if ((r.added.length || r.removed.length) && !live.current.dirty) setTimeout(() => { if (current === 'settings') settings(); }, 1500);
    } catch (err) {
      msg = err.message.replace(/^\d+ /, '');
    }
    setReload({ busy: false, msg });
  };
  const byName = Object.fromEntries(ov.clusters.map((c) => [c.name, c]));
  const setAll = (fn) => set((f) => ({ excluded: new Set(ov.clusters.map((c) => c.name).filter((n) => fn(n, f.excluded.has(n)))) }));
  const row = (t, label, desc, body) => html`<div class="row" data-tab=${t} hidden=${tab !== t}><div class="lbl"><b>${label}</b><span>${desc}</span></div>${body}</div>`;
  const opts = (list, cur) => list.map(([v, l]) => html`<option value=${v} selected=${String(v) === String(cur)}>${l}</option>`);
  const toggle = (id, k, label) => html`<label class="toggle" style="color:var(--text)"><input type="checkbox" role="switch" id=${id} checked=${form[k]} onChange=${field(k)} /> ${label}</label>`;
  return html`
    <${Head} title="Settings" sub="Saved to your user config directory." />
    <div class="tabs set-tabs" role="tablist">${SETTINGS_TABS.map(([k, l]) => html`<button role="tab" data-settab=${k} aria-selected=${String(k === tab)} class=${k === tab ? 'on' : ''} onClick=${() => pickTab(k)}>${l}</button>`)}</div>
    <div class="card form">
      ${row('clusters', 'Clusters to watch', "Uncheck contexts you don't care about. Contexts you delete from your kubeconfig disappear here; what you set for them is kept for 90 days in case they come back.", html`
        <div>
          <div class="toolbar"><button class="btn sm" id="selNone" onClick=${() => setAll(() => true)}>Uncheck all</button><button class="btn sm" id="selAll" onClick=${() => setAll(() => false)}>Check all</button><button class="btn sm danger" id="selBad" onClick=${() => setAll((n, ex) => ex || byName[n]?.status === 'error')}>Uncheck unreachable</button></div>
          <div class="ctx-list">${ov.clusters.filter((c) => listedContexts(ov).includes(c.name)).map((c) => html`<label key=${c.name}><input type="checkbox" data-ctx=${c.name} checked=${!form.excluded.has(c.name)} onChange=${(e) => set((f) => { const ex = new Set(f.excluded); e.target.checked ? ex.delete(c.name) : ex.add(c.name); return { excluded: ex }; })} />
            <span class=${`dot ${c.status === 'connected' ? clusterHealth(c) : c.status}`}></span><span class="n">${c.name}</span>${c.version && ver(c.version, 'ctx-ver')}<span class="muted" style="font-size:12px">${statusLabel[c.status] || c.status}</span>
            <input class="input tag-in" data-tags=${c.name} value=${form.tags[c.name]} onInput=${(e) => set((f) => ({ tags: { ...f.tags, [c.name]: e.target.value } }))} placeholder="tags: prod, eastus" title="Your own tags for this cluster, comma-separated. Stored only in k8s-buddy's settings, never in your kubeconfig." spellcheck=${false} autocomplete="off" /></label>`)}</div>
          <button class="btn sm" data-tag-edit="" style="margin-top:8px">Edit cluster tags…</button>
          <p class="muted" style="font-size:12px;margin:6px 0 0">Tags are yours: kept only in k8s-buddy's settings on this computer (never written to your kubeconfig). Use them to filter clusters, and in Cost optimization to group clusters that could share capacity.</p>
        </div>`)}
      ${row('clusters', 'Kubeconfig', 'Empty uses $KUBECONFIG or ~/.kube/config. ~ and $HOME are expanded when you save, so this shows the file that is read. New and removed contexts are picked up every 30 seconds, or right away with Reload.', html`
        <div><div style="display:flex;gap:8px"><input class="input" id="kubeconfig" style="flex:1" value=${form.kubeconfig} onInput=${field('kubeconfig')} placeholder="~/.kube/config" /><button class="btn sm" id="reloadKube" title="Read the kubeconfig again now" disabled=${reload.busy} onClick=${reloadKube}>↻ Reload now</button></div>
          <p class="muted" id="reloadMsg" style="font-size:12px;margin:6px 0 0" aria-live="polite">${reload.msg}</p></div>`)}
      ${row('doctor', 'Doctor checkups', 'The Doctor checks every cluster on its own this often. The buddy shows what it found and says "psst" when there\'s more than last time.', html`
        <select class="input" id="doctorEvery" style="width:auto" onChange=${field('doctorEvery')}>${opts([['off', 'Off (only when I run it)'], ['3h', 'Every 3 hours'], ['6h', 'Every 6 hours, 4 times a day (default)'], ['12h', 'Every 12 hours'], ['24h', 'Once a day']], form.doctorEvery)}</select>`)}
      ${row('updates', 'Updates', 'Asks GitHub once an hour whether a newer release is out. Only full releases, never pre-releases. Nothing is installed until you press Update now.', html`
        <div>${toggle('updateCheck', 'updateCheck', 'Tell me when a new version is out')}
          <${UpdateStatus} /></div>`)}
      ${row('mcp', 'MCP server', 'Lets AI tools on this computer (Claude Code, Cursor, …) ask what k8s-buddy knows: clusters, alerts, resources, Doctor findings, usage and quotas. Read-only, and Secret values are never included. Off unless you turn it on.', html`
        <div class="mcp-box">
          <label class="toggle" style="color:var(--text)"><input type="checkbox" role="switch" id="mcpOn" checked=${form.mcpOn} onChange=${(e) => set((f) => ({ mcpOn: e.target.checked, mcpKey: e.target.checked && !f.mcpKey ? newMCPKey() : f.mcpKey }))} /> Run a local MCP server</label>
          <div class="mcp-fields">
            <label class="toggle" style="color:var(--text)">Port <input class="input" type="number" id="mcpPort" min="1024" max="65535" value=${form.mcpPort} onInput=${field('mcpPort')} style="width:100px" /></label>
            <label class="toggle mcp-key" style="color:var(--text)">Key <input class="input" type=${showKey ? 'text' : 'password'} id="mcpKey" value=${form.mcpKey} onInput=${field('mcpKey')} placeholder="at least 16 characters" spellcheck=${false} autocomplete="off" /></label>
            <button class="btn sm" id="mcpShow" type="button" onClick=${() => setShowKey(!showKey)}>${showKey ? 'Hide' : 'Show'}</button><button class="btn sm" id="mcpNew" type="button" onClick=${() => { set({ mcpKey: newMCPKey() }); setShowKey(true); }}>Regenerate</button><button class="btn sm" id="mcpCopy" type="button" onClick=${() => copyCmd(form.mcpKey)}>Copy key</button>
          </div>
          <${MCPStatus} tick=${mcpTick} keyNow=${() => live.current.form.mcpKey.trim()} />
          <p class="muted" style="font-size:12px;margin:0">Only this computer can reach it (127.0.0.1), and every request must send the key as <code>${'Authorization: Bearer <key>'}</code> (any word works in place of Bearer). Anyone with the key can read everything k8s-buddy shows you, so treat it like a password.</p>
        </div>`)}
      ${row('mcp', 'Paired apps', 'Apps on this computer that asked to pair with k8s-buddy and you approved. Each has its own read-only MCP key, which a new key above doesn\'t affect; the fingerprint is a short hash of it, never the key. Unpair takes back that app\'s key only.', html`
        <${PairedApps} initial=${s.mcp?.pairs || []} />`)}
      ${row('alerts', 'Nudge me for', `The buddy bounces and the ${/Windows/.test(navigator.userAgent) ? "count in the tray icon's tooltip" : 'menu bar count'} goes up at this level and above.`, html`
        <div class="seg" id="nudge" style="width:max-content">${['info', 'notice', 'warning', 'critical'].map((l) => html`<button data-v=${l} class=${l === form.nudgeLevel ? 'on' : ''} onClick=${() => set({ nudgeLevel: l })}>${l[0].toUpperCase() + l.slice(1)}+</button>`)}</div>`)}
      ${row('appearance', 'Display size', 'Makes the overview, its drawers and the alert panel smaller or larger. The floating buddy keeps its own size (Alerts & buddy).', html`
        <select class="input" id="displaySize" style="width:auto" onChange=${field('displaySize')}>${opts(DISPLAY_SIZES.map((p) => [p, `${p}%${p === 100 ? ' (default)' : ''}`]), form.displaySize)}</select>`)}
      ${row('alerts', 'Buddy', 'The floating character on your screen.', html`
        <div>${toggle('showCharacter', 'showCharacter', 'Show the buddy')}<br />
          <label class="toggle" style="color:var(--text);margin-top:6px"><input type="checkbox" role="switch" id="showBubble" checked=${form.showBubble} onChange=${field('showBubble')} /> Show a speech bubble when nudging</label><br />
          <label class="toggle" style="color:var(--text);margin-top:6px">Size <select class="input" id="buddySize" style="width:auto" onChange=${field('buddySize')}>${opts([['large', 'Large (default)'], ['medium', 'Medium'], ['small', 'Small']], form.buddySize)}</select></label></div>`)}
      ${/Mac/.test(navigator.userAgent) && row('alerts', 'Dock and Cmd-Tab', 'Where k8s-buddy shows besides the menu bar. In the Dock, you can Cmd-Tab back to the overview after switching away.', html`
        <select class="input" id="appSwitcher" style="width:auto" onChange=${field('appSwitcher')}>${opts([['menubar', 'Menu bar only (default)'], ['open', 'Dock and Cmd-Tab while the overview is open'], ['always', 'Always in the Dock and Cmd-Tab']], form.appSwitcher)}</select>`)}
      ${row('alerts', 'Snooze & history', 'How long "Snooze" hides an alert, and how many alerts to remember.', html`
        <div style="display:flex;gap:16px;flex-wrap:wrap;align-items:center">
          <label class="toggle" style="color:var(--text)">Snooze for <input class="input" type="number" id="snoozeHours" min="1" max="168" value=${form.snoozeHours} onInput=${field('snoozeHours')} style="width:80px" /> hours</label>
          <label class="toggle" style="color:var(--text)">Keep <input class="input" type="number" id="historySize" min="50" max="20000" value=${form.historySize} onInput=${field('historySize')} style="width:100px" /> alerts</label></div>`)}
      ${row('usage', 'Usage history', 'Records node and pod CPU and memory once a minute in a local database on this computer, for graphs and cost optimization. Nothing is sent anywhere.', html`
        <div style="display:flex;gap:16px;flex-wrap:wrap;align-items:center">
          ${toggle('usageHistory', 'usageHistory', 'Record usage history')}
          <label class="toggle" style="color:var(--text)">Keep <select class="input" id="usageRetentionDays" style="width:auto" onChange=${field('usageRetentionDays')}>${opts([1, 3, 7, 14, 30, 60, 90, 180, 365].map((d) => [d, `${d} day${d === 1 ? '' : 's'}${d === 14 ? ' (default)' : ''}`]), form.usageRetentionDays)}</select></label>
          <span class="muted" id="usageStats" style="font-size:12px">${usageStats}</span></div>`)}
      ${row('logs', 'Log collection', "Follows the logs of every pod in the namespaces you pick and keeps them on this computer, so you can read and search past logs (Collected logs, and the MCP server when it's on). Logs often hold secrets: they stay in a file only your user can read and are never sent anywhere. Off unless you turn it on.", html`
        <div class="mcp-box">
          <div style="display:flex;gap:16px;flex-wrap:wrap;align-items:center">
            ${toggle('logOn', 'logOn', 'Collect logs')}
            <label class="toggle" style="color:var(--text)">Keep <select class="input" id="logDays" style="width:auto" onChange=${field('logDays')}>${opts([1, 3, 7, 14, 30, 60, 90].map((d) => [d, `${d} day${d === 1 ? '' : 's'}${d === 7 ? ' (default)' : ''}`]), form.logDays)}</select></label>
            <span class="muted" id="logStats" style="font-size:12px">${logStats}</span>
            <button class="btn sm danger" id="logPrune" type="button" disabled=${pruning} onClick=${prune}>Delete collected logs</button></div>
          <${LogNamespaces} watched=${ov.clusters.filter((c) => !s.excludedContexts.includes(c.name))} logNs=${form.logNs} setLogNs=${(fn) => set((f) => ({ logNs: fn(f.logNs) }))} />
          <p class="muted" style="font-size:12px;margin:0">Older logs are deleted on their own. Each container is followed with one log stream, like <code>kubectl logs -f</code>.</p>
        </div>`)}
      ${row('beta', 'Beta features', 'Early features you can try. They work, but may change or move.', html`
        <div><label class="toggle" style="color:var(--text)"><input type="checkbox" role="switch" data-beta="cost" checked=${form.beta.has('cost')} onChange=${(e) => set((f) => { const b = new Set(f.beta); e.target.checked ? b.add('cost') : b.delete('cost'); return { beta: b }; })} /> <b>Cost</b> <span class="beta-badge">beta</span></label>
          <div class="muted" style="font-size:12px;margin:2px 0 0 37px">Simulates removing worker nodes from clusters you pick by tag, moving their replicas onto other nodes within requests, limits, taints and disk-attach limits. Read-only: it never changes a cluster.</div></div>`)}
      ${row('clusters', 'Ignored namespaces', html`One per line. Globs work, e.g. <code>preview-*</code>.`, html`
        <textarea class="input" id="ignoredNamespaces" placeholder="kube-system" value=${form.ignoredNamespaces} onInput=${field('ignoredNamespaces')}></textarea>`)}
      ${row('alerts', 'Muted alerts', 'Alerts you muted, for some days or for good.', html`
        <div id="muted">${form.muted.length ? form.muted.map((k) => html`<div key=${k} style="display:flex;gap:8px;align-items:center;margin-bottom:6px"><div style="flex:1;min-width:0;overflow-wrap:anywhere"><code>${k}</code>${s.mutedNotes?.[k] && html`<div class="muted" style="font-size:12px"><i>${s.mutedNotes[k]}</i></div>`}</div><span class="muted" style="white-space:nowrap;font-size:12px">${s.mutedUntil?.[k] ? `until ${untilText(s.mutedUntil[k])}` : 'for good'}</span><button class="btn sm" data-unmute=${k} onClick=${() => set((f) => ({ muted: f.muted.filter((x) => x !== k) }))}>Unmute</button></div>`) : html`<span class="muted">None</span>`}</div>`)}
    </div>
    <div class="save-bar"><span class="muted" id="dirty">${dirty ? 'Unsaved changes' : ''}</span><button class="btn primary" id="save" disabled=${dead} onClick=${() => save()}>Save changes</button></div>`;
}

// PairedApps is Settings → MCP: each app paired with k8s-buddy (it has its own MCP key),
// with a short fingerprint of that key, and Unpair, which takes back that app's key only.
const keyFingerprint = (hash) => `${hash.slice(0, 4)} ${hash.slice(4, 8)}`;
function PairedApps({ initial }) {
  const [pairs, setPairs] = useState(initial);
  if (!pairs.length) return html`<div class="muted" id="mcpPairs">No paired apps. An app pairs by asking k8s-buddy while the MCP server is on; you approve it here.</div>`;
  const unpair = async (p) => {
    const k = await askDialog({ title: `Unpair ${p.app}?`, text: `${p.app} loses its key and can't read your clusters through MCP any more. It can ask to pair again.`,
      buttons: [{ key: 'cancel', label: 'Cancel' }, { key: 'unpair', label: 'Unpair', kind: 'danger' }] });
    if (k !== 'unpair') return;
    try {
      await api(`/api/mcp/pairs/${encodeURIComponent(p.id)}`, { method: 'DELETE' });
      setPairs((all) => all.filter((x) => x.id !== p.id));
      toast(`Unpaired ${p.app}`);
    } catch (e) { toast(e.message.replace(/^\d+ /, '')); }
  };
  const when = (t) => new Date(t).toLocaleString([], { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
  const used = (t) => (t && !t.startsWith('0001') ? html`<span title=${when(t)}>${ago(t)} ago</span>` : html`<span class="muted">not yet</span>`);
  return html`<div class="card q-table" id="mcpPairs"><table>
    <thead><tr><th>App</th><th>Paired on</th><th>Last used</th><th>Key fingerprint</th><th></th></tr></thead>
    <tbody>${pairs.map((p) => html`<tr key=${p.id}>
      <td><b>${p.app}</b></td><td>${when(p.pairedAt)}</td><td>${used(p.lastUsed)}</td>
      <td><code title="The first characters of the key's SHA-256: the app can show the same to tell its key apart">${keyFingerprint(p.keyHash)}</code></td>
      <td style="text-align:right"><button class="btn sm danger" type="button" data-unpair=${p.id} onClick=${() => unpair(p)}>Unpair</button></td>
    </tr>`)}</tbody></table></div>`;
}

// LogNamespaces: per watched cluster, the chosen namespaces as chips; open a cluster to tick
// namespaces from the ones that have pods (from k8s-buddy's pod cache).
function LogNamespaces({ watched, logNs, setLogNs }) {
  const [open, setOpen] = useState(watched.length === 1 ? watched[0].name : null);
  const [filter, setFilter] = useState('');
  const [cache, setCache] = useState({});
  useEffect(() => {
    const c = open;
    if (!c || c in cache) return;
    setCache((m) => ({ ...m, [c]: null })); // loading
    api('/api/collected-logs/namespaces?cluster=' + encodeURIComponent(c))
      .then((r) => ({ list: r.namespaces }), (e) => ({ error: `Can't list namespaces: ${e.message.replace(/^\d+ /, '')}`, list: [] }))
      .then((got) => setCache((m) => ({ ...m, [c]: got })));
  }, [open]);
  if (!watched.length) return html`<div class="lc-list" id="logNs"><span class="muted">No clusters watched.</span></div>`;
  const pick = (c, name, on) => setLogNs((all) => {
    const list = (all[c] || []).filter((n) => n !== name);
    if (on) list.push(name);
    return { ...all, [c]: list.sort() };
  });
  const nsList = (c) => {
    const chosen = logNs[c] || [];
    const got = cache[c];
    if (!got) return html`<div class="muted lc-note">Loading namespaces…</div>`;
    if (got.error) return html`<div class="muted lc-note">${got.error}</div>`;
    // Chosen namespaces without pods right now stay listed, so they can be unticked.
    const all = [...got.list, ...chosen.filter((n) => !got.list.some((x) => x.name === n)).map((name) => ({ name, pods: 0, system: false, none: true }))];
    const q = filter.toLowerCase();
    const shown = all.filter((x) => !q || x.name.includes(q));
    const full = chosen.length >= MAX_LOG_NS;
    return html`${full && html`<div class="muted lc-note">${MAX_LOG_NS} namespaces is the most per cluster.</div>`}
      ${shown.length ? shown.map((x) => {
        const on = chosen.includes(x.name);
        return html`<label key=${x.name} class=${`lc-opt ${x.system ? 'sys' : ''}`}><input type="checkbox" data-ns=${x.name} checked=${on} disabled=${!on && full} onChange=${(e) => pick(c, x.name, e.target.checked)} />
          <span class="n">${x.name}</span>${x.system && html`<span class="lc-tag">system</span>`}<span class="muted">${x.none ? 'no pods now' : `${x.pods} pod${x.pods === 1 ? '' : 's'}`}</span></label>`;
      }) : html`<div class="muted lc-note">${all.length ? 'No namespace matches.' : 'No pods in this cluster.'}</div>`}`;
  };
  return html`<div class="lc-list" id="logNs">${watched.map((c) => {
    const chosen = logNs[c.name] || [];
    const isOpen = open === c.name;
    return html`<div key=${c.name} class=${`lc-row ${isOpen ? 'open' : ''}`}>
      <button class="lc-head" type="button" data-lc=${c.name} aria-expanded=${String(isOpen)} onClick=${() => { setOpen(isOpen ? null : c.name); setFilter(''); }}><span class="lc-car">${isOpen ? '▾' : '▸'}</span><span class=${`dot ${c.status === 'connected' ? clusterHealth(c) : c.status}`}></span><span class="n">${c.name}</span><span class=${`count ${chosen.length ? '' : 'neutral'}`}>${chosen.length}</span></button>
      <div class="lc-chips">${chosen.length ? chosen.map((n) => html`<span class="tag-chip" key=${n}>${n}<button type="button" data-rm=${c.name} data-rmns=${n} title=${`Stop collecting ${n}`} aria-label=${`Remove ${n}`} onClick=${() => pick(c.name, n, false)}>×</button></span>`) : html`<span class="muted lc-none">${isOpen ? 'Tick namespaces below' : 'none · click to pick'}</span>`}</div>
      ${isOpen && html`<div class="lc-pick"><input class="input lc-find" placeholder="Filter namespaces…" value=${filter} onInput=${(e) => setFilter(e.target.value.trim())} spellcheck=${false} autocomplete="off" /><div class="lc-ns">${nsList(c.name)}</div></div>`}
    </div>`;
  })}</div>`;
}

// Settings → MCP server: whether it's running, where, and the line that adds it to Claude Code.
function MCPStatus({ tick, keyNow }) {
  const [m, setM] = useState(null);
  useEffect(() => {
    let live = true;
    api('/api/mcp').then((x) => live && setM(x), () => {});
    return () => { live = false; };
  }, [tick]);
  let body = '';
  if (m?.error) body = html`<span style="color:var(--bad)">Not running: ${m.error}</span>`;
  else if (m && !m.running) body = m.enabled ? 'Starting…' : 'Off.';
  else if (m) {
    const cmd = `claude mcp add --transport http k8s-buddy ${m.url} --header "Authorization: Bearer <key>"`;
    body = html`<span style="color:var(--ok)">● Running</span> at <code>${m.url}</code><div class="mcp-cmd"><code>${cmd}</code><button class="btn sm" id="mcpCmdCopy" type="button" onClick=${() => copyCmd(cmd.replace('<key>', keyNow()))}>Copy with key</button></div>`;
  }
  return html`<div id="mcpStatus" class="muted" style="font-size:12px" aria-live="polite">${body}</div>`;
}

// Settings → Updates: this version, what GitHub said last, and the button that installs it.
function UpdateStatus() {
  const { u, start, check, busy, step, failed } = useUpdate();
  if (!u) return html`<div id="updStatus" class="muted" style="font-size:12px;margin-top:6px" aria-live="polite"></div>`;
  const checked = u.checkedAt ? ` · checked ${ago(u.checkedAt)} ago` : '';
  let line;
  if (!u.release) line = `You're running ${u.current}, a build that isn't a release, so it doesn't check.`;
  else if (busy) line = html`<b style="color:var(--text)">Updating to ${u.latest}</b> · ${step}`;
  else if (u.checking) line = `You're on ${u.current} · checking…`;
  else if (u.available) line = html`<b style="color:var(--text)">${u.latest} is out</b> · you're on ${u.current}${checked}`;
  else if (u.error) line = `You're on ${u.current} · last check failed: ${u.error}${checked}`;
  else if (u.latest) line = `You're on ${u.current}, the latest${checked}`;
  else line = `You're on ${u.current}${u.enabled ? ' · not checked yet' : ''}`;
  if (u.updatedFrom && !busy) line = html`${line} · updated from ${u.updatedFrom}`;
  const open = (what) => api(`/api/update/open?what=${what}`, { method: 'POST' }).catch((e) => toast(e.message));
  const btns = busy ? [] : [
    u.available && u.canInstall && html`<button class="btn sm primary" data-upd="install" title=${UPDATE_TIP} onClick=${start}>${failed ? 'Try again' : 'Update now'}</button>`,
    u.available && u.download && html`<button class=${`btn sm ${u.canInstall ? '' : 'primary'}`} data-upd="download" onClick=${() => open('download')}>Download</button>`,
    u.available && html`<button class="btn sm" data-upd="notes" onClick=${() => open('notes')}>What's new</button>`,
    u.release && html`<button class="btn sm" data-upd="check" disabled=${u.checking} onClick=${check}>Check now</button>`,
  ].filter(Boolean);
  return html`<div id="updStatus" class="muted" style="font-size:12px;margin-top:6px" aria-live="polite"><div>${line}</div>
    ${!busy && failed && html`<div data-upd="error" style="color:var(--bad);margin-top:4px">The update wasn't installed: ${failed}.</div>`}
    ${!busy && u.available && !u.canInstall && u.whyNot && html`<div data-upd="why" style="margin-top:4px">Install this one yourself: ${u.whyNot}.</div>`}
    ${btns.length > 0 && html`<div style="display:flex;gap:8px;margin-top:6px">${btns}</div>`}</div>`;
}

// After an update k8s-buddy starts by itself and opens this page: say how it went.
async function sayUpdated() {
  const u = await api('/api/update').catch(() => null);
  if (!u?.finishedAt || Date.now() - new Date(u.finishedAt) > 5 * 60000) return;
  try { // once, not each time the overview opens
    if (sessionStorage.getItem('buddy.updateSaid') === u.finishedAt) return;
    sessionStorage.setItem('buddy.updateSaid', u.finishedAt);
  } catch { /* no storage */ }
  if (u.updatedFrom) toast(`Updated to ${u.current}`);
  else if (u.install.error) askDialog({ title: "The update wasn't installed", text: `You're still on ${u.current}: ${u.install.error}. Settings → Updates lets you try again.`, buttons: [{ key: 'ok', label: 'OK', kind: 'primary' }] });
}

// ---------- live updates ----------
// ---------- Azure sign-in ----------
const main = document.querySelector('main');
const azureBanner = document.getElementById('azureBanner');
let azurePoll;

async function refreshAzure() {
  const az = await api('/api/azure').catch(() => null);
  if (!az) return;
  clearTimeout(azurePoll);
  if (az.login.running) azurePoll = setTimeout(refreshAzure, 2000);
  azureBanner.hidden = !az.needed && !az.login.running && !az.login.error;
  if (azureBanner.hidden) return;
  const failed = !az.needed && !az.login.running;
  mount(azureBanner, failed
    ? html`<span class="banner-ico">⚠️</span><div><b>Azure sign-in didn't finish</b><small>${az.login.error}</small></div>
      <button class="btn primary" data-azure-login onClick=${startAzureLogin}>Try again</button>`
    : html`<span class="banner-ico">🔑</span>
      <div><b>Azure sign-in expired · ${plural(az.clusters.length, 'cluster')} waiting</b>
        <small>${az.login.running ? 'Finish signing in in the browser window that just opened. Clusters reconnect as soon as you are done.'
          : az.reason || 'kubelogin uses your Azure CLI session, which needs a fresh sign-in.'}
          ${az.login.error && html`<br /><span style="color:var(--bad)">Last attempt: ${az.login.error}</span>`}</small></div>
      <button class="btn primary" data-azure-login disabled=${!!az.login.running} onClick=${startAzureLogin}>${az.login.running ? html`<span class="spinner"></span>Waiting for browser…` : 'Sign in to Azure'}</button>`);
}

async function startAzureLogin() {
  await post('/api/azure/login');
  toast('Opening Azure sign-in in your browser…');
  refreshAzure();
}

async function refreshBadges() {
  const sum = await api('/api/summary');
  document.getElementById('navAlerts').textContent = sum.pending ? String(sum.pending) : '';
  showVersion(document.getElementById('brandVer'), sum.version);
  document.getElementById('brandSub').textContent = sum.pending ? `${plural(sum.pending, 'thing')} to look at` : 'all quiet';
  if (sum.doctor?.ran) document.getElementById('navDoctor').textContent = sum.doctor.findings ? String(sum.doctor.findings) : '';
}
const onChange = debounce(() => {
  refreshBadges();
  refreshAzure();
  if ((current === 'alerts' || current === 'history') && drawer.hidden) render();
}, 600);
stream({ summary: (sum) => { onChange(); showPairRequest(sum.pairRequest); } });

// A pending pairing request is listed with the other notifications ("Needs a look", Alerts) and
// counted with them; the summary says when one arrives or ends.
function showPairRequest(kr) {
  if ((kr?.id || null) === (pairing.request?.id || null)) return;
  pairing.request = kr || null;
  if (current === 'overview') overview();
  else if (current === 'alerts') alertsView('active');
  else if (current === 'history') alertsView('all');
}

setInterval(() => {
  if (document.hidden) return;
  // The resource list keeps updating under an open drawer, so the row you opened and the drawer
  // never disagree. An open drawer keeps its live tab current; the overview waits until it closes.
  if (current === 'resources') resources.refresh?.();
  if (!drawer.hidden) return void drawerRefresh?.({ auto: true });
  if (current === 'overview') overview();
}, 8000);

// Display size first, so the first screen draws at the chosen size.
applyDisplaySize((await api('/api/settings').catch(() => ({}))).displaySize);
refreshBadges();
refreshAzure();
mountForwardsDock();
render();
sayUpdated();

// Dev mode (K8S_BUDDY_WEB_DIR set): reload the page when a web file changes. Release builds answer 404
// here, so this stops after one request.
(async () => {
  let v;
  try { v = await api('/api/dev/version'); } catch { return; }
  setInterval(async () => { try { if ((await api('/api/dev/version')) !== v) location.reload(); } catch { /* app restarting */ } }, 1000);
})();
