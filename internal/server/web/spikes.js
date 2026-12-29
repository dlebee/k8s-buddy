// Spikes: workloads and nodes whose CPU or memory went above a share of what they're allowed (a
// pod's limit, a node's allocatable). The shares are the viewer's to pick.
// Only for looking: it never changes a recommendation.
import { api, ago } from '/static/common.js';
import { inScope } from '/static/scope.js';
import { HistoryChart } from '/static/charts.js';
import { html, mountScreen, Fragment, useState, useRef, useEffect } from '/static/ui.js';
import { Head, ScopeChip, Pickers } from '/static/components.js';

const fmtCPU = (m) => (m < 0 ? '–' : m >= 1000 ? `${+(m / 1000).toFixed(2)} cores` : `${Math.round(m)}m`);
const fmtMem = (b) => { if (b < 0) return '–'; const u = ['B', 'Ki', 'Mi', 'Gi', 'Ti']; let i = 0; while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; } return `${b >= 100 || i === 0 ? Math.round(b) : b.toFixed(1)}${u[i]}`; };
const fmt = (x, v) => (x.resource === 'cpu' ? fmtCPU(v) : fmtMem(v));
const load = (k, d) => { try { return JSON.parse(localStorage.getItem(k)) ?? d; } catch { return d; } };
const store = (k, v) => { try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* ignore */ } };
const when = (s) => new Date(s * 1000).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
const mins = (m) => (m < 60 ? `${m} min` : `${+(m / 60).toFixed(m >= 600 ? 0 : 1)} h`);

const DEF = { nodeCpu: 75, nodeMem: 75, podCpu: 75, podMem: 75 };
const LABEL = { nodeCpu: 'Node CPU', nodeMem: 'Node memory', podCpu: 'Pod CPU', podMem: 'Pod memory' };
const TITLE = 'Usage spikes';
const SUB = 'Where CPU or memory went above a share of what it\'s allowed: a pod\'s limit, a node\'s allocatable. Pick the shares below. For looking: Quotas recommendations don\'t use it.';
const rowId = (x) => `${x.cluster}/${x.kind}/${x.namespace}/${x.name}/${x.resource}`;
const windowText = (d) => (d === 1 ? '24 hours' : `${d} days`);
const fetchSpikes = (clusters, days, limits) => api('/api/spikes?' + new URLSearchParams({ cluster: clusters.join(','), days, ...limits }));

// Each call of spikesView (a visit, a scope change) starts the screen afresh; an older call still
// waiting for its data drops it.
let viewGen = 0;

export async function spikesView(view, { current, monitored, openWorkload }) {
  const gen = ++viewGen;
  const days = load('buddy.spikes.days', 7);
  const limits = { ...DEF, ...load('buddy.spikes.limits', {}) };
  mountScreen(view, html`<${Head} title=${TITLE} sub=${SUB} /><div class="card empty">Reading usage history…</div>`);
  const clusters = monitored.filter((n) => inScope('clusters', n));
  const r = await fetchSpikes(clusters, days, limits);
  if (current() !== 'spikes' || gen !== viewGen) return;
  mountScreen(view, html`<${Spikes} key=${gen} first=${r} days=${days} limits=${limits} clusters=${clusters} monitored=${monitored} current=${current} openWorkload=${openWorkload} />`);
}

function Seg({ id, cur, opts, onPick }) {
  return html`<div class="seg" data-seg=${id}>${opts.map(([k, l, n]) => html`<button key=${k} class=${cur === k ? 'on' : ''} data-v=${k} onClick=${() => onPick(k)}>${l}${n === undefined ? '' : html` <small>${n}</small>`}</button>`)}</div>`;
}

function Spikes({ first, days: firstDays, limits: firstLimits, clusters, monitored, current, openWorkload }) {
  const [r, setR] = useState(first);
  const [failed, setFailed] = useState('');
  const [daysWin, setDays] = useState(firstDays);
  const [limits, setLimits] = useState(firstLimits);
  // drag: a slider's value while it moves, shown next to it until the list for it has loaded.
  const [drag, setDrag] = useState({});
  const [res, setRes] = useState(() => load('buddy.spikes.res', 'all'));
  const [what, setWhat] = useState(() => load('buddy.spikes.what', 'all'));
  const [system, setSystem] = useState(() => load('buddy.quotas.system', false));
  const [q, setQ] = useState('');
  const [open, setOpen] = useState(null);
  const seq = useRef(0);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);

  // reload fetches the list for new days or shares. Only the latest answer is shown, and none once
  // the user has left the screen.
  const reload = async (d, lim) => {
    const me = ++seq.current;
    setOpen(null);
    let next;
    try { next = await fetchSpikes(clusters, d, lim); } catch (e) {
      if (alive.current && me === seq.current) setFailed(e.message.replace(/^\d+ /, ''));
      return;
    }
    if (!alive.current || me !== seq.current || current() !== 'spikes') return;
    setR(next); setFailed(''); setDrag({});
  };
  const pickDays = (v) => { const d = +v; setDays(d); store('buddy.spikes.days', d); reload(d, limits); };
  const commitLimit = (k, raw) => {
    const v = Math.min(100, Math.max(1, Math.round(+raw || DEF[k])));
    const lim = { ...limits, [k]: v };
    setLimits(lim); store('buddy.spikes.limits', lim);
    reload(daysWin, lim);
  };
  const resetLimits = () => { const lim = { ...DEF }; setLimits(lim); store('buddy.spikes.limits', lim); setDrag({}); reload(daysWin, lim); };

  const pickRes = (v) => { setRes(v); store('buddy.spikes.res', v); };
  const pickWhat = (v) => { setWhat(v); store('buddy.spikes.what', v); };
  const clearOwn = () => { pickRes('all'); pickWhat('all'); setQ(''); };
  const shell = (body, nsNames) => html`
    <${Head} title=${TITLE} sub=${SUB}><${Pickers} clusters=${monitored} namespaces=${nsNames} filtered=${res !== 'all' || what !== 'all' || !!q} onClear=${clearOwn} /><//>
    <${ScopeChip} total=${monitored.length} />${body}`;
  if (!r.available) {
    return shell(html`<div class="card empty"><span class="big">📈</span>Usage history is off, so there are no spikes to show.<br /><a class="btn sm" style="margin-top:10px" href="#settings">Open Settings</a></div>`, []);
  }
  const nsNames = [...new Set(r.rows.map((x) => x.namespace).filter(Boolean))].sort();
  const base = r.rows.filter((x) => (x.kind === 'Node' || inScope('namespaces', x.namespace)) && (system || !x.system));
  const needle = q.toLowerCase().trim();
  const shown = base.filter((x) => (res === 'all' || x.resource === res)
    && (what === 'all' || (what === 'nodes') === (x.kind === 'Node'))
    && (!needle || `${x.cluster} ${x.namespace} ${x.kind} ${x.name}`.toLowerCase().includes(needle)));
  const count = (f) => base.filter(f).length;
  // The number follows the slider as it moves; the list reloads when it's let go.
  const pctBox = (k) => {
    const v = drag[k] ?? r.limits[k] ?? limits[k];
    return html`<label class="s-slide"><span>${LABEL[k].split(' ')[1]}</span><input type="range" min="5" max="100" step="5" data-lim=${k} value=${v} aria-label=${`${LABEL[k]} spike line, percent`}
      onInput=${(e) => setDrag({ ...drag, [k]: +e.target.value })} onChange=${(e) => commitLimit(k, e.target.value)} /><output>${v}%</output></label>`;
  };
  const dayOpts = [[1, 'Last 24 h'], [7, 'Last 7 days'], [r.retentionDays, `All (${r.retentionDays} d)`]].filter(([d], i) => i === 0 || d <= r.retentionDays && (i < 2 || d > 7));
  const body = html`
    <div class="q-tools">
      <${Seg} id="days" cur=${daysWin} opts=${dayOpts} onPick=${pickDays} />
      <${Seg} id="res" cur=${res} opts=${[['all', 'All', base.length], ['cpu', 'CPU', count((x) => x.resource === 'cpu')], ['memory', 'Memory', count((x) => x.resource === 'memory')]]}
        onPick=${pickRes} />
      <${Seg} id="what" cur=${what} opts=${[['all', 'All'], ['workloads', 'Workloads', count((x) => x.kind !== 'Node')], ['nodes', 'Nodes', count((x) => x.kind === 'Node')]]}
        onPick=${pickWhat} />
      <label class="toggle"><input type="checkbox" role="switch" id="sSys" checked=${system} onChange=${(e) => { setSystem(e.target.checked); store('buddy.quotas.system', e.target.checked); }} /> Include system namespaces</label>
      <span class="spacer"></span>
      <input class="input" id="sFind" placeholder="Filter…" value=${q} spellcheck=${false} onInput=${(e) => setQ(e.target.value)} />
    </div>
    <div class="s-limits">Counts as a spike above
      <span class="s-group"><b>Nodes</b> ${pctBox('nodeCpu')}${pctBox('nodeMem')} <span>of allocatable</span></span>
      <span class="s-group"><b>Pods</b> ${pctBox('podCpu')}${pctBox('podMem')} <span>of their limit</span></span>
      ${Object.keys(DEF).some((k) => limits[k] !== DEF[k]) ? html`<button class="btn sm" id="sReset" onClick=${resetLimits}>Defaults (75%)</button>` : null}
      ${r.noLimitCpu || r.noLimitMem ? html`<span class="muted small">Pods without a limit can't be judged: ${r.noLimitCpu} without a CPU limit, ${r.noLimitMem} without a memory limit.</span>` : null}
    </div>
    ${failed ? html`<div class="card empty" style="color:var(--bad)">${failed}</div>`
      : shown.length ? html`<div class="card q-table"><table><thead><tr><th>Workload or node</th><th>Resource</th><th>Usual → peak</th><th>Peak vs limit</th><th>Spikes</th><th>Last spike</th></tr></thead><tbody>
      ${shown.map((x, i) => html`<${Row} key=${rowId(x)} x=${x} i=${i} open=${open === rowId(x)} daysWin=${daysWin} limits=${limits}
        onToggle=${() => setOpen(open === rowId(x) ? null : rowId(x))} openWorkload=${openWorkload} />`)}
      </tbody></table></div>`
      : html`<div class="card empty">${base.length ? 'Nothing matches this filter.' : `Nothing went above these shares in the last ${windowText(daysWin)} in this selection.`}</div>`}`;
  return shell(body, nsNames);
}

function Row({ x, i, open, daysWin, limits, onToggle, openWorkload }) {
  const pct = x.limit > 0 ? Math.round(100 * x.peak / x.limit) : -1;
  const node = x.kind === 'Node';
  const line = node ? limits[x.resource === 'cpu' ? 'nodeCpu' : 'nodeMem'] : limits[x.resource === 'cpu' ? 'podCpu' : 'podMem'];
  // A workload's spike is one pod against its own limit: chart that pod, so the line matches.
  const chart = html`<${HistoryChart} cluster=${x.cluster} kind=${x.peakPod ? 'pod' : x.historyKind} namespace=${x.namespace || ''} name=${x.peakPod || x.historyName}
    hours=${daysWin * 24} allocatable=${node} overPct=${node ? { cpu: limits.nodeCpu, mem: limits.nodeMem } : { cpu: limits.podCpu, mem: limits.podMem }}
    focus=${{ from: x.peakAt - 3 * 3600, to: Math.min(Date.now() / 1000, x.peakAt + 3 * 3600) }} />`;
  return html`<${Fragment}>
    <tr data-row=${i} class=${open ? 'on' : ''} onClick=${onToggle}>
      <td><b>${x.name}</b><div class="muted small">${x.kind}${x.namespace ? ` · ${x.namespace}` : ''} · ${x.cluster}</div></td>
      <td>${x.resource === 'cpu' ? 'CPU' : 'Memory'}</td>
      <td>${fmt(x, x.usual)} → <b>${fmt(x, x.peak)}</b><div class="muted small">${x.usual > 0 ? `${+(x.peak / x.usual).toFixed(x.peak / x.usual >= 10 ? 0 : 1)}× usual` : 'from idle'}</div></td>
      <td>${pct < 0 ? html`<span class="muted">no limit</span>` : html`<span class=${pct >= 100 ? 'q-tag q-bad' : 'q-tag q-notice'}>${pct}%</span>`}<div class="muted small">${x.limit > 0 ? `of ${fmt(x, x.limit)}${node ? ' allocatable' : ' limit'}` : ''}</div></td>
      <td>${x.spikes}<div class="muted small">${mins(x.minutes)} in all${x.pods > 1 ? ` · ${x.pods} pods` : ''}</div></td>
      <td>${ago(new Date(x.lastAt * 1000))} ago<div class="muted small">${when(x.lastAt)}</div></td>
    </tr>
    ${open ? html`<tr class="q-open"><td colspan="6"><div class="q-detail">
      <p>${x.peakPod ? html`Chart of <b>${x.peakPod}</b>, the pod that went highest. ` : ''}Peak <b>${fmt(x, x.peak)}</b> on ${when(x.peakAt)}, against a usual ${fmt(x, x.usual)}. ${x.spikes} time${x.spikes === 1 ? '' : 's'} above ${line}% of its ${node ? 'allocatable' : 'limit'} in the last ${windowText(daysWin)}, ${mins(x.minutes)} in all.</p>
      <div class="q-chart">${chart}</div>
      ${!node && x.kind !== 'Pod' ? html`<button class="btn sm" data-open="" onClick=${() => openWorkload({ kind: x.kind, cluster: x.cluster, namespace: x.namespace, workload: x.name })}>Open ${x.kind} ${x.name}</button>` : null}
    </div></td></tr>` : null}
  <//>`;
}
