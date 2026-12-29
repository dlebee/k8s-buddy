// Resource Quotas Optimizer: requests and limits suggested per container from recorded usage.
// Requests follow the median (typical) use, limits the highest reading, each with headroom.
import { api } from '/static/common.js';
import { inScope } from '/static/scope.js';
import { HistoryChart } from '/static/charts.js';
import { html, mountScreen, Fragment, useState, useRef, useEffect } from '/static/ui.js';
import { Head, ScopeChip, Pickers } from '/static/components.js';

const GOOD_DAYS = 7;
const fmtCPU = (m) => (m < 0 ? '–' : m >= 1000 ? `${+(m / 1000).toFixed(2)}` : `${Math.round(m)}m`);
const fmtMem = (b) => { if (b < 0) return '–'; const u = ['B', 'Ki', 'Mi', 'Gi', 'Ti']; let i = 0; while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; } return `${b >= 100 || i === 0 ? Math.round(b) : b.toFixed(1)}${u[i]}`; };
// days: an amount of recorded time, given in days: "45 min" under an hour, "3.5 h" under a day, then days.
const days = (d) => {
  const m = Math.round(d * 1440);
  if (m < 60) return `${m} min`;
  if (d < 1) return `${+(d * 24).toFixed(d * 24 >= 10 ? 0 : 1)} h`;
  return `${d.toFixed(d >= 10 ? 0 : 1)} d`;
};
const load = (k, d) => { try { return JSON.parse(localStorage.getItem(k)) ?? d; } catch { return d; } };
const store = (k, v) => { try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* ignore */ } };

const VERDICT = {
  risk: ['At risk', 'bad', 'OOM-killed 2 or more times within 2 days'],
  missing: ['Missing', 'warn', 'No requests or limits set'],
  under: ['Under-requested', 'warn', 'Typical memory use is above the request (allowed while under the limit): first to be evicted if the node runs short'],
  over: ['Over-provisioned', 'notice', 'Requests well above what it uses'],
  ok: ['Fits', 'ok', 'Within range of its use'],
};
const TITLE = 'Resource Quotas Optimizer';
const SUB = 'Suggested requests and limits for every container, from the CPU and memory it actually used: requests from its typical (median) use, limits from its highest use, each with headroom.';
const rowId = (x) => `${x.cluster}/${x.namespace}/${x.kind}/${x.workload}/${x.container}`;
const fetchOptimizer = (clusters) => api('/api/optimizer?' + new URLSearchParams({ cluster: clusters.join(',') }));

// pair shows current → suggested, highlighting a change.
// exact: a suggested value as you'd write it in a spec (7Gi, 6400Mi, 250m, 1.75).
const exactMem = (b) => (b >= 1 << 30 && b % (1 << 30) === 0 ? `${b / (1 << 30)}Gi` : `${Math.round(b / (1 << 20))}Mi`);
function pair(cur, rec, fmt) {
  const changed = cur < 0 || Math.abs(cur - rec) / Math.max(rec, 1) > 0.25;
  const show = fmt === fmtMem ? exactMem : fmt;
  return html`<span class=${cur < 0 ? 'q-none' : ''}>${cur < 0 ? 'none' : fmt(cur)}</span> → <b class=${changed ? 'q-new' : ''}>${show(rec)}</b>`;
}

function resCell(r, fmt) {
  return html`<div class="q-res"><span class="q-k">req</span>${pair(r.request.current, r.request.recommended, fmt)}</div>
    <div class="q-res"><span class="q-k">lim</span>${pair(r.limit.current, r.limit.recommended, fmt)}</div>
    <div class="q-use muted">use ${fmt(r.median)} typical · ${fmt(r.max)} max</div>`;
}
const memTags = (x) => (x.ooms ? html`<span class="q-tag q-bad" title=${`${x.oomBurst} kills within 2 days, ${x.ooms} in the recorded period. Last ${new Date(x.lastOom * 1000).toLocaleString()}`}>OOM-killed ×${x.oomBurst} in 2 days</span>`
  : x.oomMutedAt ? html`<span class="q-tag" title="OOM kills muted as expected; kills after that still count">🔕 OOM muted</span>`
  : x.fillsLimit ? html`<span class="q-tag q-notice" title="Uses most of its memory limit without OOM kills: likely sizes itself to it (JVM, databases, caches)">fills its limit</span>` : null);

// CopyButton copies a command and says so for a moment.
function CopyButton({ text }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => { if (!copied) return; const h = setTimeout(() => setCopied(false), 1200); return () => clearTimeout(h); }, [copied]);
  return html`<button class="btn sm" data-copy=${text} onClick=${(e) => { e.stopPropagation(); navigator.clipboard?.writeText(text); setCopied(true); }}>${copied ? 'Copied' : 'Copy'}</button>`;
}

// OOM kills known to be expected can be muted per workload: it stops counting as at risk, and only
// kills after the mute count (2 within 2 days bring it back). onMute sends the change and reloads
// the list; a failure shows on the button, which can then be clicked again.
function OomMute({ r, onMute }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const click = async (e, mute) => {
    e.stopPropagation();
    setBusy(true); setErr('');
    try { await onMute(mute); setBusy(false); } catch (ex) { setErr(ex.message.replace(/^\d+ /, '')); setBusy(false); }
  };
  const btn = (mute, label) => html`<button class="btn sm" data-mute=${mute ? '1' : '0'} disabled=${busy} onClick=${(e) => click(e, mute)}>${err || label}</button>`;
  if (r.oomMutedAt) {
    const at = new Date(r.oomMutedAt * 1000).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
    return html`<div class="q-mute"><span>🔕 OOM kills muted as expected since ${at}. Kills after that still count: 2 within 2 days bring it back.</span>
      ${btn(false, 'Unmute OOM kills')}</div>`;
  }
  if (!r.ooms) return null;
  return html`<div class="q-mute"><span>Known and expected for this ${r.kind}? Mute its OOM kills: it stops counting as at risk until it's killed 2 or more times within 2 days again.</span>
    ${btn(true, 'Mute OOM kills')}</div>`;
}

function Detail({ r, hours, onMute, openWorkload }) {
  const copyText = r.command.split('\n').filter((l) => !l.startsWith('#')).join('\n') || r.command;
  return html`<div class="q-detail">
    <div class="q-grid">
      <div><h4>Why</h4><ul class="q-find">${r.findings.length ? r.findings.map((f, i) => html`<li key=${i} class=${`lv-${f.level}`}>${f.text}</li>`) : html`<li>Requests and limits are in line with what it uses.</li>`}</ul>
        <p class="muted small">Per replica, from ${days(r.days)} of recorded data${r.spanDays - r.days >= 1 ? ` over ${days(r.spanDays)} (gaps skipped)` : ''}. Requests: median use + 20%. Limits: highest use + 30% CPU / + 25% memory. Rounded up: CPU to 25m steps (quarter cores above 1 core), memory to a multiple of 8Mi (8Mi steps under 1Gi, 128Mi up to 8Gi, 512Mi above).${r.podLevel ? ' This pod has several containers and per-container data is still being collected, so these figures are for the whole pod.' : ''}</p>
        <table class="ptable q-nums"><thead><tr><th></th><th>Typical (median)</th><th>p95</th><th>Max</th></tr></thead><tbody>
          <tr><td>CPU</td><td>${fmtCPU(r.cpu.median)}</td><td>${fmtCPU(r.cpu.p95)}</td><td>${fmtCPU(r.cpu.max)}</td></tr>
          <tr><td>Memory</td><td>${fmtMem(r.mem.median)}</td><td>${fmtMem(r.mem.p95)}</td><td>${fmtMem(r.mem.max)}</td></tr>
        </tbody></table></div>
      <div><h4>Usage over time <span class="muted">whole workload</span></h4>
        <div class="q-chart"><${HistoryChart} cluster=${r.cluster} kind=${r.historyKind} namespace=${r.namespace} name=${r.historyName} hours=${hours} /></div></div>
    </div>
    <h4>Apply it <span class="muted">(a suggestion to run yourself; nothing runs from here)</span></h4>
    <div class="plan-cmds"><div class="cmd"><pre class="code">${r.command}</pre><${CopyButton} text=${copyText} /></div></div>
    <${OomMute} r=${r} onMute=${onMute} />
    <button class="btn sm" data-open="" onClick=${() => openWorkload(r)}>Open ${r.kind} ${r.workload}</button>
  </div>`;
}

// Each call of quotasView (a visit, a scope change) starts the screen afresh; an older call still
// waiting for its data drops it.
let viewGen = 0;

export async function quotasView(view, { current, monitored, openWorkload }) {
  const gen = ++viewGen;
  mountScreen(view, html`<${Head} title=${TITLE} sub="Suggested requests and limits for every container, from the CPU and memory it actually used." /><div class="card empty">Reading usage history…</div>`);
  const clusters = monitored.filter((n) => inScope('clusters', n));
  const r = await fetchOptimizer(clusters);
  if (current() !== 'quotas' || gen !== viewGen) return;
  mountScreen(view, html`<${Quotas} key=${gen} first=${r} clusters=${clusters} monitored=${monitored} current=${current} openWorkload=${openWorkload} />`);
}

function Quotas({ first, clusters, monitored, current, openWorkload }) {
  const [r, setR] = useState(first);
  const [filter, setFilter] = useState(() => load('buddy.quotas.filter', 'all'));
  const [system, setSystem] = useState(() => load('buddy.quotas.system', false));
  const [q, setQ] = useState('');
  const [open, setOpen] = useState(null);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);

  const clearOwn = () => { setFilter('all'); store('buddy.quotas.filter', 'all'); setQ(''); };
  const shell = (body, nsNames) => html`
    <${Head} title=${TITLE} sub=${SUB}><${Pickers} clusters=${monitored} namespaces=${nsNames} filtered=${filter !== 'all' || !!q} onClear=${clearOwn} /><//>
    <${ScopeChip} total=${monitored.length} />${body}`;
  if (!r.available) {
    return shell(html`<div class="card empty"><span class="big">📈</span>Usage history is off, so there's nothing to learn from.<br /><span class="muted">Turn on "Usage history" in Settings; suggestions appear once a few days are recorded.</span><br /><a class="btn sm" style="margin-top:10px" href="#settings">Open Settings</a></div>`, []);
  }
  const nsNames = [...new Set(r.rows.map((x) => x.namespace))].sort();
  const recorded = Math.max(r.days, (r.recordedMinutes || 0) / 1440);
  const toGo = Math.max(0, (r.minMinutes || 60) - (r.recordedMinutes || 0));
  const banner = !r.rows.length && r.collecting
    ? html`<div class="q-banner">⏳ <div><b>${recorded ? `${days(recorded)} of usage recorded so far.` : 'No usage recorded yet.'}</b> Recommendations start once a workload has 1 hour of recorded usage${toGo ? `: about ${toGo} min to go` : ', in the next few minutes'}. They get better with more data: it's best to wait for at least ${GOOD_DAYS} days before changing anything. Only the time k8s-buddy is running counts; gaps are skipped.</div></div>`
    : r.days < GOOD_DAYS
    ? html`<div class="q-banner">⏳ <div><b>Only ${days(r.days)} of usage recorded so far.</b> Suggestions get better with more data: it's best to wait until at least ${GOOD_DAYS} days are recorded before changing anything (busy days and weekly jobs need to be seen). Only the time k8s-buddy was running counts; gaps are skipped. History is kept ${r.retentionDays} days (Settings).</div></div>`
    : html`<div class="q-banner ok">✓ <div>Based on up to ${days(r.days)} of recorded usage (kept ${r.retentionDays} days). Gaps while k8s-buddy wasn't running are skipped.</div></div>`;

  const base = r.rows.filter((x) => inScope('namespaces', x.namespace) && (system || !x.system));
  const count = (v) => base.filter((x) => x.verdict === v).length;
  const needle = q.toLowerCase().trim();
  const shown = base.filter((x) => (filter === 'all' || x.verdict === filter || (filter === 'muted' && x.oomMutedAt))
    && (!needle || `${x.cluster} ${x.namespace} ${x.workload} ${x.container}`.toLowerCase().includes(needle)));
  const over = base.filter((x) => x.verdict === 'over');
  const freeCPU = over.reduce((n, x) => n + Math.max(0, x.freeCpu), 0), freeMem = over.reduce((n, x) => n + Math.max(0, x.freeMem), 0);
  const hours = Math.min(24 * r.retentionDays, 24 * 7);
  // mute sends the change, then reloads the list (unless the user left the screen meanwhile).
  const mute = (x) => async (on) => {
    await api('/api/optimizer/mute', { method: 'POST', body: JSON.stringify({ cluster: x.cluster, namespace: x.namespace, kind: x.kind, workload: x.workload, mute: on }) });
    const next = await fetchOptimizer(clusters);
    if (alive.current && current() === 'quotas') setR(next);
  };
  const chips = [['all', 'All', base.length], ...Object.entries(VERDICT).map(([k, v]) => [k, v[0], count(k)]), ['muted', '🔕 OOM muted', base.filter((x) => x.oomMutedAt).length]];
  return shell(html`
    ${banner}
    <div class="stats q-stats">
      <div class="card stat"><div class="label">Containers analysed</div><div class="value">${base.length}</div><div class="foot">${r.collecting ? `${r.collecting} workload${r.collecting === 1 ? '' : 's'} still collecting (need 1 h)` : `in ${r.clusters.length} cluster${r.clusters.length === 1 ? '' : 's'}`}</div></div>
      <div class=${`card stat ${count('risk') ? 'bad' : ''}`}><div class="label">At risk</div><div class="value">${count('risk')}</div><div class="foot">OOM-killed twice in 2 days</div></div>
      <div class=${`card stat ${count('under') ? 'warn' : ''}`}><div class="label">Under-requested</div><div class="value">${count('under')}</div><div class="foot">memory use above request, under limit</div></div>
      <div class=${`card stat ${count('missing') ? 'warn' : ''}`}><div class="label">Missing requests/limits</div><div class="value">${count('missing')}</div><div class="foot">suggested from their use</div></div>
      <div class="card stat"><div class="label">Over-provisioned</div><div class="value">${count('over')}</div><div class="foot">could free ${fmtCPU(freeCPU)} CPU · ${fmtMem(freeMem)} requested</div></div>
    </div>
    <div class="q-tools">
      <div class="seg">${chips.map(([k, label, n]) => html`<button key=${k} class=${filter === k ? 'on' : ''} data-f=${k} onClick=${() => { setFilter(k); store('buddy.quotas.filter', k); }}>${label} <small>${n}</small></button>`)}</div>
      <label class="toggle"><input type="checkbox" role="switch" id="qSys" checked=${system} onChange=${(e) => { setSystem(e.target.checked); store('buddy.quotas.system', e.target.checked); }} /> Include system namespaces</label>
      <span class="spacer"></span>
      <input class="input" id="qFind" placeholder="Filter workloads…" value=${q} spellcheck=${false} onInput=${(e) => setQ(e.target.value)} />
    </div>
    ${shown.length ? html`<div class="card q-table"><table><thead><tr><th>Workload</th><th>Verdict</th><th>Container</th><th>Data</th><th>CPU <span class="muted">now → suggested</span></th><th>Memory <span class="muted">now → suggested</span></th></tr></thead><tbody>
      ${shown.map((x, i) => {
        const v = VERDICT[x.verdict], id = rowId(x), isOpen = open === id;
        return html`<${Fragment} key=${id}>
        <tr data-row=${i} class=${isOpen ? 'on' : ''} onClick=${() => setOpen(isOpen ? null : id)}>
          <td><b>${x.workload}</b><div class="muted small">${x.kind} · ${x.namespace} · ${x.cluster}${x.helm ? ' · Helm' : ''}</div></td>
          <td><span class=${`q-verdict q-${v[1]}`} title=${v[2]}>${v[0]}</span></td>
          <td class="mono small">${x.container}<div class="muted">×${x.replicas} replica${x.replicas === 1 ? '' : 's'}</div></td>
          <td><span class=${`conf conf-${x.confidence}`} title=${`${x.confidence} confidence`}>${days(x.days)}</span>${x.days < GOOD_DAYS ? html`<div class="muted small">wait for 7 d</div>` : null}</td>
          <td>${resCell(x.cpu, fmtCPU)}</td>
          <td>${resCell(x.mem, fmtMem)}${memTags(x)}</td>
        </tr>${isOpen ? html`<tr class="q-open"><td colspan="6"><${Detail} r=${x} hours=${hours} onMute=${mute(x)} openWorkload=${openWorkload} /></td></tr>` : null}<//>`;
      })}
    </tbody></table></div>` : html`<div class="card empty">${base.length ? 'Nothing matches this filter.' : r.collecting ? `Still collecting: recommendations start at the 1-hour mark${toGo ? ` (about ${toGo} min to go)` : ''}.` : 'No workloads with recorded usage in this selection.'}</div>`}`, nsNames);
}
