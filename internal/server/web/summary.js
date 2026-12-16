// Per-kind summary components for the resource drawer. Each renderer takes the object as JSON
// (from /api/object) and returns a Preact tree; the actions in it (shell, port-forward, open related,
// reveal a secret key, scale...) are components and event props, so a re-render keeps what the user
// has open.
import { api, ago, askDialog } from '/static/common.js';
import { html, useState, useEffect, useRef } from '/static/ui.js';
import { Island } from '/static/components.js';
import { describeCron, nextRuns } from '/static/cron.js';
import { mountHistory } from '/static/charts.js';
import { ver, VersionCard } from '/static/versions.js';
import { pickForward, pickShell, forwardsFor, openForward } from '/static/forwards.js';

// ---------- small helpers ----------
const arr = (v) => (Array.isArray(v) ? v : []);
const obj = (v) => (v && typeof v === 'object' ? v : {});
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;
const when = (ts) => (ts ? `${ago(ts)} ago` : '–');

function until(ts) {
  const ms = new Date(ts).getTime() - Date.now();
  const a = Math.abs(ms) / 1000;
  const s = a < 3600 ? `${Math.max(1, Math.round(a / 60))}m` : a < 172800 ? `${Math.round(a / 3600)}h` : `${Math.round(a / 86400)}d`;
  return ms >= 0 ? `in ${s}` : `${s} ago`;
}

const UNITS = { n: 1e-9, u: 1e-6, m: 1e-3, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12, P: 1e15, E: 1e18, Ki: 1024, Mi: 1024 ** 2, Gi: 1024 ** 3, Ti: 1024 ** 4, Pi: 1024 ** 5, Ei: 1024 ** 6 };
function qty(s) {
  const m = /^([0-9.]+)(e[0-9]+)?([a-zA-Z]{0,2})$/.exec(String(s ?? '').trim());
  if (!m) return NaN;
  return parseFloat(m[1] + (m[2] || '')) * (UNITS[m[3]] ?? 1);
}
function bytes(n) {
  if (!isFinite(n)) return '–';
  const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n >= 100 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
}
const cores = (n) => (isFinite(n) ? (n >= 10 ? Math.round(n) : +n.toFixed(2)) + ' cores' : '–');

// textOf is the plain text of a tree built by these helpers (elements and text only), used for the
// tooltips that repeat a fact's value.
const textOf = (v) => (v == null || typeof v === 'boolean' ? '' : Array.isArray(v) ? v.map(textOf).join('')
  : typeof v === 'object' ? textOf(v.props?.children) : String(v));

const errText = (e) => e.message.replace(/^\d+ /, '');
const warnLine = (msg) => html`<p class="rv-warnline">⚠ ${msg}</p>`;
const post = (path, body) => api(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });

// useFlash is true for a moment after flash() (the "Copied" on a Copy button).
function useFlash(ms = 1200) {
  const [on, setOn] = useState(false);
  useEffect(() => {
    if (!on) return undefined;
    const t = setTimeout(() => setOn(false), ms);
    return () => clearTimeout(t);
  }, [on]);
  return [on, () => setOn(true)];
}

const pill = (text, tone = '') => html`<span class="pill ${tone}">${text}</span>`;
const chip = (k, v) => html`<span class="rv-chip" title=${`${k}${v != null ? '=' + v : ''}`}>${v != null ? html`<i>${k}</i>${v}` : k}</span>`;
const chips = (o, empty = html`<span class="muted">none</span>`) => {
  const e = Object.entries(obj(o));
  return e.length ? html`<div class="rv-chips">${e.map(([k, v]) => chip(k, v))}</div>` : empty;
};
const section = (title, body, right = null) => html`<section class="rv-section"><div class="rv-section-head"><h3>${title}</h3>${right}</div>${body}</section>`;
const facts = (items) => html`<div class="rv-facts">${items.filter(Boolean).map(([label, value, sub, tone]) =>
  html`<div class="rv-fact ${tone || ''}" key=${label}><div class="l">${label}</div><div class="v" title=${textOf(value)}>${value}</div>${sub ? html`<div class="s">${sub}</div>` : null}</div>`)}</div>`;

function image(ref) {
  const s = String(ref || '');
  const at = s.indexOf('@');
  const base = at >= 0 ? s.slice(0, at) : s;
  const digest = at >= 0 ? s.slice(at + 1) : '';
  const slash = base.lastIndexOf('/');
  const colon = base.lastIndexOf(':');
  const tag = colon > slash ? base.slice(colon + 1) : digest ? '' : 'latest';
  const path = colon > slash ? base.slice(0, colon) : base;
  const repo = path.slice(path.lastIndexOf('/') + 1);
  const prefix = path.slice(0, path.lastIndexOf('/') + 1);
  return html`<span class="rv-image" title=${s}><span class="muted">${prefix}</span><b>${repo}</b>${tag ? html`<span class="rv-tag">${tag}</span>` : null}${digest ? html`<span class="rv-tag muted">${digest.slice(0, 19)}</span>` : null}</span>`;
}

function conditionChips(conds, goodFalse = []) {
  const list = arr(conds);
  return html`<div class="rv-chips">${list.length ? list.map((c) => {
    const good = goodFalse.includes(c.type) ? c.status === 'False' : c.status === 'True';
    const tone = good ? 'ok' : c.status === 'Unknown' ? 'warn' : goodFalse.includes(c.type) ? 'bad' : 'warn';
    const tip = [c.reason, c.message, c.lastTransitionTime && `since ${when(c.lastTransitionTime)}`].filter(Boolean).join(' · ');
    return html`<span class="pill ${tone}" title=${tip}>${good ? '✓' : '✕'} ${c.type}</span>`;
  }) : html`<span class="muted">none reported</span>`}</div>`;
}

// Pod buttons carry data-open-pod: the click is handled once, on the summary's root.
function podDots(pods) {
  if (!pods.length) return html`<p class="muted rv-tight">No pods.</p>`;
  return html`<div class="rv-pods">${pods.map((p) => html`<button class="rv-pod" key=${p.name} data-open-pod=${p.name} title=${`${p.status} · ${p.ready} ready · ${p.restarts} restarts${p.node ? ' · ' + p.node : ''}`}>
    <span class="dot ${p.health}"></span><span class="n">${p.name}</span>${p.restarts ? html`<span class="r">↻${p.restarts}</span>` : null}<span class="st">${p.status}</span></button>`)}</div>`;
}

function replicasBar({ desired, ready, updated, available }) {
  const total = Math.max(desired, ready, updated, 1);
  const slots = Math.min(total, 40);
  const scale = total / slots;
  const segs = Array.from({ length: slots }, (_, i) => {
    const n = (i + 1) * scale;
    const cls = n <= ready ? 'ok' : n <= updated ? 'warn' : n <= desired ? 'empty' : 'extra';
    return html`<span class=${cls}></span>`;
  });
  const tone = desired === 0 ? '' : available >= desired ? 'ok' : available === 0 ? 'bad' : 'warn';
  return html`<div class="rv-replicas">
    <div class="rv-rep-big ${tone}"><b>${ready}</b><span>/ ${desired}</span><small>ready</small></div>
    <div class="rv-rep-right">
      <div class="rv-slots">${segs}</div>
      <div class="rv-rep-legend">
        <span><i class="ok"></i>${ready} ready</span><span><i class="warn"></i>${updated} up-to-date</span><span><i class="acc"></i>${available} available</span>
      </div>
    </div></div>`;
}

// ---------- quick actions ----------
const actionsBar = (buttons) => (buttons.filter(Boolean).length ? html`<div class="rv-actions">${buttons.filter(Boolean)}</div>` : null);
const fwdTarget = (ctx) => ({ ...ctx.base, ...ctx.forward.target });
const btnForward = (ctx) => html`<button class="btn sm" data-act="forward" onClick=${(e) => pickForward(e.currentTarget, fwdTarget(ctx), ctx.forward.ports)}>⇄ Port-forward</button>`;
const btnShell = (ctx) => html`<button class="btn sm" data-act="shell" onClick=${(e) => pickShell(e.currentTarget, ctx.base, ctx.shell)}>❯_ Shell</button>`;
const btnDeletePod = (ctx) => {
  const st = ctx.actions.deleting;
  return html`<button class="btn sm danger" data-act="delete-pod" title="kubectl delete pod: its controller, if any, starts a new one" disabled=${st !== ''} onClick=${() => deletePod(ctx)}>${st === 'busy' ? 'Deleting…' : st === 'done' ? '✓ Deleted' : '🗑 Delete pod'}</button>`;
};
const btnScale = (ctx, n) => html`<button class="btn sm" data-act="scale" data-replicas=${n} title="kubectl scale --replicas" onClick=${() => ctx.actions.setOut({ scale: n, seq: Date.now() })}>⇅ Scale</button>`;

// actOut is the line under the action buttons: the Scale form, or what a delete or scale did.
function actOut(ctx) {
  const out = ctx.actions.out;
  return html`<div data-act-out="">${out?.scale != null ? html`<${ScaleForm} key=${out.seq} cur=${out.scale} d=${ctx.d} reload=${ctx.reload} setOut=${ctx.actions.setOut} />` : out?.msg}</div>`;
}

async function deletePod(ctx) {
  const { d, actions } = ctx;
  const k = await askDialog({ title: `Delete pod ${d.name}?`,
    text: `In ${d.namespace} on ${d.cluster}. If a Deployment, StatefulSet, DaemonSet or Job runs it, a new pod replaces it.`,
    buttons: [{ key: 'cancel', label: 'Cancel' }, { key: 'delete', label: 'Delete pod', kind: 'danger' }] });
  if (k !== 'delete') return;
  actions.setDeleting('busy');
  try {
    await post('/api/pod/delete', { cluster: d.cluster, namespace: d.namespace, name: d.name });
    actions.setDeleting('done');
    actions.setOut({ msg: html`<p class="muted">Pod deleted. It stops within its grace period; its controller, if it has one, is starting a replacement.</p>` });
  } catch (e) {
    actions.setDeleting('');
    actions.setOut({ msg: warnLine(errText(e)) });
  }
}

// ScaleForm asks for the new replica count, then confirms it with askDialog before scaling.
function ScaleForm({ cur, d, reload, setOut }) {
  const [n, setN] = useState(String(cur));
  const input = useRef(null);
  useEffect(() => { input.current.focus(); input.current.select(); }, []);
  const step = (by) => setN(String(Math.min(1000, Math.max(0, (+n || 0) + by))));
  const submit = async (e) => {
    e.preventDefault();
    const want = Math.round(+n);
    if (!Number.isFinite(want) || want < 0 || want > 1000 || n === '') { input.current.focus(); return; }
    if (want === cur) { setOut(null); return; }
    const k = await askDialog({ title: `Scale ${d.name} from ${cur} to ${want}?`,
      text: `${d.namespace} on ${d.cluster}.${want === 0 ? ' Every pod stops.' : ''} An autoscaler or GitOps tool that manages it may set it back.`,
      buttons: [{ key: 'cancel', label: 'Cancel' }, { key: 'scale', label: `Scale to ${want}`, kind: want < cur ? 'danger' : 'primary' }] });
    if (k !== 'scale') return;
    try {
      await post('/api/scale', { cluster: d.cluster, kind: d.kind, namespace: d.namespace, name: d.name, replicas: want });
      setOut({ msg: html`<p class="muted">Scaled to ${want}.</p>` });
      setTimeout(() => reload?.(), 1200);
    } catch (err) { setOut({ msg: warnLine(errText(err)) }); }
  };
  return html`<form class="rv-scale" data-scale="" onSubmit=${submit}>
      <span class="muted">Replicas</span>
      <button type="button" class="btn sm" data-step="-1" onClick=${() => step(-1)}>−</button>
      <input class="input" type="number" min="0" max="1000" value=${n} onInput=${(e) => setN(e.currentTarget.value)} data-n="" ref=${input} />
      <button type="button" class="btn sm" data-step="1" onClick=${() => step(1)}>+</button>
      <button class="btn sm primary">Apply</button><button type="button" class="btn sm" data-cancel="" onClick=${() => setOut(null)}>Cancel</button>
    </form>`;
}

// activeForwards lists the running port forwards to target. The summary re-renders when the list
// of forwards changes (the buddy:forwards event), so it stays current.
function activeForwards(target) {
  const fs = forwardsFor(target).filter((f) => f.state === 'active');
  return fs.length ? html`<div class="rv-forwards">${fs.map((f) => html`<span class="rv-fwd" key=${f.id}><span class="dot ok"></span>:${f.remotePort} →${' '}
    <a href=${f.url} data-open-fwd=${f.id}>${f.url.replace('http://', '')}</a></span>`)}</div>` : null;
}

function warnings(events) {
  if (!events?.length) return null;
  return section(html`Recent warnings <span class="muted">${events.length}</span>`, html`<div class="rv-events">${events.slice(0, 8).map((e) => html`
    <div class="rv-event"><div class="t"><b>${e.status}</b><span class="muted">${ago(e.created)} ago${+e.cols[2] > 1 ? ` · ×${e.cols[2]}` : ''}</span></div><div class="m">${e.cols[1]}</div></div>`)}</div>`);
}

function metadata(md) {
  const labels = obj(md.labels);
  const owners = arr(md.ownerReferences);
  return html`${section('Labels', chips(labels))}${owners.length
    ? html`<p class="muted rv-tight">Owned by ${owners.map((o, i) => html`${i ? ', ' : ''}<b>${o.kind}</b> ${o.name}`)}</p>` : null}`;
}

// historyChart is the "Usage over time" chart: charts.js draws it into an element Preact leaves alone.
function historyChart(d, k) {
  const WK = { deployments: 'Deployment', statefulsets: 'StatefulSet', daemonsets: 'DaemonSet', jobs: 'Job' };
  return html`<${Island} tag="div" class="uc" build=${(el) => {
    el.dataset.hist = k;
    el.innerHTML = '<p class="muted">Loading…</p>';
    mountHistory(el, { cluster: d.cluster, kind: k, namespace: k === 'node' ? '' : d.namespace, name: k === 'workload' ? `${WK[d.kind]}/${d.name}` : d.name, allocatable: k === 'node' });
  }} />`;
}

// ---------- Pod ----------
function containerCard(c, st, init, ctx) {
  const s = obj(st);
  const state = obj(s.state);
  const last = obj(obj(s.lastState).terminated);
  let badge, tone;
  if (state.running) { badge = s.ready === false ? 'Running · not ready' : 'Running'; tone = s.ready === false ? 'warn' : 'ok'; }
  else if (state.waiting) { badge = state.waiting.reason || 'Waiting'; tone = /BackOff|Err|Invalid/.test(badge) ? 'bad' : 'warn'; }
  else if (state.terminated) { badge = state.terminated.reason || `Exit ${state.terminated.exitCode}`; tone = state.terminated.exitCode === 0 ? '' : 'bad'; }
  else { badge = 'Pending'; tone = 'warn'; }
  const ports = arr(c.ports);
  const res = obj(c.resources);
  const reqLim = [['cpu', 'CPU'], ['memory', 'Mem']].map(([k, l]) => {
    const r = obj(res.requests)[k], li = obj(res.limits)[k];
    return r || li ? html`<span class="rv-chip"><i>${l}</i>${r || '–'}${li ? ' / ' + li : ''}</span>` : null;
  }).filter(Boolean);
  return html`<div class="rv-container ${tone}" key=${c.name}>
    <div class="rv-c-head">
      <span class="dot ${tone === 'ok' ? 'ok' : tone === 'bad' ? 'bad' : tone === 'warn' ? 'warn' : 'neutral'}"></span>
      <b class="rv-c-name">${c.name}</b>${init ? pill('init') : null}
      ${pill(badge, tone)}
      <span class="spacer"></span>
      <span class="rv-restarts ${s.restartCount ? 'warn' : ''}" title="restarts">↻ ${s.restartCount || 0}</span>
    </div>
    <div class="rv-c-body">
      <div>${image(c.image)}</div>
      <div class="rv-c-meta">
        ${state.running ? html`<span>started ${when(state.running.startedAt)}</span>` : null}
        ${state.waiting?.message ? html`<span class="rv-c-msg">${state.waiting.message}</span>` : null}
        ${state.terminated ? html`<span>exit ${state.terminated.exitCode}${state.terminated.finishedAt ? ' · ' + when(state.terminated.finishedAt) : ''}</span>` : null}
      </div>
      ${last.reason || last.exitCode != null ? html`<div class="rv-last"><span class="muted">Last termination</span> ${pill(last.reason || 'Exited', last.reason === 'Completed' ? '' : 'bad')}
        <span class="muted">exit ${last.exitCode}${last.finishedAt ? ' · ' + when(last.finishedAt) : ''}</span>
        ${init ? null : html`<span class="spacer"></span><button class="btn sm" data-prev-logs=${c.name} title="Logs of the run that ended (kubectl logs --previous)" onClick=${() => ctx.showLogs?.({ container: c.name, previous: true })}>↶ Previous logs</button>`}</div>` : null}
      ${ports.length || reqLim.length ? html`<div class="rv-chips">${ports.map((p) => chip(p.name || 'port', `${p.containerPort}/${p.protocol || 'TCP'}`))}${reqLim}</div>` : null}
    </div>
  </div>`;
}

// ---------- requests / limits / live usage ----------
const fmtCPU = (m) => m < 0 ? '–' : m >= 1000 ? `${+(m / 1000).toFixed(m >= 10000 ? 0 : 2)}` : `${m}m`;
const fmtMem = (b) => b < 0 ? '–' : bytes(b);
const sumOf = (list, f) => { let any = false, t = 0; for (const x of list) { const v = f(x); if (v >= 0) { any = true; t += v; } } return any ? t : -1; };

// usageBar draws live usage against request (dashed tick) and limit (solid tick).
function usageBar(label, used, req, lim, fmt, isMem) {
  const scale = Math.max(lim, req, used ?? 0, 1) * (lim > 0 ? 1 : 1.25);
  const pct = (v) => Math.min(100, Math.max(0, (v / scale) * 100));
  const has = used != null;
  const tone = !has ? '' : lim > 0 && used >= lim * 0.9 ? 'bad' : req > 0 && used > req ? (isMem ? 'warn' : 'over') : 'ok';
  const notes = [];
  if (has && req > 0) notes.push(`${Math.round((used / req) * 100)}% of request`);
  if (has && lim > 0) notes.push(`${Math.round((used / lim) * 100)}% of limit`);
  if (lim < 0) notes.push('no limit');
  if (req < 0) notes.push('no request');
  const why = tone === 'bad' ? (isMem ? 'close to the memory limit: the container gets OOM-killed when it reaches it' : 'close to the CPU limit: the container is being throttled')
    : tone === 'warn' ? 'above its memory request: first in line for eviction when the node runs short' : tone === 'over' ? 'bursting above its CPU request (fine while the node has spare CPU)' : '';
  return html`<div class="rv-use ${tone}" title=${why || undefined}>
    <div class="rv-use-top"><b>${label}</b><span>${has ? fmt(used) : html`<span class="muted">no data</span>`}<span class="muted"> · req ${fmt(req)} · lim ${fmt(lim)}</span></span></div>
    <div class="rv-use-bar">${has ? html`<span class="fill" style="width:${pct(used)}%"></span>` : null}${req > 0 ? html`<i class="req" style="left:${pct(req)}%" title=${`request ${fmt(req)}`}></i>` : null}${lim > 0 ? html`<i class="lim" style="left:${pct(lim)}%" title=${`limit ${fmt(lim)}`}></i>` : null}</div>
    <div class="muted rv-small">${notes.join(' · ')}</div></div>`;
}

function usageView(rep, single) {
  if (!rep.pods.length) return html`<p class="muted">No pods.</p>`;
  const note = rep.metrics ? html`<p class="muted rv-small">Live usage from the metrics API, averaged over ${rep.window || 'the last minute'} · refreshes every 15s</p>`
    : html`<p class="muted rv-small">⚠ ${rep.metricsError || 'Metrics API unavailable'} — showing requests and limits only.</p>`;
  if (single) {
    const p = rep.pods[0];
    return html`${note}${p.containers.map((c) => html`<div class="rv-use-c" key=${c.name}>${p.containers.length > 1 ? html`<div class="rv-c-name">${c.name}</div>` : null}<div class="rv-use-grid">
      ${usageBar('CPU', c.usage?.cpu, c.requests.cpu, c.limits.cpu, fmtCPU)}${usageBar('Memory', c.usage?.memory, c.requests.memory, c.limits.memory, fmtMem, true)}</div></div>`)}`;
  }
  const agg = (p, k, f) => sumOf(p.containers, (c) => f(c)?.[k] ?? -1);
  const rows = rep.pods.map((p) => {
    const u = (k) => { const v = agg(p, k, (c) => c.usage); return v < 0 ? null : v; };
    return html`<div class="rv-use-row" key=${p.name}><button class="rv-topo-pod ${p.health}" data-open-pod=${p.name} title=${p.name + (p.containers.length > 1 ? '\ncontainers: ' + p.containers.map((c) => c.name).join(', ') : '')}><i></i>${p.name}</button>
      ${usageBar('CPU', u('cpu'), agg(p, 'cpu', (c) => c.requests), agg(p, 'cpu', (c) => c.limits), fmtCPU)}
      ${usageBar('Memory', u('memory'), agg(p, 'memory', (c) => c.requests), agg(p, 'memory', (c) => c.limits), fmtMem, true)}</div>`;
  });
  const total = (k, f) => sumOf(rep.pods, (p) => agg(p, k, f));
  const tu = (k) => { const v = total(k, (c) => c.usage); return v < 0 ? null : v; };
  return html`${note}<div class="rv-use-total">${usageBar(`CPU · ${rep.pods.length} pods`, tu('cpu'), total('cpu', (c) => c.requests), total('cpu', (c) => c.limits), fmtCPU)}
    ${usageBar('Memory', tu('memory'), total('memory', (c) => c.requests), total('memory', (c) => c.limits), fmtMem, true)}</div>
    <div class="rv-use-rows">${rows}</div>`;
}

// Usage shows live usage against requests and limits ("1": one pod's containers, "0": a workload's
// pods, "node": a node), reloaded every 15s while it's on screen.
function Usage({ d, mode }) {
  const [st, setSt] = useState(null);
  useEffect(() => {
    let alive = true;
    const q = new URLSearchParams({ cluster: d.cluster, kind: d.kind, namespace: d.namespace || '', name: d.name });
    const load = async () => {
      try { const rep = await api('/api/usage?' + q); if (alive) setSt({ rep }); } catch (e) { if (alive) setSt({ err: errText(e) }); }
    };
    load();
    const timer = setInterval(load, 15000);
    return () => { alive = false; clearInterval(timer); };
  }, []);
  const body = !st ? html`<p class="muted">${mode === 'node' ? 'Loading…' : 'Loading usage…'}</p>`
    : st.err != null ? html`<p class="muted">${st.err}</p>`
      : mode === 'node' ? nodeUsageView(st.rep) : usageView(st.rep, mode === '1');
  return html`<div data-usage=${mode}>${body}</div>`;
}

function podOwner(md) {
  const o = arr(md.ownerReferences).find((x) => x.controller) || arr(md.ownerReferences)[0];
  if (!o) return null;
  const hash = obj(md.labels)['pod-template-hash'];
  if (o.kind === 'ReplicaSet' && hash && o.name.endsWith('-' + hash)) return { kind: 'deployments', label: 'Deployment', name: o.name.slice(0, -hash.length - 1) };
  const map = { StatefulSet: 'statefulsets', DaemonSet: 'daemonsets', Job: 'jobs', ReplicaSet: 'cr:apps/replicasets' };
  return { kind: map[o.kind], label: o.kind, name: o.name };
}

const toneOf = (h) => (h === 'ok' ? 'ok' : h === 'bad' ? 'bad' : h === 'warn' ? 'warn' : '');

function podSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const byName = Object.fromEntries(arr(status.containerStatuses).map((s) => [s.name, s]));
  const initBy = Object.fromEntries(arr(status.initContainerStatuses).map((s) => [s.name, s]));
  const restarts = arr(status.containerStatuses).reduce((n, s) => n + (s.restartCount || 0), 0);
  const ready = arr(status.containerStatuses).filter((s) => s.ready).length;
  const owner = podOwner(md);
  const ports = arr(spec.containers).flatMap((c) => arr(c.ports).filter((p) => !p.protocol || p.protocol === 'TCP').map((p) => ({ port: p.containerPort, label: `${c.name}${p.name ? ' · ' + p.name : ''}` })));
  ctx.forward = { target: { kind: 'pods', name: md.name }, ports };
  ctx.shell = arr(spec.containers).map((c) => ({ pod: md.name, container: c.name, running: !!obj(byName[c.name]?.state).running, status: Object.keys(obj(byName[c.name]?.state))[0] }));
  const stateReason = arr(status.containerStatuses).map((c) => obj(c.state).waiting?.reason || obj(c.state).terminated?.reason).find(Boolean);
  const phaseTone = stateReason ? (/BackOff|Err|OOM|Invalid/.test(stateReason) ? 'bad' : stateReason === 'Completed' ? '' : 'warn')
    : status.phase === 'Running' ? (ready === arr(spec.containers).length ? 'ok' : 'warn') : status.phase === 'Failed' ? 'bad' : status.phase === 'Succeeded' ? '' : 'warn';
  const initDone = arr(spec.initContainers).every((c) => obj(initBy[c.name]?.state).terminated?.exitCode === 0);
  return html`
    ${actionsBar([btnShell(ctx), btnForward(ctx), md.deletionTimestamp ? null : btnDeletePod(ctx)])}<div data-slot="fwd">${activeForwards({ ...ctx.base, kind: 'pods', name: md.name })}</div>
    ${md.deletionTimestamp ? html`<p class="rv-warnline">⏳ Being deleted since ${when(md.deletionTimestamp)}</p>` : null}
    ${actOut(ctx)}
    ${facts([
      ['Status', pill(ctx.row?.status || stateReason || status.phase || '?', ctx.row ? toneOf(ctx.row.health) : phaseTone), status.reason || ''],
      ['Ready', html`${ready}<small> / ${arr(spec.containers).length}</small>`, 'containers', ready < arr(spec.containers).length ? 'warn' : ''],
      ['Restarts', String(restarts), restarts ? `across containers` : 'none', restarts > 3 ? 'bad' : restarts ? 'warn' : ''],
      ['Node', spec.nodeName ? html`<a data-open="nodes" data-name=${spec.nodeName}>${spec.nodeName}</a>` : html`<span class="muted">unscheduled</span>`],
      ['Pod IP', status.podIP || '–', status.hostIP ? `host ${status.hostIP}` : ''],
      ['QoS', status.qosClass || '–', spec.priorityClassName || ''],
      ['Age', ago(md.creationTimestamp), new Date(md.creationTimestamp).toLocaleString()],
      owner && ['Controlled by', owner.kind ? html`<a data-open=${owner.kind} data-name=${owner.name}>${owner.name}</a>` : owner.name, owner.label],
    ])}
    ${section(html`Containers <span class="muted">${arr(spec.containers).length}</span>`, arr(spec.containers).map((c) => containerCard(c, byName[c.name], false, ctx)))}
    ${status.phase === 'Running' || status.phase === 'Pending' ? section('Resources', html`<${Usage} d=${ctx.d} mode="1" />`) : null}
    ${section('Usage over time', historyChart(ctx.d, 'pod'))}
    ${arr(spec.initContainers).length ? html`<details class="rv-details" open=${!initDone}><summary>Init containers <span class="muted">${arr(spec.initContainers).length}${initDone ? ' · all completed' : ''}</span></summary>
      ${arr(spec.initContainers).map((c) => containerCard(c, initBy[c.name], true, ctx))}</details>` : null}
    ${section('Conditions', conditionChips(status.conditions))}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// ---------- Deployment / StatefulSet / DaemonSet ----------
function workloadSummary(kind) {
  return (o, ctx) => {
    const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
    const tpl = obj(obj(spec.template).spec);
    let counts, strategy;
    if (kind === 'daemonsets') {
      counts = { desired: status.desiredNumberScheduled || 0, ready: status.numberReady || 0, updated: status.updatedNumberScheduled || 0, available: status.numberAvailable || 0 };
      strategy = obj(spec.updateStrategy).type;
    } else {
      const desired = spec.replicas ?? 1;
      counts = { desired, ready: status.readyReplicas || 0, updated: status.updatedReplicas || 0, available: status.availableReplicas ?? status.readyReplicas ?? 0 };
      strategy = kind === 'statefulsets' ? obj(spec.updateStrategy).type : obj(spec.strategy).type;
    }
    const conds = arr(status.conditions);
    const progressing = conds.find((c) => c.type === 'Progressing');
    const stuck = progressing?.reason === 'ProgressDeadlineExceeded';
    const rolling = counts.updated < counts.desired || (status.observedGeneration != null && md.generation > status.observedGeneration);
    const rollout = stuck ? ['Rollout stuck', 'bad'] : rolling ? ['Rolling out', 'warn'] : counts.desired === 0 ? ['Scaled to 0', ''] : counts.available >= counts.desired ? ['Rolled out', 'ok'] : ['Degraded', 'warn'];
    const pods = ctx.pods || [];
    const ports = arr(tpl.containers).flatMap((c) => arr(c.ports).filter((p) => !p.protocol || p.protocol === 'TCP').map((p) => ({ port: p.containerPort, label: `${c.name}${p.name ? ' · ' + p.name : ''}` })));
    if (kind !== 'daemonsets') ctx.forward = { target: { kind, name: md.name }, ports };
    ctx.shell = pods.flatMap((p) => p.containers.map((c) => ({ pod: p.name, container: c, running: /^Running/.test(p.status), status: p.status })));
    return html`
      ${actionsBar([ctx.shell.length > 0 && btnShell(ctx), kind !== 'daemonsets' && btnForward(ctx), (kind === 'deployments' || kind === 'statefulsets') && btnScale(ctx, counts.desired)])}
      ${actOut(ctx)}${kind !== 'daemonsets' ? html`<div data-slot="fwd">${activeForwards({ ...ctx.base, kind, name: md.name })}</div>` : null}
      <div class="rv-hero">
        ${replicasBar(counts)}
        <div class="rv-rollout">
          <div>${pill(rollout[0], rollout[1])} ${strategy ? html`<span class="muted">${strategy}</span>` : null}</div>
          ${progressing ? html`<div class="rv-rollout-msg" title=${progressing.message || ''}>${progressing.reason || ''}${progressing.message ? ' — ' + progressing.message : ''}</div>` : null}
          ${progressing?.lastUpdateTime ? html`<div class="muted rv-small">updated ${when(progressing.lastUpdateTime)}</div>` : null}
        </div>
      </div>
      ${section('Images', html`<div class="rv-images">${arr(tpl.containers).map((c) => html`<div class="rv-img-row" key=${c.name}><span class="rv-c-name">${c.name}</span>${image(c.image)}</div>`)}</div>`)}
      ${pods.length ? section('Resources', html`<${Usage} d=${ctx.d} mode="0" />`) : null}
      ${section(html`Usage over time <span class="muted">all pods</span>`, historyChart(ctx.d, 'workload'))}
      ${section(html`Pods <span class="muted">${pods.length}</span>`, podDots(pods), pods.length ? html`<span class="rv-pod-sum">${['ok', 'warn', 'bad'].map((h) => { const n = pods.filter((p) => p.health === h).length; return n ? html`<span><span class="dot ${h}"></span>${n}</span>` : null; })}</span>` : null)}
      ${section('Selector', chips(obj(spec.selector).matchLabels))}
      ${conds.length ? section('Conditions', conditionChips(conds)) : null}
      ${warnings(ctx.events)}
      ${metadata(md)}`;
  };
}

// ---------- Service ----------
function serviceSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const pods = ctx.pods || [];
  const readyPods = pods.filter((p) => p.health === 'ok').length;
  const lb = arr(obj(status.loadBalancer).ingress).map((i) => i.ip || i.hostname);
  const ext = [...lb, ...arr(spec.externalIPs)];
  const hasSel = Object.keys(obj(spec.selector)).length > 0;
  const tcp = arr(spec.ports).filter((p) => !p.protocol || p.protocol === 'TCP');
  ctx.forward = { target: { kind: 'services', name: md.name }, ports: tcp.map((p) => ({ port: p.port, label: p.name || '' })) };
  const fwds = forwardsFor({ ...ctx.base, kind: 'services', name: md.name }).filter((f) => f.state === 'active');
  return html`
    ${actionsBar([tcp.length > 0 && btnForward(ctx)])}
    ${facts([
      ['Type', spec.type || 'ClusterIP', spec.sessionAffinity && spec.sessionAffinity !== 'None' ? `affinity ${spec.sessionAffinity}` : ''],
      ['Cluster IP', spec.clusterIP || '–', arr(spec.ipFamilies).join(', ')],
      spec.type === 'LoadBalancer' || ext.length ? ['External', ext.length ? ext.join(', ') : html`<span class="pill warn">pending</span>`, spec.loadBalancerClass || '', ext.length ? '' : 'warn'] : null,
      spec.type === 'ExternalName' ? ['External name', spec.externalName] : null,
      hasSel ? ['Endpoints', html`${readyPods}<small> / ${pods.length}</small>`, 'ready pods selected', pods.length === 0 ? 'bad' : readyPods < pods.length ? 'warn' : ''] : ['Endpoints', html`<span class="muted">manual</span>`, 'no selector'],
    ])}
    ${section('Ports', arr(spec.ports).length ? html`<div data-slot="ports"><div class="rv-ports">${arr(spec.ports).map((p) => {
      const f = fwds.find((x) => x.remotePort === p.port);
      return html`<div class="rv-port" key=${`${p.port}/${p.protocol}`}>
        <span class="rv-port-name">${p.name || ''}</span>
        <span class="rv-port-box svc">${p.port}<small>${p.protocol || 'TCP'}</small></span>
        <span class="rv-arrow"></span>
        <span class="rv-port-box pod" title="target port on the pods">${p.targetPort ?? p.port}<small>pods</small></span>
        ${p.nodePort ? html`<span class="rv-port-box node" title="node port">${p.nodePort}<small>node</small></span>` : html`<span></span>`}
        ${f ? html`<a class="rv-fwd-link" href=${f.url} data-open-fwd=${f.id}>${f.url.replace('http://', '')}</a>`
          : (!p.protocol || p.protocol === 'TCP') ? html`<button class="btn sm" data-forward-port=${p.port} onClick=${(e) => pickForward(e.currentTarget, fwdTarget(ctx), [{ port: p.port }])}>⇄ Forward</button>` : html`<span></span>`}
      </div>`;
    })}</div></div>` : html`<p class="muted">No ports.</p>`)}
    ${hasSel ? section(`Selects ${plural(pods.length, 'pod')}`, html`${pods.length ? null : warnLine('The selector matches no pods, so this service has no endpoints.')}${podDots(pods)}`) : null}
    ${section('Selector', chips(spec.selector))}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// ---------- Ingress ----------
// VisitButton opens one ingress route in the user's browser (through the app, which knows the scheme).
function VisitButton({ d, host, path, tls }) {
  const [err, setErr] = useState('');
  const visit = async () => {
    try { await post('/api/ingress-open', { cluster: d.cluster, namespace: d.namespace, name: d.name, host, path }); } catch (e) { setErr(e.message); }
  };
  return html`<button class=${err ? 'rv-visit err' : 'rv-visit'} data-visit-host=${host} data-visit-path=${path} title=${err || `Open ${tls ? 'https' : 'http'}://${host}${path || '/'} in your browser`} onClick=${visit}>↗</button>`;
}

function ingressSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const ann = obj(md.annotations);
  const cls = spec.ingressClassName || ann['kubernetes.io/ingress.class'] || '';
  const tlsHosts = new Set(arr(spec.tls).flatMap((t) => arr(t.hosts)));
  const lb = arr(obj(status.loadBalancer).ingress).map((i) => i.ip || i.hostname);
  const svcs = ctx.services || {};
  const backend = (b) => {
    const s = obj(obj(b).service);
    if (!s.name) return obj(b).resource ? pill(`${obj(b).resource.kind}/${obj(b).resource.name}`) : pill('?');
    const port = obj(s.port).number ?? obj(s.port).name ?? '';
    const known = s.name in svcs;
    const missing = known && svcs[s.name] == null;
    const badPort = known && !missing && typeof port === 'number' && !svcs[s.name].includes(port);
    const tone = missing || badPort ? 'bad' : 'accent';
    const tip = missing ? 'service not found' : badPort ? `service has no port ${port}` : 'open service';
    return html`<a class="rv-backend ${tone}" data-open="services" data-name=${s.name} title=${tip}>${s.name}<small>:${port}</small>${missing ? html` <b>missing</b>` : badPort ? html` <b>bad port</b>` : null}</a>`;
  };
  const rules = arr(spec.rules);
  return html`
    ${facts([
      ['Class', cls || html`<span class="muted">default</span>`],
      ['Address', lb.length ? lb.join(', ') : html`<span class="pill warn">none yet</span>`, '', lb.length ? '' : 'warn'],
      ['TLS', tlsHosts.size ? `🔒 ${tlsHosts.size} host${tlsHosts.size === 1 ? '' : 's'}` : html`<span class="muted">off</span>`, arr(spec.tls).map((t) => t.secretName || '').filter(Boolean).join(', ')],
      ['Rules', String(rules.length), plural(rules.reduce((n, r) => n + arr(obj(r.http).paths).length, 0), 'path')],
    ])}
    ${section('Routes', html`<div class="rv-routes">
      ${rules.map((r) => html`<div class="rv-route">
        <div class="rv-host ${tlsHosts.has(r.host) ? 'tls' : ''}">${tlsHosts.has(r.host) ? html`<span title="TLS">🔒</span>` : html`<span class="muted" title="plain HTTP">○</span>`}<span>${r.host || '*'}</span></div>
        <div class="rv-paths">${arr(obj(r.http).paths).length ? arr(obj(r.http).paths).map((p) => html`<div class="rv-path">${r.host && !r.host.startsWith('*') ? html`<${VisitButton} d=${ctx.d} host=${r.host} path=${p.path || ''} tls=${tlsHosts.has(r.host)} />` : null}<code>${p.path || '/'}</code><span class="muted rv-ptype">${(p.pathType || '').replace('ImplementationSpecific', 'impl')}</span><span class="rv-arrow"></span>${backend(p.backend)}</div>`) : html`<div class="rv-path muted">no paths</div>`}</div>
      </div>`)}
      ${spec.defaultBackend ? html`<div class="rv-route"><div class="rv-host"><span class="muted">default</span></div><div class="rv-paths"><div class="rv-path"><code>*</code><span class="rv-arrow"></span>${backend(spec.defaultBackend)}</div></div></div>` : null}
      ${!rules.length && !spec.defaultBackend ? html`<p class="muted">No rules.</p>` : null}
    </div>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}
    ${ingressTopology(md, rules, spec.defaultBackend, tlsHosts, ctx)}`;
}

// ingressTopology draws ingress → service → pods; a backend that leads nowhere ends in a red ✕.
function ingressTopology(md, rules, defaultBackend, tlsHosts, ctx) {
  const routes = new Map(); // service → ["host/path", ...]
  const add = (b, r) => { const n = obj(obj(b).service).name; if (n) { if (!routes.has(n)) routes.set(n, []); routes.get(n).push(r); } };
  for (const r of rules) for (const p of arr(obj(r.http).paths)) add(p.backend, (r.host || '*') + (p.path || '/'));
  if (defaultBackend) add(defaultBackend, 'default backend');
  const hosts = rules.map((r) => r.host).filter(Boolean);
  const lock = hosts.some((h) => tlsHosts.has(h)) ? '🔒 ' : '';
  return trafficPath('Ingress', md.name, lock + (hosts.length ? hosts[0] + (hosts.length > 1 ? ` +${hosts.length - 1}` : '') : '*'), routes, ctx);
}

// trafficPath draws <head> → services → pods. routes maps a service key ("name", or "ns/name" for
// another namespace) to the host/paths that reach it.
function trafficPath(head, title, sub, routes, ctx) {
  if (!routes.size) return null;
  const svcs = ctx.services || {}, bpods = ctx.backendPods || {};
  const MAXP = 8;
  // Pods share their workload's name; show just the distinguishing tail ("…-7d9f-abcde").
  const short = (pods, svc) => {
    const names = pods.map((p) => p.name);
    let pre = names.length > 1 ? names.reduce((a, b) => { let i = 0; while (i < a.length && a[i] === b[i]) i++; return a.slice(0, i); }) : names[0].startsWith(svc) ? svc : '';
    pre = pre.slice(0, pre.lastIndexOf('-') + 1);
    return (n) => pre.length > 6 && n.length > pre.length ? '…-' + n.slice(pre.length) : n;
  };
  const rows = [...routes].map(([key, rs]) => {
    const [ns, name] = key.includes('/') ? key.split('/') : [null, key];
    const known = key in svcs, missing = known && svcs[key] == null, pods = bpods[key];
    const dangling = missing || (pods && !pods.length);
    const svcBox = missing
      ? html`<span class="rv-topo-box svc bad dashed" title="Service not found">${name}<small>${ns ? ns + ' · ' : ''}missing</small></span>`
      : html`<a class="rv-topo-box svc ${dangling ? 'bad' : ''}" data-open="services" data-name=${name} data-ns=${ns ?? undefined} title=${rs.join('\n')}>${name}<small>${rs.length === 1 ? rs[0] : plural(rs.length, 'route')}</small></a>`;
    let right;
    if (missing) right = html`<span class="rv-topo-x" title="Service not found">✕</span>`;
    else if (!known) right = html`<span class="muted rv-small">syncing…</span>`;
    else if (!pods) right = html`<span class="muted rv-small">no selector · manual endpoints</span>`;
    else if (!pods.length) right = html`<span class="rv-topo-x" title="No pods match this service selector">✕</span><span class="rv-topo-why">no pods match</span>`;
    else {
      const sh = short(pods, name);
      right = html`<div class="rv-topo-pods">${pods.slice(0, MAXP).map((p) => html`<button class="rv-topo-pod ${p.health}" key=${p.name} data-open-pod=${p.name} data-pod-ns=${ns ?? undefined} title=${`${p.name}\n${p.status} · ${p.ready} ready${p.restarts ? ` · ${p.restarts} restarts` : ''}`}><i></i>${sh(p.name)}</button>`)}${pods.length > MAXP ? html`<span class="muted rv-small">+${pods.length - MAXP} more</span>` : null}</div>`;
    }
    return html`<div class="rv-topo-row ${dangling ? 'dangling' : ''}" key=${key}><span class="rv-topo-wire"></span>${svcBox}<span class="rv-topo-wire ${dangling ? 'stub' : ''}"></span>${right}</div>`;
  });
  return section('Traffic path', html`<div class="rv-topo">
    <div class="rv-topo-head"><span>${head}</span><span>Service</span><span>Pods</span></div>
    <div class="rv-topo-body">
      <div class="rv-topo-box ing">${title}<small>${sub}</small></div>
      <div class="rv-topo-rows">${rows}</div>
    </div></div>`);
}

// ---------- Gateway API ----------
const condTone = (c) => (c.status === 'True' ? 'ok' : c.status === 'False' ? 'bad' : 'warn');
const condPills = (conds) => arr(conds).length
  ? html`<div class="rv-chips">${arr(conds).map((c) => html`<span class="pill ${condTone(c)}" title=${[c.reason, c.message].filter(Boolean).join(': ')}>${c.type}</span>`)}</div>`
  : html`<span class="muted">no status yet — no controller has picked this up</span>`;

function gatewaySummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const addrs = arr(status.addresses).map((a) => a.value).filter(Boolean);
  const lstat = Object.fromEntries(arr(status.listeners).map((l) => [l.name, l]));
  const programmed = arr(status.conditions).find((c) => c.type === 'Programmed');
  return html`
    ${facts([
      ['Class', html`<a data-open="cr:gateway.networking.k8s.io/gatewayclasses" data-name=${spec.gatewayClassName || ''} data-ns="">${spec.gatewayClassName || '–'}</a>`],
      ['Address', addrs.length ? addrs.join(', ') : html`<span class="pill warn">none yet</span>`, '', addrs.length ? '' : 'warn'],
      ['Listeners', String(arr(spec.listeners).length)],
      ['Status', programmed ? pill(programmed.status === 'True' ? 'programmed' : 'not programmed', condTone(programmed)) : pill('pending', 'warn'), programmed && programmed.status !== 'True' ? programmed.reason || '' : '', programmed?.status === 'True' ? '' : 'warn'],
    ])}
    ${section('Listeners', html`<div class="rv-routes">${arr(spec.listeners).length ? arr(spec.listeners).map((l) => {
      const st = lstat[l.name] || {};
      const bad = arr(st.conditions).find((c) => c.status === 'False' && ['Accepted', 'Programmed', 'ResolvedRefs'].includes(c.type));
      const tls = l.protocol === 'HTTPS' || l.protocol === 'TLS';
      return html`<div class="rv-route" key=${l.name}><div class="rv-host ${tls ? 'tls' : ''}">${tls ? html`<span title="TLS">🔒</span>` : html`<span class="muted">○</span>`}<span>${l.hostname || '*'}</span></div>
        <div class="rv-paths"><div class="rv-path"><code>${l.name}</code><span class="muted rv-ptype">${l.protocol} :${l.port}</span>
          <span class="muted rv-small">${st.attachedRoutes != null ? plural(st.attachedRoutes, 'route') : ''}</span>${bad ? html`<span class="pill bad" title=${bad.message || ''}>${bad.reason || bad.type}</span>` : null}</div></div></div>`;
    }) : html`<p class="muted">No listeners.</p>`}</div>`)}
    ${section('Conditions', condPills(status.conditions))}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

function routeSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const kind = o.kind || 'Route';
  const hosts = arr(spec.hostnames);
  const routes = new Map();
  const rules = arr(spec.rules);
  rules.forEach((r) => {
    const paths = arr(r.matches).map((m) => obj(m.path).value || (obj(m.method).service ? `/${m.method.service}/${m.method.method || '*'}` : '')).filter(Boolean);
    for (const b of arr(r.backendRefs)) {
      if ((b.kind || 'Service') !== 'Service' || !b.name) continue;
      const key = b.namespace && b.namespace !== md.namespace ? `${b.namespace}/${b.name}` : b.name;
      if (!routes.has(key)) routes.set(key, []);
      for (const h of hosts.length ? hosts : ['*']) for (const p of paths.length ? paths : ['/']) routes.get(key).push(h + p);
    }
  });
  const parents = arr(status.parents);
  const parentRefs = arr(spec.parentRefs);
  return html`
    ${facts([
      ['Hostnames', hosts.length ? html`${hosts[0]}${hosts.length > 1 ? html` <small>+${hosts.length - 1}</small>` : null}` : html`<span class="muted">from listener</span>`],
      ['Gateways', String(parentRefs.length)],
      ['Rules', String(rules.length), plural(routes.size, 'backend service')],
    ])}
    ${section('Attached to', parentRefs.length ? parentRefs.map((p) => {
      const ns = p.namespace || md.namespace;
      const st = parents.find((x) => obj(x.parentRef).name === p.name && (obj(x.parentRef).namespace || md.namespace) === ns);
      return html`<div class="rv-path"><a class="rv-backend accent" data-open="cr:gateway.networking.k8s.io/gateways" data-name=${p.name} data-ns=${ns ?? ''}>${ns}/${p.name}${p.sectionName ? html`<small>:${p.sectionName}</small>` : null}</a>${st ? condPills(st.conditions) : html`<span class="pill warn">not accepted yet</span>`}</div>`;
    }) : html`<p class="muted">No parent gateways.</p>`)}
    ${section('Rules', html`<div class="rv-routes">${rules.length ? rules.map((r) => html`<div class="rv-route"><div class="rv-paths">
      ${(arr(r.matches).length ? arr(r.matches) : [{}]).map((m) => html`<div class="rv-path"><code>${obj(m.path).value || (obj(m.method).service ? `${m.method.service}/${m.method.method || '*'}` : '/')}</code><span class="muted rv-ptype">${obj(m.path).type || (m.method ? 'gRPC' : 'PathPrefix')}</span><span class="rv-arrow"></span>${arr(r.backendRefs).length
        ? arr(r.backendRefs).map((b, i) => html`${i ? ' ' : ''}<span class="rv-backend accent">${b.name}<small>${b.port ? ':' + b.port : ''}${b.weight != null ? ` w${b.weight}` : ''}</small></span>`)
        : html`<span class="muted">no backends</span>`}</div>`)}
    </div></div>`) : html`<p class="muted">No rules.</p>`}</div>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}
    ${trafficPath(kind, md.name, hosts.length ? hosts[0] + (hosts.length > 1 ? ` +${hosts.length - 1}` : '') : '*', routes, ctx)}`;
}

// ---------- Secret ----------
const SECRET_TYPES = { Opaque: 'generic', 'kubernetes.io/tls': 'TLS certificate', 'kubernetes.io/dockerconfigjson': 'registry credentials', 'kubernetes.io/service-account-token': 'service account token', 'kubernetes.io/basic-auth': 'basic auth', 'kubernetes.io/ssh-auth': 'SSH key', 'helm.sh/release.v1': 'Helm release record' };
function secretSummary(o, ctx) {
  const md = obj(o.metadata);
  const keys = Object.keys(obj(o.stringData)).sort();
  const sizes = ctx.secretSizes || {};
  return html`
    ${facts([
      ['Type', o.type || 'Opaque', SECRET_TYPES[o.type || 'Opaque'] || ''],
      ['Keys', String(keys.length)],
      ['Immutable', o.immutable ? 'yes' : 'no'],
      ['Age', ago(md.creationTimestamp), new Date(md.creationTimestamp).toLocaleString()],
    ])}
    ${section('Data', keys.length ? html`<p class="muted rv-small">Values aren't loaded. Reveal reads one key from the cluster when you click it and hides it again after 60s.</p>
      <div class="sv-keys">${keys.map((k) => html`<${SecretKey} key=${k} name=${k} size=${sizes[k]} d=${ctx.d} />`)}</div>` : html`<p class="muted">This secret has no keys.</p>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// SecretKey is one key of a Secret. Its value is read only when the user clicks Reveal (a POST), is
// held only in this component's state while it's shown, and is dropped on Hide, after 60s, and when
// the drawer closes or moves to another object.
function SecretKey({ name, size, d }) {
  const [st, setSt] = useState({}); // { reading, r: the revealed value, left: seconds until it hides, err }
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);
  const [copied, flashCopied] = useFlash();
  const shown = !!st.r;
  useEffect(() => {
    if (!shown) return undefined;
    const t = setInterval(() => setSt((s) => (!s.r ? s : s.left <= 1 ? {} : { ...s, left: s.left - 1 })), 1000);
    return () => clearInterval(t);
  }, [shown]);
  // reading guards against a second click before Preact has disabled the button.
  const reading = useRef(false);
  const reveal = async () => {
    if (reading.current) return;
    reading.current = true;
    setSt((s) => ({ ...s, reading: true }));
    try {
      const r = await post('/api/secret/reveal', { cluster: d.cluster, namespace: d.namespace, name: d.name, key: name });
      if (alive.current) setSt({ r, left: 60 }); // a drawer closed meanwhile drops the answer
    } catch (e) { if (alive.current) setSt({ err: errText(e) }); }
    reading.current = false;
  };
  let box = null;
  if (st.r) {
    let text = st.r.text, note = '';
    if (text == null) { text = st.r.base64; note = `binary · ${bytes(st.r.size)} · shown as base64`; }
    else if (/^\s*[{[]/.test(text)) { try { text = JSON.stringify(JSON.parse(text), null, 2); note = 'JSON'; } catch { /* not JSON */ } }
    const value = st.r.text ?? st.r.base64;
    box = html`<pre class="sv-pre">${text}</pre><div class="sv-act">${note ? html`<span class="muted rv-small">${note}</span>` : null}<span class="spacer"></span>
    <span class="muted rv-small" data-countdown="">hides in ${st.left}s</span><button class="btn sm" data-sv-copy="" onClick=${() => { navigator.clipboard?.writeText(value); flashCopied(); }}>${copied ? 'Copied' : 'Copy'}</button><button class="btn sm" data-sv-hide="" onClick=${() => setSt({})}>Hide</button></div>`;
  } else if (st.err != null) box = warnLine(st.err);
  return html`<div class="sv-key" data-key=${name}>
        <div class="sv-head"><code>${name}</code><span class="muted rv-small">${size != null ? bytes(size) : ''}</span><span class="spacer"></span>
          <button class="btn sm" data-reveal=${name} hidden=${shown} disabled=${!!st.reading} onClick=${reveal}>${st.reading ? 'Reading…' : 'Reveal'}</button></div>
        <div class="sv-val" hidden=${!box}>${box}</div></div>`;
}

// ---------- CronJob ----------
function cronSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  // Without spec.timeZone the schedule runs in the controller manager's zone, which is UTC on
  // managed clusters (AKS, EKS, GKE).
  const tz = spec.timeZone || 'UTC';
  let words, runs = [], err = '';
  try { words = describeCron(spec.schedule); runs = spec.suspend ? [] : nextRuns(spec.schedule, tz, 5); } catch (e) { err = e.message; }
  const localTZ = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const fmt = (d, zone) => d.toLocaleString([], { timeZone: zone, weekday: 'short', year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
  const active = arr(status.active);
  const tpl = obj(obj(obj(obj(spec.jobTemplate).spec).template).spec);
  const ownTZ = spec.timeZone && spec.timeZone !== 'UTC';
  return html`
    ${facts([
      ['Schedule', html`<code>${spec.schedule || ''}</code>`, spec.timeZone ? spec.timeZone : 'UTC (cluster default)'],
      ['State', spec.suspend ? pill('suspended', 'warn') : active.length ? pill(`${active.length} running`, 'accent') : pill('waiting', 'ok')],
      ['Last run', status.lastScheduleTime ? ago(status.lastScheduleTime) + ' ago' : html`<span class="muted">never</span>`, status.lastScheduleTime ? new Date(status.lastScheduleTime).toLocaleString() : ''],
      ['Last success', status.lastSuccessfulTime ? ago(status.lastSuccessfulTime) + ' ago' : html`<span class="muted">none yet</span>`, status.lastSuccessfulTime ? new Date(status.lastSuccessfulTime).toLocaleString() : '',
        status.lastScheduleTime && (!status.lastSuccessfulTime || status.lastSuccessfulTime < status.lastScheduleTime) && !active.length ? 'warn' : ''],
    ])}
    ${section('When it runs', err ? warnLine(`Can't read this schedule: ${err}`) : html`
      <div class="cr-words">${words}${spec.timeZone ? null : html` <span class="muted">(UTC)</span>`}</div>
      ${spec.suspend ? html`<p class="muted">Suspended: no runs are scheduled until it is resumed.</p>`
        : runs.length ? html`<table class="cr-runs"><thead><tr><th></th><th>Your time <span class="muted">${localTZ}</span></th><th>UTC</th>${ownTZ ? html`<th>${spec.timeZone}</th>` : null}</tr></thead><tbody>
            ${runs.map((d) => html`<tr><td class="muted">${until(d.toISOString())}</td><td>${fmt(d, localTZ)}</td><td>${fmt(d, 'UTC')}</td>${ownTZ ? html`<td>${fmt(d, spec.timeZone)}</td>` : null}</tr>`)}
          </tbody></table>${runs.length < 5 ? html`<p class="muted rv-small">Only ${runs.length} run${runs.length === 1 ? '' : 's'} in the next 30 years.</p>` : null}`
          : warnLine('This schedule never fires (the date does not exist).')}`)}
    ${section('Policy', facts([
      ['Concurrency', spec.concurrencyPolicy || 'Allow', ({ Allow: 'runs may overlap', Forbid: 'skips a run while one is active', Replace: 'replaces the running job' })[spec.concurrencyPolicy || 'Allow']],
      ['History kept', `${spec.successfulJobsHistoryLimit ?? 3} ok · ${spec.failedJobsHistoryLimit ?? 1} failed`],
      spec.startingDeadlineSeconds != null ? ['Start deadline', `${spec.startingDeadlineSeconds}s`, 'missed runs older than this are skipped'] : null,
    ]))}
    ${active.length ? section('Running now', html`<div class="rv-chips">${active.map((a) => html`<a class="rv-backend accent" data-open="jobs" data-name=${a.name || ''}>${a.name}</a>`)}</div>`) : null}
    ${section('Images', html`<div class="rv-images">${arr(tpl.containers).map((c) => html`<div class="rv-img-row" key=${c.name}><span class="rv-c-name">${c.name}</span>${image(c.image)}</div>`)}</div>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// ---------- PVC / PV ----------
const accessModes = (spec) => (arr(spec.accessModes).length ? arr(spec.accessModes).map((m, i) => html`${i ? ' ' : ''}${pill(m.replace(/([a-z])([A-Z])/g, '$1 $2'), 'accent')}`) : '–');

function pvcSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const cap = obj(status.capacity).storage, req = obj(obj(spec.resources).requests).storage;
  const phase = status.phase || 'Pending';
  return html`
    <div class="rv-hero">
      <div class="rv-disk"><div class="rv-disk-ico ${phase === 'Bound' ? 'ok' : phase === 'Lost' ? 'bad' : 'warn'}">◉</div>
        <div><div class="rv-disk-cap">${cap || req || '?'}</div><div class="muted">${cap && req && cap !== req ? `requested ${req}` : cap ? 'capacity' : 'requested'}</div></div></div>
      <div class="rv-bind">
        <span class="rv-node-box">claim<b>${md.name}</b></span>
        <span class="rv-link ${phase === 'Bound' ? 'ok' : 'warn'}">${phase}</span>
        ${spec.volumeName ? html`<a class="rv-node-box" data-open="pvs" data-name=${spec.volumeName}>volume<b>${spec.volumeName}</b></a>` : html`<span class="rv-node-box dashed">no volume yet</span>`}
      </div>
    </div>
    ${facts([
      ['Storage class', spec.storageClassName || html`<span class="muted">none</span>`],
      ['Access modes', accessModes(spec)],
      ['Volume mode', spec.volumeMode || 'Filesystem'],
    ])}
    ${section(`Used by ${plural((ctx.pods || []).length, 'pod')}`, podDots(ctx.pods || []))}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

function pvSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const claim = obj(spec.claimRef);
  const src = spec.csi ? `CSI · ${spec.csi.driver}` : spec.hostPath ? `hostPath · ${spec.hostPath.path}` : spec.local ? `local · ${spec.local.path}` : spec.nfs ? `NFS · ${spec.nfs.server}:${spec.nfs.path}` :
    Object.keys(spec).find((k) => !['capacity', 'accessModes', 'claimRef', 'persistentVolumeReclaimPolicy', 'storageClassName', 'volumeMode', 'nodeAffinity', 'mountOptions'].includes(k)) || '–';
  const phase = status.phase || '?';
  return html`
    <div class="rv-hero">
      <div class="rv-disk"><div class="rv-disk-ico ${phase === 'Bound' ? 'ok' : phase === 'Available' ? '' : phase === 'Released' ? 'warn' : 'bad'}">◉</div>
        <div><div class="rv-disk-cap">${obj(spec.capacity).storage || '?'}</div><div class="muted">capacity</div></div></div>
      <div class="rv-bind">
        <span class="rv-node-box">volume<b>${md.name}</b></span>
        <span class="rv-link ${phase === 'Bound' ? 'ok' : 'warn'}">${phase}</span>
        ${claim.name ? html`<a class="rv-node-box" data-open="pvcs" data-ns=${claim.namespace ?? ''} data-name=${claim.name}>claim<b>${claim.namespace}/${claim.name}</b></a>` : html`<span class="rv-node-box dashed">unclaimed</span>`}
      </div>
    </div>
    ${facts([
      ['Storage class', spec.storageClassName || html`<span class="muted">none</span>`],
      ['Access modes', accessModes(spec)],
      ['Reclaim policy', spec.persistentVolumeReclaimPolicy || '–'],
      ['Source', src],
    ])}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// ---------- Node ----------
function meter(label, used, total, fmt, sub) {
  const pct = total > 0 && isFinite(used) ? Math.min(100, (used / total) * 100) : 0;
  return html`<div class="rv-meter"><div class="rv-meter-top"><b>${label}</b><span>${fmt(used)} <span class="muted">/ ${fmt(total)}</span></span></div>
    <div class="rv-meter-bar"><span style="width:${pct}%"></span></div>${sub ? html`<div class="muted rv-small">${sub}</div>` : null}</div>`;
}

// nodeUseBar: used now against allocatable, with a tick for what the node's pods request.
function nodeUseBar(label, used, req, alloc, fmt, unit) {
  const pct = (v) => (alloc > 0 ? Math.min(100, Math.max(0, (v / alloc) * 100)) : 0);
  const has = used != null;
  const tone = !has ? '' : pct(used) >= 90 ? 'bad' : pct(used) >= 75 ? 'warn' : 'ok';
  const notes = [];
  if (has) notes.push(`${Math.round(pct(used))}% of allocatable in use`);
  notes.push(`${Math.round(pct(req))}% requested by pods`);
  if (has && req > 0) notes.push(used > req ? `${fmt(used - req)}${unit} above requests` : `${fmt(req - used)}${unit} requested but idle`);
  const why = tone === 'bad' ? (label === 'Memory' ? 'nearly full: pods may be evicted or OOM-killed' : 'nearly saturated: pods are competing for CPU') : tone === 'warn' ? 'getting busy' : '';
  return html`<div class="rv-use ${tone}" title=${why || undefined}>
    <div class="rv-use-top"><b>${label}</b><span>${has ? `used ${fmt(used)}` : html`<span class="muted">no live data</span>`}<span class="muted"> / ${fmt(alloc)}${unit} · requested ${fmt(req)}</span></span></div>
    <div class="rv-use-bar">${has ? html`<span class="fill" style="width:${pct(used)}%"></span>` : null}${req > 0 ? html`<i class="req" style="left:${pct(req)}%" title=${`requested by pods ${fmt(req)}${unit}`}></i>` : null}</div>
    <div class="muted rv-small">${notes.join(' · ')}</div></div>`;
}

function nodeUsageView(rep) {
  const note = rep.metrics ? html`<p class="muted rv-small">Live from the metrics API, averaged over ${rep.window || 'the last minute'} · ${plural(rep.pods, 'pod')} on the node · refreshes every 15s</p>`
    : html`<p class="muted rv-small">⚠ ${rep.metricsError || 'Metrics API unavailable'} — showing what pods request only.</p>`;
  const gi = (b) => (b / 1024 ** 3).toFixed(b >= 100 * 1024 ** 3 ? 0 : 1);
  const co = (m) => (m / 1000).toFixed(m >= 100000 ? 0 : m >= 1000 ? 1 : 2);
  return html`${note}<div class="rv-use-grid">
    ${nodeUseBar('CPU', rep.usage?.cpu, rep.requests.cpu, rep.allocatable.cpu, co, ' cores')}
    ${nodeUseBar('Memory', rep.usage?.memory, rep.requests.memory, rep.allocatable.memory, gi, ' GiB')}</div>`;
}

// ---------- Cluster (one row per cluster, summed from its nodes) ----------
function clusterSummary(_, ctx) {
  const s = ctx.clusterSummary;
  if (!s) return html`<p class="muted">No summary for this cluster yet.</p>`;
  const t = s.total, n = s.nodes.length;
  const gi = (b) => (b / 1024 ** 3).toFixed(b >= 100 * 1024 ** 3 ? 0 : 1);
  const co = (m) => (m / 1000).toFixed(m >= 100000 ? 0 : m >= 1000 ? 1 : 2);
  const known = (v) => (v >= 0 ? v : null);
  const reserved = (alloc, cap, f) => `${f(cap - alloc)} reserved for the system`;
  const nodeRow = (x) => html`<tr key=${x.name}><td><span class="dot ${x.ready ? 'ok' : 'bad'}"></span></td>
      <td><a data-open="nodes" data-ns="" data-name=${x.name}>${x.name}</a></td>
      <td class="muted">${x.roles?.join(', ') || 'worker'}</td>
      <td>${x.usage.cpu >= 0 ? `${co(x.usage.cpu)} / ${co(x.usage.cpuLim)}` : html`<span class="muted">– / ${co(x.usage.cpuLim)}</span>`}</td>
      <td>${x.usage.mem >= 0 ? `${gi(x.usage.mem)} / ${gi(x.usage.memLim)}` : html`<span class="muted">– / ${gi(x.usage.memLim)}</span>`}</td>
      <td class="muted">${x.version}</td></tr>`;
  return html`
    ${facts([
      ['Nodes', `${s.ready} / ${n}`, s.ready === n ? 'all ready' : `${n - s.ready} not ready`, s.ready === n ? '' : 'warn'],
      ['Node pools', String(s.pools.length), s.pools.map((p) => `${p.name} ×${p.nodes}`).join(', ')],
      ['Version', ver(s.version)],
      ['Pods', String(s.pods), 'running on its nodes'],
    ])}
    ${section(html`Current usage <span class="muted">all nodes: used now against allocatable</span>`, html`${s.metrics ? null : html`<p class="muted rv-small">⚠ No metrics API on this cluster — showing what pods request only.</p>`}<div class="rv-use-grid">
      ${nodeUseBar('CPU', known(t.cpu), Math.max(t.cpuReq, 0), t.cpuLim, co, ' cores')}
      ${nodeUseBar('Memory', known(t.mem), Math.max(t.memReq, 0), t.memLim, gi, ' GiB')}</div>`)}
    ${section(html`Capacity <span class="muted">allocatable of total, all nodes</span>`, html`<div class="rv-meters">
      ${meter('CPU', t.cpuLim / 1000, s.capacity.cpuLim / 1000, cores, reserved(t.cpuLim / 1000, s.capacity.cpuLim / 1000, cores))}
      ${meter('Memory', t.memLim, s.capacity.memLim, bytes, reserved(t.memLim, s.capacity.memLim, bytes))}</div>`)}
    ${s.pools.map((p) => section(html`Pool ${p.name} <span class="muted">${p.ready} / ${p.nodes} ready</span>`,
      html`<table class="cr-runs cl-nodes"><thead><tr><th></th><th>Node</th><th>Roles</th><th>CPU cores used / alloc</th><th>Memory GiB used / alloc</th><th>Kubelet</th></tr></thead>
      <tbody>${s.nodes.filter((x) => x.pool === p.name).map(nodeRow)}</tbody></table>`))}`;
}

function nodeSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const cap = obj(status.capacity), alloc = obj(status.allocatable), info = obj(status.nodeInfo);
  const roles = Object.keys(obj(md.labels)).filter((l) => l.startsWith('node-role.kubernetes.io/')).map((l) => l.split('/')[1]);
  const ready = arr(status.conditions).find((c) => c.type === 'Ready');
  const addrs = arr(status.addresses);
  const reserved = (k, f) => `${f(qty(cap[k]) - qty(alloc[k]))} reserved for the system`;
  const taints = arr(spec.taints);
  return html`
    ${spec.unschedulable ? warnLine("Cordoned: new pods won't be scheduled here.") : null}
    ${facts([
      ['Status', pill(ready?.status === 'True' ? 'Ready' : 'NotReady', ready?.status === 'True' ? 'ok' : 'bad'), ready ? `since ${when(ready.lastTransitionTime)}` : ''],
      ['Roles', roles.join(', ') || 'worker'],
      ['Kubelet', ver(info.kubeletVersion), info.containerRuntimeVersion || ''],
      ['OS', info.osImage || '–', `${info.kernelVersion || ''} · ${info.architecture || ''}`],
      ['Address', (addrs.find((a) => a.type === 'InternalIP') || addrs[0] || {}).address || '–', (addrs.find((a) => a.type === 'Hostname') || {}).address || ''],
      ['Age', ago(md.creationTimestamp)],
    ])}
    ${info.kubeletVersion ? section('Kubernetes version', html`<${VersionCard} ver=${info.kubeletVersion} />`) : null}
    ${section(html`Current usage <span class="muted">used now against allocatable</span>`, html`<${Usage} d=${ctx.d} mode="node" />`)}
    ${section(html`Capacity <span class="muted">allocatable of total</span>`, html`<div class="rv-meters">
      ${meter('CPU', qty(alloc.cpu), qty(cap.cpu), cores, reserved('cpu', cores))}
      ${meter('Memory', qty(alloc.memory), qty(cap.memory), bytes, reserved('memory', bytes))}
      ${ctx.podCount != null ? meter('Pods', ctx.podCount, qty(alloc.pods), (n) => String(Math.round(n)), 'scheduled of allocatable') : null}
      ${cap['ephemeral-storage'] ? meter('Ephemeral storage', qty(alloc['ephemeral-storage']), qty(cap['ephemeral-storage']), bytes) : null}
    </div>`)}
    ${section('Usage over time', historyChart(ctx.d, 'node'))}
    ${ctx.disks ? section(html`Disks <span class="muted">${ctx.disks.limit >= 0 ? `${ctx.disks.attached} of ${ctx.disks.limit} attachable` : `${ctx.disks.attached} attached`}</span>`, diskView(ctx.disks)) : null}
    ${section('Conditions', conditionChips(status.conditions, ['MemoryPressure', 'DiskPressure', 'PIDPressure', 'NetworkUnavailable']))}
    ${section(html`Taints <span class="muted">${taints.length}</span>`, taints.length ? html`<div class="rv-chips">${taints.map((t) => html`<span class="rv-chip taint ${t.effect === 'NoExecute' ? 'bad' : ''}"><i>${t.key}${t.value ? '=' + t.value : ''}</i>${t.effect}</span>`)}</div>` : html`<span class="muted">none</span>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// diskView shows attached volumes per storage driver, against the limit the driver advertises.
function diskView(dk) {
  if (!dk.drivers.length) return html`<p class="muted">No volumes attached, and no driver advertises an attach limit.</p>`;
  return html`<div class="rv-meters">${dk.drivers.map((d) => {
    const tone = d.limit > 0 ? (d.attached >= d.limit ? 'bad' : d.attached >= d.limit * 0.8 ? 'warn' : '') : '';
    const vols = (d.volumes || []).map((v) => /^pvc-[0-9a-f-]+$/.test(v) ? html`<a class="rv-chip" data-open="pvs" data-name=${v} data-ns="">${v}</a>` : html`<span class="rv-chip" title=${v}>${v.length > 40 ? '…' + v.slice(-39) : v}</span>`);
    const head = d.limit >= 0 ? meter(d.driver, d.attached, d.limit, (n) => String(Math.round(n)), tone === 'bad' ? '⚠ at the attach limit: new volumes for pods on this node will wait' : tone === 'warn' ? 'close to the attach limit' : 'attached of the attach limit')
      : html`<div class="rv-meter"><div class="rv-meter-top"><b>${d.driver}</b><span>${d.attached} <span class="muted">attached · no limit advertised</span></span></div></div>`;
    return html`<div class="dk ${tone}" key=${d.driver}>${head}${vols.length ? html`<div class="rv-chips" style="margin-top:6px">${vols}</div>` : null}</div>`;
  })}</div>`;
}

// ---------- cert-manager Certificate ----------
function certSummary(o, ctx) {
  const spec = obj(o.spec), status = obj(o.status), md = obj(o.metadata);
  const ready = arr(status.conditions).find((c) => c.type === 'Ready');
  const issuing = arr(status.conditions).find((c) => c.type === 'Issuing' && c.status === 'True');
  const nb = status.notBefore && new Date(status.notBefore).getTime(), na = status.notAfter && new Date(status.notAfter).getTime(), rn = status.renewalTime && new Date(status.renewalTime).getTime();
  const left = na ? na - Date.now() : null;
  const days = left == null ? null : Math.floor(left / 86400000);
  // Short-lived certs are fine as long as renewal hasn't been missed; long-lived ones get louder near expiry.
  const tone = left == null ? '' : left <= 0 ? 'bad' : rn && Date.now() > rn ? 'warn' : !rn && days < 3 ? 'bad' : !rn && days < 14 ? 'warn' : 'ok';
  const unit = left == null || left <= 0 ? null : days >= 1 ? [days, days === 1 ? 'day left' : 'days left']
    : left >= 3600000 ? [Math.floor(left / 3600000), 'hours left'] : [Math.max(1, Math.floor(left / 60000)), 'min left'];
  const span = nb && na ? na - nb : 0;
  const pos = (t) => (span ? Math.min(100, Math.max(0, ((t - nb) / span) * 100)) : 0);
  const issuer = obj(spec.issuerRef);
  const cluster = issuer.kind === 'ClusterIssuer';
  return html`
    <div class="rv-hero">
      <div class="rv-countdown ${tone}">${left == null ? html`<b>–</b><small>not issued</small>` : left <= 0 ? html`<b>${Math.max(1, Math.ceil(-left / 86400000))}</b><small>days expired</small>` : html`<b>${unit[0]}</b><small>${unit[1]}</small>`}</div>
      <div class="rv-cert-line">
        ${span ? html`<div class="rv-lifetime"><span class="fill ${tone}" style="width:${pos(Date.now())}%"></span>${rn ? html`<span class="mark" style="left:${pos(rn)}%" title=${`renewal ${new Date(rn).toLocaleString()}`}></span>` : null}</div>
          <div class="rv-lifetime-labels"><span>issued ${when(status.notBefore)}</span>${rn ? html`<span>renews ${until(status.renewalTime)}</span>` : null}<span>expires ${until(status.notAfter)}</span></div>` : html`<p class="muted">No certificate issued yet.</p>`}
        <div class="rv-ready">${ready ? pill(ready.status === 'True' ? 'Ready' : 'Not ready', ready.status === 'True' ? 'ok' : 'bad') : pill('Unknown', 'warn')} ${issuing ? pill('Issuing', 'notice') : null}
          <span class="muted">${ready?.reason || ''}</span></div>
        ${ready?.message ? html`<div class="rv-rollout-msg">${ready.message}</div>` : null}
      </div>
    </div>
    ${facts([
      ['Issuer', html`<a data-open=${cluster ? 'cr:cert-manager.io/clusterissuers' : 'cr:cert-manager.io/issuers'} data-name=${issuer.name || ''} data-ns=${cluster ? '' : undefined}>${issuer.name || '–'}</a>`, issuer.kind || 'Issuer'],
      ['Secret', spec.secretName || '–'],
      ['Expires', na ? new Date(na).toLocaleDateString() : '–', na ? until(status.notAfter) : ''],
      ['Renewal', rn ? new Date(rn).toLocaleDateString() : '–', rn ? until(status.renewalTime) : ''],
      status.revision ? ['Revision', String(status.revision)] : null,
    ])}
    ${section('DNS names', arr(spec.dnsNames).length || spec.commonName ? html`<div class="rv-chips">${[spec.commonName, ...arr(spec.dnsNames)].filter((x, i, a) => x && a.indexOf(x) === i).map((d) => chip(d))}</div>` : html`<span class="muted">none</span>`)}
    ${warnings(ctx.events)}
    ${metadata(md)}`;
}

// ---------- Helm ----------
// HelmValues reads the user-supplied values of one revision, only when the user clicks Show values.
function HelmValues({ d, revisions }) {
  const [st, setSt] = useState({}); // { reading, r, err }
  const sel = useRef(null);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);
  const [copied, flashCopied] = useFlash();
  const reading = useRef(false); // a second click before the button is disabled does nothing
  const show = async () => {
    if (reading.current) return;
    reading.current = true;
    const rev = +sel.current.value;
    setSt((s) => ({ ...s, reading: true }));
    try {
      const r = await post('/api/helm/values', { cluster: d.cluster, namespace: d.namespace, name: d.name, revision: rev });
      if (alive.current) setSt({ r });
    } catch (e) { if (alive.current) setSt({ err: errText(e) }); }
    reading.current = false;
  };
  const r = st.r;
  return html`<div class="sv-act" style="justify-content:flex-start"><select class="lg-sel" data-hv-rev="" ref=${sel}>${revisions.map((x, i) => html`<option key=${x.revision} value=${x.revision}>revision ${x.revision}${i === 0 ? ' (current)' : ''} · ${x.status}</option>`)}</select>
        <button class="btn sm" data-hv-show="" disabled=${!!st.reading} onClick=${show}>${st.reading ? 'Reading…' : 'Show values'}</button></div>
      <p class="muted rv-small">Not loaded until you click: reads the user-supplied values of one revision (like <code>helm get values</code>); manifests are never read.</p>
      <div data-hv-out="">${r ? html`<div class="sv-act"><span class="muted rv-small">${r.chart} ${r.chartVersion}${r.appVersion ? ' · app ' + r.appVersion : ''} · revision ${r.revision} · ${r.status}</span><span class="spacer"></span>
              <button class="btn sm" data-hv-copy="" onClick=${() => { navigator.clipboard?.writeText(r.yaml); flashCopied(); }}>${copied ? 'Copied' : 'Copy'}</button><button class="btn sm" data-hv-hide="" onClick=${() => setSt({})}>Hide</button></div>
              ${r.empty ? html`<p class="muted">No user-supplied values: this revision uses the chart defaults.</p>` : html`<pre class="code yaml sv-pre" style="max-height:420px">${r.yaml}</pre>`}`
        : st.err != null ? warnLine(st.err) : null}</div>`;
}

function helmSummary(_, ctx) {
  const all = ctx.history || [];
  const h = all.slice(0, 10); // newest first; older revisions rarely matter and can number in the hundreds
  const cur = h[0] || {};
  const tone = (s) => (s === 'deployed' ? 'ok' : s === 'failed' ? 'bad' : /^pending/.test(s) ? 'warn' : '');
  const older = all.length - h.length;
  return html`
    ${facts([
      ['Status', pill(cur.status || '?', tone(cur.status))],
      ['Chart', ctx.chart || '–', ctx.chart ? `version ${ctx.chartVersion || '?'}${ctx.subcharts?.length ? ` · subcharts ${ctx.subcharts.join(', ')}` : ''}` : 'its resources carry no helm.sh/chart label'],
      ['Revision', String(cur.revision ?? '–'), plural(all.length, 'stored revision')],
      ['Updated', ago(cur.updated), cur.updated ? new Date(cur.updated).toLocaleString() : ''],
    ])}
    ${ctx.images?.length ? section('Images', html`<pre class="code">${ctx.images.join(', ')}</pre>`,
      html`<button class="btn sm" data-copy=${ctx.images.join(', ')}>Copy</button>`) : null}
    ${section('Values', h.length ? html`<${HelmValues} d=${ctx.d} revisions=${h} />` : html`<p class="muted">No revisions found.</p>`)}
    ${section(html`History <span class="muted">${older ? `latest ${h.length} of ${all.length}` : h.length}</span>`, html`<ol class="rv-timeline">${h.map((r, i) => html`<li class="${tone(r.status)} ${i === 0 ? 'current' : ''}" key=${r.revision}>
      <span class="node"></span><div class="rv-tl-main"><b>Revision ${r.revision}</b>${pill(r.status, tone(r.status))}${i === 0 ? html`<span class="muted">current</span>` : null}</div>
      <div class="muted rv-small">${new Date(r.updated).toLocaleString()} · ${ago(r.updated)} ago</div></li>`)}</ol>
      ${older ? html`<p class="muted rv-small">${plural(older, 'older revision')} not shown — see <code>helm history</code> in the Console tab.</p>` : null}`)}`;
}

const RENDERERS = {
  pods: podSummary, deployments: workloadSummary('deployments'), statefulsets: workloadSummary('statefulsets'), daemonsets: workloadSummary('daemonsets'),
  services: serviceSummary, ingresses: ingressSummary, pvcs: pvcSummary, pvs: pvSummary, nodes: nodeSummary,
  'cr:cert-manager.io/certificates': certSummary, helm: helmSummary, clusters: clusterSummary, cronjobs: cronSummary, secrets: secretSummary,
  'cr:gateway.networking.k8s.io/gateways': gatewaySummary,
  'cr:gateway.networking.k8s.io/httproutes': routeSummary, 'cr:gateway.networking.k8s.io/grpcroutes': routeSummary,
};

export const hasRichSummary = (kind) => kind in RENDERERS;

// Summary is the drawer's Summary tab for one object. The drawer re-renders it with fresh data on
// its refresh timer; the state below (an open Scale form, a revealed key) survives that.
function Summary({ kind, d, opts }) {
  const { row, events, open, showLogs, reload } = opts;
  // Re-render when the list of port forwards changes, so active forwards and their links show.
  const [, setForwardsSeen] = useState(0);
  useEffect(() => {
    const changed = () => setForwardsSeen((n) => n + 1);
    document.addEventListener('buddy:forwards', changed);
    return () => document.removeEventListener('buddy:forwards', changed);
  }, []);
  const [out, setOut] = useState(null); // under the action buttons: { scale, seq } for the form, or { msg }
  const [deleting, setDeleting] = useState(''); // '', 'busy' or 'done'
  const ctx = { d, row, events, showLogs, reload, actions: { out, setOut, deleting, setDeleting },
    pods: d.pods, services: d.services, backendPods: d.backendPods, secretSizes: d.secretSizes, history: d.history, clusterSummary: d.clusterSummary, images: d.images, chart: d.chart, chartVersion: d.chartVersion, subcharts: d.subcharts, podCount: d.podCount, disks: d.disks, base: { cluster: d.cluster, namespace: d.namespace || '' } };
  // Links to related objects carry data-open / data-open-pod / data-open-fwd; one handler here opens them.
  const click = (e) => {
    const a = e.target.closest?.('[data-open], [data-open-pod], [data-open-fwd]');
    if (!a || !e.currentTarget.contains(a)) return;
    if (a.dataset.open != null) {
      e.preventDefault();
      open(a.dataset.open, { cluster: d.cluster, namespace: a.dataset.ns ?? d.namespace ?? '', name: a.dataset.name });
    } else if (a.dataset.openPod != null) {
      open('pods', { cluster: d.cluster, namespace: a.dataset.podNs || d.namespace, name: a.dataset.openPod });
    } else {
      e.preventDefault();
      openForward(a.dataset.openFwd, a.href);
    }
  };
  return html`<div class="rv" onClick=${click}>${RENDERERS[kind](d.object || {}, ctx)}</div>`;
}

// renderSummary returns { html, bind } for the drawer. d is the /api/object response, events the
// warning events. html is a Preact tree for kinds with a summary, else the fallback string; the
// tree wires its own actions, so bind is null.
export function renderSummary(kind, d, { row, events, open, fallback, showLogs, reload }) {
  if (!RENDERERS[kind]) return { html: fallback, bind: null };
  const key = [d.cluster, d.namespace || '', kind, d.name].join('/');
  return { html: html`<${Summary} key=${key} kind=${kind} d=${d} opts=${{ row, events, open, showLogs, reload }} />`, bind: null };
}
