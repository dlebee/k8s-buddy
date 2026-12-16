// Exposure map: what each cluster exposes to the outside and where that traffic lands.
// Two views over one model: a zoomable "galaxy" of many clusters (canvas) and a left-to-right
// "flow" of a single cluster (SVG). Layers: entry point → ingress → service → workload → pod.
import { api } from '/static/common.js';
import { html, mount, unmount, useState, useLayoutEffect } from '/static/ui.js';

const LAYER = { cluster: 0, controller: 1, gateway: 1, lb: 1, nodeport: 1, ingress: 2, service: 3, workload: 4, pod: 5 };
const KLABEL = { cluster: 'Cluster', controller: 'Ingress controller', gateway: 'Gateway', lb: 'LoadBalancer service', nodeport: 'NodePort service', ingress: 'Ingress', service: 'Service', workload: 'Workload', pod: 'Pod', source: 'Traffic source' };
const DEPTHS = [['Entry', 1], ['Ingress', 2], ['Service', 3], ['Workload', 4], ['Pods', 5]];
const GCOL = { cluster: '#dfe6ff', controller: '#5b93ff', gateway: '#f472b6', lb: '#b08cff', nodeport: '#ffa94d', ingress: '#2dd4bf', service: '#8fa3bf', workload: '#34d399', pod: '#34d399' };
const HCOL = { ok: '#34d399', warn: '#fbbf24', bad: '#f87171', neutral: '#94a3b8' };
// Alert severities, as rings and badges on the map.
const SEV = { critical: '#f87171', warning: '#fbbf24', notice: '#60a5fa' };
const SEV_RANK = { critical: 3, warning: 2, notice: 1 };

// attachAlerts hangs pending alerts on the cluster and on the objects they name.
function attachAlerts(clusters, alerts) {
  const kindOf = (n) => n.kind === 'workload' ? n.wkind : n.kind === 'pod' ? 'Pod' : n.kind === 'ingress' ? n.rkind
    : n.kind === 'gateway' ? 'Gateway' : ['service', 'lb', 'nodeport'].includes(n.kind) || (n.kind === 'controller' && !n.pseudo) ? 'Service' : null;
  for (const c of clusters) {
    c.alerts = alerts.filter((a) => a.cluster === c.name && SEV_RANK[a.severity]);
    c.counts = { critical: 0, warning: 0, notice: 0 };
    for (const a of c.alerts) c.counts[a.severity]++;
    c.root.alerts = c.alerts;
    const byObj = new Map();
    for (const a of c.alerts) if (a.kind && a.name) {
      const k = `${a.kind}|${a.namespace || ''}|${a.name}`;
      if (!byObj.has(k)) byObj.set(k, []);
      byObj.get(k).push(a);
    }
    for (const n of c.nodes) {
      if (n.kind === 'cluster') continue;
      const k = kindOf(n);
      n.alerts = k ? byObj.get(`${k}|${n.ns || ''}|${n.name}`) || [] : [];
    }
    for (const n of c.nodes) n.asev = (n.alerts || []).reduce((m, a) => (SEV_RANK[a.severity] > (SEV_RANK[m] || 0) ? a.severity : m), '');
  }
}
// joinBr puts a line break between parts (text or Preact nodes).
const joinBr = (parts) => parts.flatMap((p, i) => (i ? [html`<br />`, p] : [p]));
const alertLines = (list, max = 4) => joinBr([
  ...list.slice().sort((a, b) => SEV_RANK[b.severity] - SEV_RANK[a.severity]).slice(0, max).map((a) => html`<span style=${`color:${SEV[a.severity]}`}>● ${a.title}</span>`),
  ...(list.length > max ? [html`<span style="opacity:.7">+${list.length - max} more</span>`] : []),
]);
const RING = [0, 190, 280, 365, 445, 515];
// Kind labels: an "ingress" node is an Ingress or a Gateway API route.
const kindLabel = (n) => n.kind === 'ingress' && n.rkind && n.rkind !== 'Ingress' ? n.rkind : n.pseudo && n.type === 'Gateway' ? 'Gateway (missing)' : KLABEL[n.kind];
const ROUTE_RES = { HTTPRoute: 'httproutes', GRPCRoute: 'grpcroutes', TLSRoute: 'tlsroutes', TCPRoute: 'tcproutes', UDPRoute: 'udproutes' };
const WORKLOAD_IDS = { Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets', Job: 'jobs', Pod: 'pods' };
const REFRESH_MS = 30000;
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));

function health(n) {
  if (n.kind === 'pod') return n.health === 'neutral' ? 'neutral' : n.ready ? 'ok' : n.health === 'bad' ? 'bad' : 'warn';
  if (n.kind === 'workload') return n.total === 0 || n.ready === 0 ? 'bad' : n.ready < n.total ? 'warn' : 'ok';
  return n.issue ? 'bad' : 'ok';
}
const colorOf = (n) => (n.kind === 'workload' || n.kind === 'pod') ? HCOL[health(n)] : GCOL[n.kind];
const cssColor = (n) => (n.kind === 'workload' || n.kind === 'pod') ? HCOL[health(n)] : `var(--k-${n.kind})`;
const label = (n) => n.kind === 'ingress' && n.hosts.length ? n.hosts[0] + (n.hosts.length > 1 ? ` +${n.hosts.length - 1}` : '') : n.name;

// routesOf lists an ingress's host/path rules with the service each lands on.
const routesOf = (ing) => ing.children.flatMap((s) => (s.routes || []).filter((r) => r.ing === ing.key).map((r) => ({ r: r.r, svc: s.name })));
const routeCount = (ing) => routesOf(ing).length;
const nk = (n) => n.ci + '|' + n.key; // node keys repeat across clusters

// wrap breaks a long name into lines at - . / _ boundaries (hard-splitting only when a part is too
// long); whatever doesn't fit in maxLines ends with an ellipsis.
function wrap(text, max, maxLines) {
  if (text.length <= max) return [text];
  const parts = text.split(/(?<=[-./_:])/).flatMap((p) => p.length > max ? p.match(new RegExp(`.{1,${max}}`, 'g')) : [p]);
  const lines = [''];
  for (const p of parts) {
    if ((lines.at(-1) + p).length > max && lines.at(-1)) lines.push('');
    lines[lines.length - 1] += p;
  }
  if (lines.length > maxLines) { lines.length = maxLines; lines[maxLines - 1] = lines[maxLines - 1].slice(0, max - 1) + '…'; }
  return lines;
}

// ---------- model ----------
function buildCluster(c, ci) {
  const nodes = new Map(), edges = [];
  const add = (key, o) => { let n = nodes.get(key); if (!n) { n = { key, ci, children: [], parents: [], ...o }; nodes.set(key, n); } return n; };
  const link = (a, b) => { if (a.children.includes(b)) return; a.children.push(b); b.parents.push(a); edges.push({ a, b }); };
  const root = add('root', { kind: 'cluster', name: c.cluster, status: c.status, error: c.error, pods: c.pods });
  // A workload reached by several services (one LB per StatefulSet pod, say) collects the union of
  // their pods; each service remembers which of those pods it actually selects.
  const wl = (ns, w, via) => {
    const key = `w:${ns}/${w.kind}/${w.name}`;
    const n = add(key, { kind: 'workload', name: w.name, ns, wkind: w.kind, total: 0, ready: 0 });
    via.sel ??= new Set();
    for (const p of w.pods || []) {
      const pk = `p:${ns}/${p.name}`, fresh = !nodes.has(pk);
      const pn = add(pk, { kind: 'pod', name: p.name, ns, status: p.status, health: p.health, ready: p.ready, restarts: p.restarts, node: p.node, ip: p.ip });
      via.sel.add(pn);
      if (fresh) { link(n, pn); n.total++; if (p.ready) n.ready++; }
    }
    return n;
  };
  const sum = (ws, k) => ws.reduce((s, w) => s + w[k], 0);
  for (const e of c.entries) {
    const pseudo = e.kind === 'class';
    const en = add(`e:${e.kind}:${e.namespace}/${e.name}`, {
      kind: pseudo ? 'controller' : e.kind, pseudo, name: pseudo && e.type !== 'Gateway' ? `class ${e.name}` : e.name, ns: e.namespace, type: e.type,
      ports: e.ports, ip: e.addresses, internal: e.internal, ctrl: e.controller, total: sum(e.workloads, 'total'), ready: sum(e.workloads, 'ready'),
    });
    if (e.problem) en.issue = e.problem;
    if (pseudo) { if (e.type !== 'Gateway') en.note = 'Controller not exposed by a LoadBalancer or NodePort service in this cluster'; }
    else if (e.kind === 'gateway') { if (!e.workloads.length && !en.issue) en.note = 'No data-plane pods found for this Gateway (its Service carries no known gateway label)'; }
    else if (!e.workloads.length) { en.issue = 'No pods behind this service'; en.dangling = true; }
    else if (e.type === 'LoadBalancer' && !e.addresses.length) en.issue = 'LoadBalancer has no external address yet';
    link(root, en);
    for (const w of e.workloads) link(en, wl(e.namespace, w, en));
    for (const i of e.ingresses) {
      const rkind = i.kind || 'Ingress';
      const ig = add(`i:${rkind}:${i.namespace}/${i.name}`, { kind: 'ingress', rkind, name: i.name, ns: i.namespace, cls: i.class, tls: i.tls, hosts: i.hosts });
      if (i.problem) ig.issue = i.problem;
      link(en, ig);
      for (const s of i.services) {
        const sv = add(`s:${s.namespace}/${s.name}`, { kind: 'service', name: s.name, ns: s.namespace, type: s.type, ports: s.ports, routes: [] });
        sv.routes.push(...s.routes.map((r) => ({ r, ing: ig.key, ingName: i.name })));
        if (s.missing) { sv.issue = 'Backend service not found'; sv.dangling = true; }
        else if (!s.workloads.length) { sv.issue = 'No pods match this service selector'; sv.dangling = true; }
        link(ig, sv);
        for (const w of s.workloads) link(sv, wl(s.namespace, w, sv));
      }
    }
  }
  const list = [...nodes.values()];
  const count = (k) => list.filter((n) => n.kind === k).length;
  const stats = {
    entries: list.filter((n) => LAYER[n.kind] === 1).length, ctrl: list.filter((n) => n.kind === 'controller' && !n.pseudo).length,
    gw: count('gateway'), lb: count('lb'), np: count('nodeport'), ing: count('ingress'), svc: count('service'), wl: count('workload'), pods: count('pod'),
    issues: list.filter((n) => n.kind !== 'pod' && n.kind !== 'cluster' && health(n) !== 'ok').length,
    hosts: new Set(list.filter((n) => n.kind === 'ingress').flatMap((n) => n.hosts)).size,
  };
  return { name: c.cluster, family: 'all', status: c.status, root, nodes: list, edges, stats }; // one field; never grouped by name
}

function layoutGalaxy(clusters) {
  for (const c of clusters) {
    const leaves = (n) => { n.tkids = n.children.filter((k) => k.parents[0] === n); n.leaves = n.tkids.length ? n.tkids.reduce((s, k) => s + leaves(k), 0) : 1; return n.leaves; };
    leaves(c.root);
    // Grow a busy galaxy so neighbours on its inner ring and its outer leaves keep some room.
    const entries = c.root.tkids.length, arc = (r, n, gap) => n * gap / (2 * Math.PI * r);
    c.f = Math.max(1, Math.sqrt(c.root.leaves / 40), arc(RING[1], entries, 34), arc(RING[5], c.root.leaves, 26));
    c.R = RING[5] * c.f + 40;
    const place = (n, a0, a1) => {
      n.ang = (a0 + a1) / 2; n.span = a1 - a0;
      const r = RING[LAYER[n.kind]] * c.f;
      n.lx = Math.cos(n.ang) * r; n.ly = Math.sin(n.ang) * r;
      // At the top, damp big subtrees so a fan of single-service entry points isn't squeezed into a sliver.
      const w = (k) => n.kind === 'cluster' ? Math.pow(k.leaves, .75) : k.leaves, tot = n.tkids.reduce((t, k) => t + w(k), 0);
      let a = a0;
      for (const k of n.tkids) { const s = (a1 - a0) * w(k) / tot; place(k, a, a + s); a += s; }
    };
    place(c.root, -Math.PI / 2, Math.PI * 1.5);
  }
  const pack = (items, gap) => {
    const placed = [];
    for (const it of items) {
      if (!placed.length) { it.x = 0; it.y = 0; placed.push(it); continue; }
      for (let i = 1; ; i++) {
        const a = i * 0.37, d = i * 6, x = Math.cos(a) * d, y = Math.sin(a) * d;
        if (placed.every((p) => Math.hypot(p.x - x, p.y - y) >= p.r + it.r + gap)) { it.x = x; it.y = y; placed.push(it); break; }
      }
    }
    return placed.length ? Math.max(...placed.map((p) => Math.hypot(p.x, p.y) + p.r)) : 0;
  };
  const families = [...new Set(clusters.map((c) => c.family))].map((f) => ({ name: f, cl: clusters.filter((c) => c.family === f).sort((a, b) => b.R - a.R) }));
  for (const fam of families) { fam.items = fam.cl.map((c) => ({ c, r: c.R })); fam.r = pack(fam.items, 230); }
  families.sort((a, b) => b.r - a.r);
  pack(families, 700);
  for (const fam of families) for (const it of fam.items) { it.c.x = fam.x + it.x; it.c.y = fam.y + it.y; }
  const base = { cluster: 16, controller: 9, lb: 6.5, nodeport: 6.5, ingress: 5.5, service: 4.2, workload: 4, pod: 2.6 };
  for (const c of clusters) for (const n of c.nodes) {
    n.x = c.x + n.lx; n.y = c.y + n.ly;
    n.wr = base[n.kind] * Math.sqrt(c.f) + (n.kind === 'workload' ? Math.min(4, Math.sqrt(n.total)) : 0);
  }
  return families;
}

// ---------- page ----------
// The page is a Preact tree rendered into root by draw(). The galaxy is still painted on a canvas
// every animation frame and both views pan and zoom without a re-render (the canvas and the flow's
// transform group are elements Preact never changes); everything else (the bar, the flow's cards and
// edges, the side panel, the legends, the tooltip) is redrawn from S whenever it changes.
export function mountExposure(root, { clusters: scoped, params, onState, openResource }) {
  const S = {
    view: params.get('v') === 'flow' ? 'flow' : 'galaxy', depth: clamp(+params.get('d') || 4, 1, 5), lanes: new Set((params.get('open') || '').split(',').filter(Boolean)), lanesInit: params.has('open'),
    sel: null, related: null, collapsed: new Set(), expanded: new Set(), data: [], clusters: [], families: [], loaded: false,
    summary: '', gnote: 'Loading exposure…', gnoteHidden: false, flowOn: false, flowBuilt: false,
  };
  let destroyed = false, timer = null, loadSeq = 0;
  const cleanups = [];
  const on = (target, ev, fn, opts) => { target.addEventListener(ev, fn, opts); cleanups.push(() => target.removeEventListener(ev, fn, opts)); };

  // The tooltip lives on <body> so it can float over the whole page; it's a small Preact root of its own.
  const tip = document.createElement('div');
  tip.className = 'xp-tip';
  document.body.appendChild(tip);
  cleanups.push(() => { unmount(tip); tip.remove(); });

  const saveState = () => onState?.({ v: S.view === 'flow' ? 'flow' : '', d: S.depth === 4 ? '' : String(S.depth), open: S.view === 'flow' ? [...S.lanes].join(',') : '' });
  const allNodes = () => S.clusters.flatMap((c) => c.nodes);

  // A pod shows when the depth reaches pods, or its workload is expanded or selected.
  function visible(n) {
    if (n.kind !== 'pod') return LAYER[n.kind] <= S.depth;
    if (S.depth >= 5) return true;
    const w = n.parents[0];
    return S.expanded.has(nk(w)) || S.sel === w || S.sel === n;
  }

  function relatedSet(n) {
    const s = new Set([n]);
    const up = (x) => x.parents.forEach((p) => {
      if (s.has(p)) return;
      if (x.kind === 'pod' && p.kind !== 'workload' && p.sel && !p.sel.has(x)) return;
      s.add(p); up(p);
    });
    // Below a service only the pods it selects count, not every pod of a shared workload.
    const down = (x, sel) => x.children.forEach((k) => {
      if (s.has(k) || (k.kind === 'pod' && sel && !sel.has(k))) return;
      s.add(k); down(k, k.sel || sel);
    });
    if (n.kind === 'pod') {
      // a pod's path up: its workload, and only the services that select it
      const w = n.parents[0];
      if (w) { s.add(w); w.parents.forEach((p) => { if (!p.sel || p.sel.has(n)) { s.add(p); up(p); } }); }
    } else up(n);
    down(n, n.sel);
    return s;
  }

  function select(n, opts = {}) {
    S.sel = n; S.related = n ? relatedSet(n) : null;
    if (n && n.kind === 'pod' && S.depth < 4) setDepth(4, false);
    else if (n && n.kind !== 'pod' && LAYER[n.kind] > S.depth) setDepth(LAYER[n.kind], false);
    if (S.view === 'flow') {
      if (n && !S.lanes.has(S.clusters[n.ci].name)) { S.lanes.add(S.clusters[n.ci].name); saveState(); }
      buildFlow(false);
      if (opts.reveal && n) flowReveal(n);
    } else {
      draw();
      if (opts.fly && n) flyTo(n);
      gDirty();
    }
  }

  // ---------- data ----------
  async function load() {
    const seq = ++loadSeq;
    let data, alerts;
    try {
      [data, alerts] = await Promise.all([
        api('/api/exposure?' + new URLSearchParams({ cluster: scoped.join(',') })),
        api('/api/alerts?' + new URLSearchParams({ scope: 'pending', limit: '3000', cluster: scoped.join(',') })).catch(() => []),
      ]);
    } catch (e) {
      if (!destroyed && seq === loadSeq) { S.gnote = 'Could not load exposure: ' + e.message; draw(); }
      return;
    }
    // A refresh that was overtaken by a newer one, or that lands after the page closed, is dropped.
    if (destroyed || seq !== loadSeq) return;
    const selKey = S.sel && [S.clusters[S.sel.ci]?.name, S.sel.key];
    S.data = data.filter((c) => !scoped.length || scoped.includes(c.cluster)).sort((a, b) => a.cluster.localeCompare(b.cluster));
    S.clusters = S.data.map(buildCluster);
    attachAlerts(S.clusters, alerts || []);
    S.families = layoutGalaxy(S.clusters);
    const tot = S.clusters.reduce((a, c) => { for (const k in c.stats) a[k] = (a[k] || 0) + c.stats[k]; return a; }, {});
    const waiting = S.clusters.filter((c) => c.status !== 'ok').length;
    S.summary = S.clusters.length ? `${S.clusters.length} clusters · ${tot.entries} entry points · ${tot.ing} ingresses · ${tot.hosts} hosts · ${tot.pods} exposed pods${waiting ? ` · ${waiting} not synced yet` : ''}` : '';
    if (!S.lanesInit) { // first load: open every lane for a small selection, else just the first that exposes something
      S.lanesInit = true;
      const exposing = S.clusters.filter((c) => c.stats.entries);
      (S.clusters.length <= 3 ? exposing : exposing.slice(0, 1)).forEach((c) => S.lanes.add(c.name));
    }
    S.gnoteHidden = !!S.clusters.length;
    S.gnote = 'No connected clusters in this selection yet.';
    if (selKey) {
      const ci = S.clusters.findIndex((c) => c.name === selKey[0]);
      const n = ci >= 0 && S.clusters[ci].nodes.find((x) => x.key === selKey[1]);
      S.sel = n || null; S.related = n ? relatedSet(n) : null;
    }
    const fitF = S.view === 'flow' && !S.flowBuilt;
    if (S.view === 'flow') S.flowOn = true;
    draw();
    if (!S.loaded) { S.loaded = true; resize(); vw = fitAllView(); }
    if (fitF) fitFlow();
    gDirty();
  }

  // ---------- galaxy ----------
  let W = 0, H = 0, DPR = 1, vw = { k: .05, x: 0, y: 0 }, anim = null, dirty = true;
  let gEl = null, cv = null, ctx = null; // set after the first draw
  const stars = Array.from({ length: 380 }, () => ({ x: Math.random(), y: Math.random(), r: Math.random() * 1.1 + .2, a: Math.random() * .6 + .15, p: Math.random() * .04 + .005 }));
  const gDirty = () => { dirty = true; };
  function resize() {
    const r = cv.getBoundingClientRect();
    if (!r.width) return;
    W = r.width; H = r.height; DPR = devicePixelRatio || 1; cv.width = W * DPR; cv.height = H * DPR; gDirty();
  }
  const toS = (x, y) => [x * vw.k + vw.x, y * vw.k + vw.y];
  const fitBox = (x0, y0, x1, y1, pad = 60) => { const k = Math.min((W - pad * 2) / (x1 - x0 || 1), (H - pad * 2) / (y1 - y0 || 1)); return { k, x: W / 2 - (x0 + x1) / 2 * k, y: H / 2 - (y0 + y1) / 2 * k }; };
  function fitAllView() {
    if (!S.clusters.length || !W) return { k: .05, x: W / 2, y: H / 2 };
    const b = S.clusters.map((c) => [c.x - c.R, c.y - c.R, c.x + c.R, c.y + c.R]);
    const v = fitBox(Math.min(...b.map((a) => a[0])), Math.min(...b.map((a) => a[1])), Math.max(...b.map((a) => a[2])), Math.max(...b.map((a) => a[3])));
    return { ...v, k: Math.min(v.k, 1.2) };
  }
  function animateTo(t, ms = 650) {
    const s = { ...vw }, t0 = performance.now();
    anim = (now) => {
      let p = Math.min(1, (now - t0) / ms);
      p = p < .5 ? 4 * p * p * p : 1 - Math.pow(-2 * p + 2, 3) / 2;
      const k = Math.exp(Math.log(s.k) + (Math.log(t.k) - Math.log(s.k)) * p);
      const sc = [(W / 2 - s.x) / s.k, (H / 2 - s.y) / s.k], tc = [(W / 2 - t.x) / t.k, (H / 2 - t.y) / t.k];
      const cx = sc[0] + (tc[0] - sc[0]) * p, cy = sc[1] + (tc[1] - sc[1]) * p;
      vw = { k, x: W / 2 - cx * k, y: H / 2 - cy * k }; gDirty();
      if (p >= 1) anim = null;
    };
  }
  function flyTo(n) {
    const c = S.clusters[n.ci];
    if (n.kind === 'cluster') { animateTo(fitBox(c.x - c.R, c.y - c.R, c.x + c.R, c.y + c.R, 40)); return; }
    const xs = [...(S.related || [n])].filter((m) => m.kind !== 'cluster' && visible(m));
    const pad = 40;
    let b = fitBox(Math.min(...xs.map((m) => m.x)) - pad, Math.min(...xs.map((m) => m.y)) - pad, Math.max(...xs.map((m) => m.x)) + pad, Math.max(...xs.map((m) => m.y)) + pad, 80);
    if (b.k > 4) b = { k: 4, x: W / 2 - n.x * 4, y: H / 2 - n.y * 4 };
    animateTo(b);
  }

  function drawGalaxy() {
    ctx.setTransform(DPR, 0, 0, DPR, 0, 0);
    ctx.fillStyle = '#060913'; ctx.fillRect(0, 0, W, H);
    for (const s of stars) {
      const x = ((s.x * W + vw.x * s.p) % W + W) % W, y = ((s.y * H + vw.y * s.p) % H + H) % H;
      ctx.globalAlpha = s.a; ctx.fillStyle = '#b8c4ff'; ctx.fillRect(x, y, s.r, s.r);
    }
    ctx.globalAlpha = 1;
    const k = vw.k, rel = S.related;
    const boxes = []; // label collision avoidance: busier galaxies claim space first
    const fits = (x, y, w, h) => { if (boxes.some((b) => x < b[0] + b[2] && x + w > b[0] && y < b[1] + b[3] && y + h > b[1])) return false; boxes.push([x, y, w, h]); return true; };
    const famA = clamp((0.16 - k) / 0.06, 0, 1);
    if (famA > 0 && S.families.length > 1) {
      ctx.font = '600 13px -apple-system,"Segoe UI",sans-serif'; ctx.textAlign = 'center';
      for (const f of S.families) { const [x, y] = toS(f.x, f.y - f.r - 90); ctx.fillStyle = `rgba(160,180,255,${.55 * famA})`; ctx.fillText(`${f.name.toUpperCase()} · ${f.cl.length} cluster${f.cl.length > 1 ? 's' : ''}`, x, y); }
    }
    const order = [...S.clusters].sort((a, b) => b.stats.entries + b.stats.ing - a.stats.entries - a.stats.ing);
    for (const c of order) {
      const [cx, cy] = toS(c.x, c.y), sr = c.R * k;
      if (cx + sr < -50 || cx - sr > W + 50 || cy + sr < -50 || cy - sr > H + 50) continue;
      const dimC = rel && !rel.has(c.root) ? .25 : 1;
      const glowA = clamp(1 - (sr - 60) / 260, .12, 1) * dimC * (c.status === 'ok' ? 1 : .35);
      const g = ctx.createRadialGradient(cx, cy, 0, cx, cy, sr * 1.05);
      g.addColorStop(0, `rgba(140,165,255,${.42 * glowA})`); g.addColorStop(.35, `rgba(110,90,220,${.16 * glowA})`); g.addColorStop(1, 'rgba(60,40,140,0)');
      ctx.fillStyle = g; ctx.beginPath(); ctx.arc(cx, cy, sr * 1.05, 0, Math.PI * 2); ctx.fill();
      if (sr > 70) {
        ctx.lineWidth = 1;
        for (let L = 1; L <= Math.min(S.depth, 5); L++) { ctx.strokeStyle = `rgba(150,170,255,${.07 * dimC})`; ctx.beginPath(); ctx.arc(cx, cy, RING[L] * c.f * k, 0, Math.PI * 2); ctx.stroke(); }
      }
      const eA = clamp((sr - 50) / 150, 0, 1);
      if (eA > 0) {
        for (const e of c.edges) {
          if (!visible(e.b) || !visible(e.a) && e.a.kind !== 'cluster') continue;
          const hot = rel && rel.has(e.a) && rel.has(e.b), tree = e.b.parents[0] === e.a;
          const a = rel ? (hot ? .9 : .05) : (tree ? .28 : .16);
          const [x1, y1] = toS(e.a.x, e.a.y), [x2, y2] = toS(e.b.x, e.b.y);
          const dang = e.b.dangling, da = rel ? (hot ? 1 : .12) : .75;
          ctx.strokeStyle = dang ? `rgba(248,113,113,${da * eA})` : hot ? `rgba(160,190,255,${a * eA})` : `rgba(130,150,220,${a * eA})`;
          ctx.lineWidth = hot || dang ? 1.6 : 1;
          ctx.setLineDash(tree ? [] : [3, 4]);
          ctx.beginPath(); ctx.moveTo(x1, y1);
          if (e.a.kind === 'cluster') ctx.lineTo(x2, y2);
          else { const mx = (x1 + x2) / 2, my = (y1 + y2) / 2; ctx.quadraticCurveTo(mx + (cx - mx) * .12, my + (cy - my) * .12, x2, y2); }
          ctx.stroke();
        }
        // Dangling services: a red stub reaching out toward the workloads that aren't there.
        if (S.depth >= 4) for (const n of c.nodes) {
          if (!n.dangling || !visible(n)) continue;
          const lit = !rel || rel.has(n), r0 = RING[LAYER[n.kind]] * c.f, r1 = r0 + (RING[4] * c.f - r0) * .7;
          const [x1, y1] = toS(n.x, n.y), [x2, y2] = toS(c.x + Math.cos(n.ang) * r1, c.y + Math.sin(n.ang) * r1);
          ctx.strokeStyle = `rgba(248,113,113,${(lit ? .85 : .12) * eA})`; ctx.lineWidth = 1.6; ctx.setLineDash([4, 3]);
          ctx.beginPath(); ctx.moveTo(x1, y1); ctx.lineTo(x2, y2); ctx.stroke();
          ctx.setLineDash([]);
          const s = clamp(3 * Math.sqrt(k * c.f), 1.5, 5);
          ctx.beginPath(); ctx.moveTo(x2 - s, y2 - s); ctx.lineTo(x2 + s, y2 + s); ctx.moveTo(x2 + s, y2 - s); ctx.lineTo(x2 - s, y2 + s); ctx.stroke();
        }
        ctx.setLineDash([]);
      }
      for (const n of c.nodes) {
        if (!visible(n)) continue;
        const [x, y] = toS(n.x, n.y), r = clamp(n.wr * k, n.kind === 'cluster' ? 2.2 : .9, 26);
        const lit = !rel || rel.has(n);
        ctx.globalAlpha = (lit ? 1 : .14) * (n.kind === 'cluster' ? 1 : clamp(.35 + sr / 200, .35, 1));
        const col = colorOf(n);
        if (r > 3) { ctx.shadowColor = col; ctx.shadowBlur = Math.min(14, r * 1.6); }
        ctx.fillStyle = col; ctx.beginPath(); ctx.arc(x, y, r, 0, Math.PI * 2);
        if (n.pseudo) { ctx.lineWidth = 2; ctx.strokeStyle = col; ctx.fillStyle = 'rgba(6,9,19,.9)'; ctx.fill(); ctx.stroke(); } else ctx.fill();
        ctx.shadowBlur = 0;
        if (r > 5 && n.kind !== 'workload' && n.kind !== 'pod' && n.issue) { ctx.strokeStyle = HCOL.bad; ctx.lineWidth = 2; ctx.beginPath(); ctx.arc(x, y, r + 3, 0, Math.PI * 2); ctx.stroke(); }
        if (n.asev && n.kind !== 'cluster' && r > 1.5) { // alert on this object: a ring in its severity colour
          ctx.strokeStyle = SEV[n.asev]; ctx.lineWidth = n.asev === 'critical' ? 2.5 : 2;
          if (n.asev === 'critical') { ctx.shadowColor = SEV.critical; ctx.shadowBlur = 10; }
          ctx.setLineDash(n.asev === 'notice' ? [3, 3] : []);
          ctx.beginPath(); ctx.arc(x, y, r + (n.issue ? 6.5 : 3.5), 0, Math.PI * 2); ctx.stroke();
          ctx.setLineDash([]); ctx.shadowBlur = 0;
        }
        if (n.kind === 'cluster' && c.alerts?.length) { // cluster badge: worst severity and the count, readable from far out
          const worst = c.counts.critical ? 'critical' : c.counts.warning ? 'warning' : 'notice';
          const br = clamp(r * .45, 5, 9), bx = x + r * .75, by = y - r * .75;
          ctx.globalAlpha = 1; ctx.fillStyle = SEV[worst]; ctx.beginPath(); ctx.arc(bx, by, br + (sr > 30 ? 3 : 0), 0, Math.PI * 2); ctx.fill();
          if (sr > 30) { ctx.fillStyle = '#060913'; ctx.font = '700 10px -apple-system,"Segoe UI",sans-serif'; ctx.textAlign = 'center'; ctx.fillText(String(c.alerts.length), bx, by + 3.5); }
        }
        if (n.kind === 'workload' && r > 4 && n.total > 1) {
          ctx.strokeStyle = 'rgba(6,9,19,.9)'; ctx.lineWidth = 1.5;
          for (let i = 0; i < n.total; i++) { const a0 = -Math.PI / 2 + i * 2 * Math.PI / n.total; ctx.beginPath(); ctx.moveTo(x, y); ctx.lineTo(x + Math.cos(a0) * r, y + Math.sin(a0) * r); ctx.stroke(); }
        }
        if (S.sel === n) { ctx.strokeStyle = '#fff'; ctx.lineWidth = 2; ctx.beginPath(); ctx.arc(x, y, r + (n.asev ? (n.issue ? 10 : 7) : 4), 0, Math.PI * 2); ctx.stroke(); }
        if (!lit) { ctx.globalAlpha = 1; continue; }
        if (n.kind === 'cluster') {
          if (sr <= 8) { ctx.globalAlpha = 1; continue; }
          ctx.textAlign = 'center'; ctx.font = `600 ${clamp(sr / 14, 11, 15)}px -apple-system,"Segoe UI",sans-serif`; ctx.fillStyle = '#eef2ff';
          const ly = sr < 70 ? cy + sr * .55 + 12 : cy + r + 16;
          const nm = c.name.replace(/-cluster$/, ''), tw = ctx.measureText(nm).width;
          const issues = c.stats.issues;
          const counts = c.counts || {};
          const sevParts = ['critical', 'warning', 'notice'].filter((sv) => counts[sv]).map((sv) => [sv, `${counts[sv]} ${sv}${counts[sv] > 1 && sv !== 'critical' ? 's' : ''}`]);
          const full = sr > 22 && fits(cx - Math.max(tw, 170) / 2, ly - 12, Math.max(tw, 170), 32 + (issues ? 14 : 0) + (sevParts.length ? 14 : 0));
          if (!full && !fits(cx - tw / 2, ly - 12, tw, 16)) { ctx.globalAlpha = 1; continue; }
          ctx.fillText(nm, cx, ly);
          if (full) {
            ctx.font = '11px -apple-system,"Segoe UI",sans-serif'; ctx.fillStyle = '#93a3d6';
            ctx.fillText(c.status === 'ok' ? `${c.stats.entries} entry · ${c.stats.ing} ing · ${c.stats.pods} pods` : c.status === 'error' ? 'unreachable' : 'syncing…', cx, ly + 14);
            let line = ly + 28;
            if (sevParts.length) { // "1 critical · 3 warnings · 2 notices", each in its colour
              const sep = ' · ', widths = sevParts.map(([, t]) => ctx.measureText(t).width), sw = ctx.measureText(sep).width;
              let x0 = cx - (widths.reduce((a, b) => a + b, 0) + sw * (sevParts.length - 1)) / 2;
              ctx.textAlign = 'left';
              sevParts.forEach(([sv, t], i) => { ctx.fillStyle = SEV[sv]; ctx.fillText(t, x0, line); x0 += widths[i]; if (i < sevParts.length - 1) { ctx.fillStyle = '#6f7ca8'; ctx.fillText(sep, x0, line); x0 += sw; } });
              ctx.textAlign = 'center'; line += 14;
            }
            if (issues) { ctx.fillStyle = '#f87171'; ctx.fillText(`● ${issues} exposure issue${issues > 1 ? 's' : ''}`, cx, line); }
          }
        } else if (S.sel === n || (sr > 120 && n.span * RING[LAYER[n.kind]] * c.f * k >= 12.5) || (n.kind === 'pod' && r >= 2.5 && n.span * RING[5] * c.f * k >= 11)) {
          const right = Math.cos(n.ang) >= 0;
          ctx.textAlign = right ? 'left' : 'right';
          ctx.font = (LAYER[n.kind] === 1 ? '600 ' : '') + '11px -apple-system,"Segoe UI",sans-serif';
          ctx.fillStyle = LAYER[n.kind] === 1 ? '#e6ebff' : '#b9c3e0';
          let t = label(n);
          if (n.kind === 'workload') t += `  ${n.ready}/${n.total}`;
          if (n.kind === 'pod' && n.status !== 'Running') t += `  ${n.status}`;
          const lines = wrap(t, 30, 2);
          const tw = Math.max(...lines.map((l) => ctx.measureText(l).width)), tx = x + (right ? r + 5 : -r - 5);
          const ty = y + 3.5 - (lines.length - 1) * 6.5;
          if (S.sel === n || fits(right ? tx : tx - tw, ty - 9.5, tw, lines.length * 13)) lines.forEach((l, i) => ctx.fillText(l, tx, ty + i * 13));
        }
        ctx.globalAlpha = 1;
      }
    }
    // The breadcrumb follows the zoom; it only re-renders when what it says changes.
    const focus = S.sel ? S.clusters[S.sel.ci] : nearestCluster();
    setCrumb({
      focus: focus && vw.k > .12 ? S.clusters.indexOf(focus) : -1, focusName: focus?.name || '',
      selName: S.sel && S.sel.kind !== 'cluster' ? S.sel.name : '', pct: Math.round(vw.k * 100),
    });
  }
  function nearestCluster() {
    const cx = (W / 2 - vw.x) / vw.k, cy = (H / 2 - vw.y) / vw.k;
    let best = null, bd = Infinity;
    for (const c of S.clusters) { const d = Math.hypot(c.x - cx, c.y - cy) - c.R; if (d < bd) { bd = d; best = c; } }
    return bd < 0 ? best : null;
  }
  function loop(now) {
    if (destroyed) return;
    if (anim) anim(now);
    if (dirty && S.view === 'galaxy' && W) { dirty = false; drawGalaxy(); }
    requestAnimationFrame(loop);
  }
  function hit(mx, my) {
    let best = null, bd = Infinity;
    for (const n of allNodes()) {
      if (!visible(n)) continue;
      const [x, y] = toS(n.x, n.y), r = Math.max(n.wr * vw.k, n.kind === 'cluster' ? 10 : 3) + 4;
      const d = Math.hypot(x - mx, y - my);
      if (d < r && d < bd) { bd = d; best = n; }
    }
    if (!best && vw.k < .25) for (const c of S.clusters) { const [x, y] = toS(c.x, c.y); if (Math.hypot(x - mx, y - my) < c.R * vw.k * .8) return c.root; }
    return best;
  }
  const zoomAt = (mx, my, f) => { const k = clamp(vw.k * f, .01, 8); const wx = (mx - vw.x) / vw.k, wy = (my - vw.y) / vw.k; vw = { k, x: mx - wx * k, y: my - wy * k }; gDirty(); };
  // Mouse wheels zoom; trackpads pan with two fingers and zoom with a pinch. Chrome and most other
  // browsers send a pinch as ctrl+wheel; Safari and the Mac app's web view send gesture events
  // (pinch() below). While one of those is under way, ctrl+wheel is ignored so a pinch never zooms twice.
  let pinching = false;
  function wheel(e, zoomFn, panFn) {
    e.preventDefault();
    if (pinching && e.ctrlKey) return;
    const r = e.currentTarget.getBoundingClientRect();
    const mouseWheel = e.deltaMode === 1 || (e.deltaX === 0 && Math.abs(e.deltaY) >= 40 && Number.isInteger(e.deltaY));
    if (e.ctrlKey || mouseWheel) zoomFn(e.clientX - r.left, e.clientY - r.top, Math.exp(-e.deltaY * (e.ctrlKey ? .012 : .0022)));
    else panFn(-e.deltaX, -e.deltaY);
  }
  // pinch zooms el around the fingers on WebKit's gesture events, by how much the pinch grew since the
  // last event. preventDefault stops the page itself from magnifying.
  function pinch(el, zoomFn, before) {
    let last = 1;
    const at = (e) => { const r = el.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    on(el, 'gesturestart', (e) => { e.preventDefault(); pinching = true; last = 1; before?.(); }, { passive: false });
    on(el, 'gesturechange', (e) => { e.preventDefault(); if (!(e.scale > 0)) return; zoomFn(...at(e), e.scale / last); last = e.scale; }, { passive: false });
    on(el, 'gestureend', (e) => { e.preventDefault(); pinching = false; last = 1; }, { passive: false });
  }
  // The canvas pointer handlers. The "drag" class is set directly on the view: Preact never changes
  // that element's class while a drag can be under way (only switching views does).
  let gdrag = null;
  const gPointerDown = (e) => { anim = null; gdrag = { x: e.clientX, y: e.clientY, vx: vw.x, vy: vw.y, moved: false }; cv.setPointerCapture(e.pointerId); };
  const gPointerMove = (e) => {
    const r = cv.getBoundingClientRect();
    if (gdrag) {
      const dx = e.clientX - gdrag.x, dy = e.clientY - gdrag.y;
      if (Math.abs(dx) + Math.abs(dy) > 4) { gdrag.moved = true; gEl.classList.add('drag'); }
      if (gdrag.moved) { vw.x = gdrag.vx + dx; vw.y = gdrag.vy + dy; gDirty(); hideTip(); return; }
    }
    const n = hit(e.clientX - r.left, e.clientY - r.top);
    cv.style.cursor = n ? 'pointer' : '';
    n ? showTip(n, e.clientX, e.clientY) : hideTip();
  };
  const gPointerUp = (e) => {
    gEl.classList.remove('drag');
    if (gdrag && !gdrag.moved) {
      const r = cv.getBoundingClientRect(), n = hit(e.clientX - r.left, e.clientY - r.top);
      select(n, { fly: !!n && n.kind === 'cluster' && vw.k < .25 });
    }
    gdrag = null;
  };
  const gDblClick = (e) => { const r = cv.getBoundingClientRect(), n = hit(e.clientX - r.left, e.clientY - r.top); if (n) select(n, { fly: true }); else zoomAt(e.clientX - r.left, e.clientY - r.top, 2); };

  // Breadcrumb: its own small component, so the per-frame zoom readout doesn't redraw the page.
  let crumb = null, crumbKey = '', crumbSet = null;
  function setCrumb(c) {
    const key = JSON.stringify(c);
    if (key === crumbKey) return;
    crumbKey = key; crumb = c;
    crumbSet?.(c);
  }
  function Crumb() {
    const [c, set] = useState(crumb);
    useLayoutEffect(() => { crumbSet = set; set(crumb); return () => { crumbSet = null; }; }, []);
    if (!c) return html`<div class="xp-crumb" data-role="crumb"></div>`;
    return html`<div class="xp-crumb" data-role="crumb"><a data-c="all" onClick=${() => { select(null); animateTo(fitAllView()); }}>All clusters</a>${c.focus >= 0 ? html` › <a data-c=${c.focus} onClick=${() => { const cl = S.clusters[c.focus]; if (cl) select(cl.root, { fly: true }); }}>${c.focusName}</a>` : ''}${c.selName ? ` › ${c.selName}` : ''}<span style="color:#6f7ca8"> · ${c.pct}%</span></div>`;
  }

  // ---------- tooltip ----------
  function summary(n) {
    switch (n.kind) {
      case 'cluster': {
        const s = S.clusters[n.ci].stats;
        if (n.status !== 'ok') return n.status === 'error' ? `unreachable${n.error ? ': ' + n.error.slice(0, 120) : ''}` : 'still syncing';
        return joinBr([`${s.ctrl} controller${s.gw ? ` · ${s.gw} gateway` : ''} · ${s.lb} LB · ${s.np} NodePort`, `${s.ing} ingresses · ${s.hosts} hosts · ${s.svc} services`, `${s.wl} workloads · ${s.pods} exposed pods`]);
      }
      case 'controller': return n.pseudo ? joinBr([n.ctrl || 'unknown controller', `${n.children.length} ingresses`]) : joinBr([`${n.ctrl} · ${n.ip.join(', ') || 'no address'}`, `${n.children.filter((k) => k.kind === 'ingress').length} ingresses · pods ${n.ready}/${n.total}`]);
      case 'gateway': return joinBr([`${n.ctrl} · ${n.ip.join(', ') || 'no address'}`, n.ports.join(', '), `${n.children.filter((k) => k.kind === 'ingress').length} routes · pods ${n.ready}/${n.total}`]);
      case 'lb': case 'nodeport': return joinBr([`${n.ns} · ${n.ip.join(', ') || n.type}${n.internal ? ' (internal)' : ''}`, n.ports.join(', ')]);
      case 'ingress': {
        const rs = routesOf(n);
        return joinBr([`${n.ns} · ${n.rkind !== 'Ingress' ? n.rkind : `class ${n.cls || 'default'}`}${n.tls ? ' · TLS' : ''}`, ...rs.slice(0, 8).map((r) => `${r.r} → ${r.svc}`), ...(rs.length > 8 ? [`+${rs.length - 8} more`] : [])]);
      }
      case 'service': return `${n.ns} · ${n.type} · ${n.ports.join(', ')}`;
      case 'workload': return joinBr([`${n.wkind} · ${n.ns}`, `pods ${n.ready}/${n.total} ready`]);
      case 'pod': return joinBr([`${n.status}${n.restarts ? ` · ${n.restarts} restarts` : ''}`, `${n.node || ''} ${n.ip || ''}`]);
      case 'source': return n.sub;
    }
    return '';
  }
  function showTip(n, x, y) {
    mount(tip, html`<b>${n.name}</b><span class="m">${kindLabel(n)}</span><br />${summary(n)}${n.issue ? html`<br /><span style="color:#f87171">⚠ ${n.issue}</span>` : null}${n.alerts?.length ? html`<br />${alertLines(n.alerts)}` : null}`);
    tip.style.display = 'block';
    const r = tip.getBoundingClientRect();
    tip.style.left = Math.min(x + 14, innerWidth - r.width - 8) + 'px';
    tip.style.top = Math.min(y + 14, innerHeight - r.height - 8) + 'px';
  }
  const hideTip = () => { tip.style.display = 'none'; };

  // ---------- side panel ----------
  const dot = (n) => html`<i style=${`background:${cssColor(n)}`}></i>`;
  // A row jumps to its object; it's looked up by key so a row from before a refresh finds the fresh node.
  const li = (n, extra = '') => html`<div key=${nk(n)} class="xp-li" data-ci=${n.ci} data-key=${n.key} onClick=${() => {
    const m = S.clusters[n.ci]?.nodes.find((x) => x.key === n.key);
    if (m) select(m, { fly: true, reveal: true });
  }}>${dot(n)}<span>${label(n)}</span><em>${extra}</em></div>`;
  const healthPill = (h) => html`<span class=${`pill ${h}`}>${({ ok: 'healthy', warn: 'degraded', bad: 'down', neutral: 'done' })[h]}</span>`;
  function pathsTo(n) {
    const out = [];
    const walk = (x, chain) => { if (out.length > 12) return; if (x.kind === 'cluster') { out.push(chain); return; } x.parents.forEach((p) => { if (!(p.sel && chain[0]?.kind === 'pod' && !p.sel.has(chain[0]))) walk(p, [x, ...chain]); }); };
    walk(n, []);
    return out;
  }
  function resourceTarget(n) {
    const c = S.clusters[n.ci].name;
    if (n.kind === 'pod') return ['pods', { cluster: c, namespace: n.ns, name: n.name }];
    if (n.kind === 'workload') return WORKLOAD_IDS[n.wkind] ? [WORKLOAD_IDS[n.wkind], { cluster: c, namespace: n.ns, name: n.name }] : null;
    if (n.kind === 'ingress') return n.rkind !== 'Ingress' ? (ROUTE_RES[n.rkind] ? [`cr:gateway.networking.k8s.io/${ROUTE_RES[n.rkind]}`, { cluster: c, namespace: n.ns, name: n.name }] : null) : ['ingresses', { cluster: c, namespace: n.ns, name: n.name }];
    if (n.kind === 'gateway') return ['cr:gateway.networking.k8s.io/gateways', { cluster: c, namespace: n.ns, name: n.name }];
    if ((n.kind === 'service' && !n.issue?.includes('not found')) || n.kind === 'lb' || n.kind === 'nodeport' || (n.kind === 'controller' && !n.pseudo)) return ['services', { cluster: c, namespace: n.ns, name: n.name }];
    return null;
  }
  function togglePods(n) {
    S.expanded.has(nk(n)) ? S.expanded.delete(nk(n)) : S.expanded.add(nk(n));
    S.view === 'flow' ? buildFlow(false) : (draw(), gDirty());
  }
  function panelBody(n) {
    const c = S.clusters[n.ci];
    const dl = [];
    const row = (t, d, cls) => dl.push(html`<dt>${t}</dt>`, html`<dd class=${cls}>${d}</dd>`);
    row('Cluster', c.name);
    if (n.ns) row('Namespace', n.ns);
    if (n.type && !['workload', 'pod'].includes(n.kind)) row('Type', `${n.type}${n.internal ? ' · internal' : ''}`);
    if (n.ip?.length && n.kind !== 'pod') row('Address', joinBr(n.ip), 'mono');
    if (n.ports?.length) row('Ports', joinBr(n.ports), 'mono');
    if (n.ctrl) row('Controller', n.ctrl);
    if (n.kind === 'ingress') { n.rkind === 'Ingress' ? row('Class', n.cls || 'default') : row('Kind', n.rkind); row('TLS', n.tls ? 'yes' : 'no'); }
    if (n.total != null && !n.pseudo) row('Pods', html`${n.ready}/${n.total} ready ${healthPill(n.total === 0 ? 'bad' : n.ready < n.total ? 'warn' : 'ok')}`);
    if (n.wkind) row('Kind', n.wkind);
    if (n.kind === 'pod') {
      row('Status', html`${n.status} ${healthPill(health(n))}`);
      row('Restarts', n.restarts);
      if (n.node) row('Node', n.node);
      if (n.ip) row('Pod IP', n.ip, 'mono');
    }
    if (n.kind === 'cluster') {
      const s = c.stats;
      if (c.status === 'ok') {
        row('Entry pts', `${s.ctrl} controller${s.gw ? ` · ${s.gw} gateway` : ''} · ${s.lb} LB · ${s.np} NodePort`);
        row('Ingresses', `${s.ing} (${s.hosts} hosts)`);
        row('Workloads', `${s.wl} · ${s.pods} exposed pods of ${n.pods}`);
      } else row('Status', html`${n.status === 'error' ? 'unreachable' : 'syncing'}${n.error ? html`<br /><small>${n.error}</small>` : null}`);
    }
    const target = resourceTarget(n);
    const alerts = n.kind === 'cluster' ? c.alerts || [] : n.alerts || [];
    const ps = LAYER[n.kind] >= 2 ? pathsTo(n) : null;
    const childHead = { cluster: 'Entry points', controller: 'Ingresses', gateway: 'Routes', ingress: 'Backend services', workload: 'Pods' }[n.kind] || 'Workloads';
    const extra = (k) => k.kind === 'workload' ? `${k.ready}/${k.total}` : k.kind === 'pod' ? k.status : k.kind === 'ingress' ? `${k.rkind !== 'Ingress' ? k.rkind + ' · ' : ''}${k.children.length} svc` : LAYER[k.kind] === 1 ? (k.pseudo ? 'class' : k.kind === 'controller' ? 'ingress' : k.kind === 'gateway' ? 'gateway' : k.kind === 'lb' ? 'LB' : 'NodePort') : '';
    return html`
      <button class="close" data-act="close" aria-label="Close" onClick=${() => select(null)}>✕</button><div class="kind" style=${`color:${cssColor(n)}`}>${n.pseudo && n.type !== 'Gateway' ? 'Ingress class' : kindLabel(n)}</div><h2>${n.name}</h2>
      ${n.issue ? html`<div class="pill bad" style="margin-top:6px">⚠ ${n.issue}</div>` : null}
      ${n.note ? html`<div class="muted" style="margin-top:6px;font-size:12px">${n.note}</div>` : null}
      <dl>${dl}</dl><div class="actions">
        ${target ? html`<button class="btn primary" data-act="open" onClick=${() => openResource(target[0], target[1])}>Open details</button>` : null}
        ${S.view === 'galaxy'
          ? html`<button class="btn" data-act="flow" onClick=${() => { S.lanes.add(c.name); setView('flow'); select(n, { reveal: true }); }}>Flow view</button><button class="btn" data-act="fly" onClick=${() => flyTo(n)}>Zoom to</button>`
          : html`<button class="btn" data-act="galaxy" onClick=${() => { setView('galaxy'); select(n, { fly: true }); }}>Show in galaxy</button>`}
        ${n.kind === 'workload' && S.depth < 5 ? html`<button class="btn" data-act="pods" onClick=${() => togglePods(n)}>${S.expanded.has(nk(n)) ? 'Hide pods' : 'Pin pods'}</button>` : null}
      </div>
      ${alerts.length > 0 ? html`<h3>Alerts (${alerts.length})</h3>${alerts.slice().sort((a, b) => SEV_RANK[b.severity] - SEV_RANK[a.severity]).slice(0, 30).map((a, i) => html`<div key=${a.id ?? i} class="xp-alert"><i style=${`background:${SEV[a.severity]}`}></i><div><b>${a.title}</b>${a.kind && n.kind === 'cluster' ? html`<span class="muted"> · ${a.kind} ${a.name || ''}</span>` : null}${a.detail ? html`<div class="muted">${a.detail.slice(0, 160)}</div>` : null}</div></div>`)}${alerts.length > 30 ? html`<div class="muted">+${alerts.length - 30} more on the Alerts page</div>` : null}` : null}
      ${n.kind === 'ingress' ? html`<h3>Routes (${routeCount(n)})</h3>${routesOf(n).map((r) => html`<div class="xp-route">${n.tls ? 'https' : 'http'}://${r.r} <span style="opacity:.6">→ ${r.svc}</span></div>`)}` : null}
      ${n.routes?.length > 0 ? html`<h3>Routes into this service</h3>${n.routes.slice(0, 30).map((r) => html`<div class="xp-route">${r.r} <span style="opacity:.6">← ${r.ingName}</span></div>`)}` : null}
      ${ps ? html`<h3>How traffic reaches it (${ps.length})</h3>${ps.map((ch) => html`<div class="xp-route">${ch.map((x) => label(x)).join(' → ')}</div>`)}` : null}
      ${n.children.length > 0 ? html`<h3>${childHead} (${n.children.length})</h3>${n.children.slice(0, 100).map((k) => li(k, extra(k)))}` : null}
      ${n.parents.length && n.parents[0].kind !== 'cluster' ? html`<h3>${n.kind === 'pod' ? 'Workload' : 'Exposed by'} (${n.parents.length})</h3>${n.parents.map((k) => li(k))}` : null}`;
  }

  // ---------- flow ----------
  const NW = 236, NH = 56, GAP = 12, COLX = [0, 300, 600, 1040, 1340, 1640];
  let fsvg = null, fg = null, fEl = null; // set after the first draw
  let fview = { k: 1, x: 30, y: 10 }, fpos = new Map(), fsize = { w: 0, h: 0 };
  // Pan and zoom only move this group, so they never re-render the flow.
  const applyF = () => fg.setAttribute('transform', `translate(${fview.x},${fview.y}) scale(${fview.k})`);
  const open = (n) => n.kind === 'workload' ? (S.depth >= 5 ? !S.collapsed.has(nk(n)) : S.expanded.has(nk(n)) || S.sel === n) : !S.collapsed.has(nk(n));
  // buildFlow redraws the flow from S, fitting it to the view on request.
  function buildFlow(fit) {
    S.flowOn = true;
    draw();
    if (fit) fitFlow();
  }
  // Flow lays out every selected cluster as a lane, stacked top to bottom; lanes collapse to a header.
  function layoutFlow() {
    const Y = new Map();
    const LANE_H = 44;
    let top = 0, deepest = 1;
    const lanes = [];
    for (const c of S.clusters) {
      const laneTop = top, ci = S.clusters.indexOf(c);
      const usable = c.status === 'ok' && c.stats.entries;
      const isOpen = usable && S.lanes.has(c.name);
      lanes.push({ c, top: laneTop, isOpen, usable });
      top += LANE_H;
      if (!isOpen) { top += 10; continue; }
      // Visible tree: DFS from the cluster; a shared node hangs off the first parent that reaches it.
      const vis = new Set(), tkids = new Map();
      const walk = (n) => {
        const kids = [];
        if (n.kind === 'cluster' || open(n)) for (const k of n.children) {
          if ((k.kind !== 'pod' && LAYER[k.kind] > S.depth) || vis.has(k)) continue;
          vis.add(k); kids.push(k);
        }
        tkids.set(n, kids);
        kids.forEach(walk);
      };
      walk(c.root);
      let slot = 0;
      const lay = (n) => {
        const kids = tkids.get(n) || [];
        if (!kids.length) { const y = slot++ * (NH + GAP); Y.set(n, y); return y; }
        const ys = kids.map(lay), y = (Math.min(...ys) + Math.max(...ys)) / 2;
        Y.set(n, y);
        return y;
      };
      const entries = tkids.get(c.root) || [];
      entries.forEach(lay);
      const src = [];
      const mk = (key, name, sub, test) => { const kids = entries.filter(test); if (kids.length) src.push({ key, ci, kind: 'source', name, sub, kids, children: [], parents: [] }); };
      mk('src:pub', 'Internet', 'public LoadBalancer addresses', (n) => (n.type === 'LoadBalancer' || (n.kind === 'gateway' && n.ip.length)) && !n.internal && !n.pseudo);
      mk('src:int', 'Private network', 'internal LoadBalancer', (n) => n.type === 'LoadBalancer' && n.internal);
      mk('src:np', 'Node IPs', 'NodePort on every node', (n) => n.type === 'NodePort');
      for (const s of src) Y.set(s, s.kids.reduce((a, k) => a + Y.get(k), 0) / s.kids.length);
      const laneNodes = [...src, ...vis];
      for (const n of laneNodes) Y.set(n, Y.get(n) + top + 4);
      top += slot * (NH + GAP) + 22;
      for (const n of vis) deepest = Math.max(deepest, LAYER[n.kind]);
      lanes.at(-1).src = src; lanes.at(-1).vis = vis;
    }
    return { Y, lanes, deepest, top, LANE_H };
  }
  // flowGroups renders the layout as four layers (lane headers, edges, cards, route labels), in the
  // order they were always drawn, so cards sit above edges and route labels above both.
  function flowGroups() {
    const { Y, lanes, deepest, top, LANE_H } = layoutFlow();
    const xOf = (n) => COLX[n.kind === 'source' ? 0 : LAYER[n.kind]];
    const rel = S.related;
    const laneEls = [], edgeEls = [], nodeEls = [], routeEls = [];
    fpos = new Map();

    function edge(a, b) {
      const x1 = xOf(a) + NW, y1 = Y.get(a) + NH / 2, x2 = xOf(b), y2 = Y.get(b) + NH / 2, mx = (x1 + x2) / 2;
      const lit = !rel || ((a.kind === 'source' || rel.has(a)) && rel.has(b));
      const hl = (!lit ? ' dim' : '') + (rel && lit ? ' hot' : '');
      edgeEls.push(html`<path key=${nk(a) + '>' + nk(b)} d=${`M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`} class=${'fedge' + (b.dangling ? ' dangling' : '') + hl} />`);
      if (a.kind === 'ingress' && b.kind === 'service') { // label the connector with the route(s) it carries
        const rs = b.routes.filter((r) => r.ing === a.key).map((r) => r.r);
        if (!rs.length) return;
        // The card already names a single-host ingress, so show just the path; keep the path end when trimming.
        const short = (r) => a.hosts.length === 1 && r.startsWith(a.hosts[0]) && r.length > a.hosts[0].length ? r.slice(a.hosts[0].length) : r;
        let t = short(rs[0]);
        if (t.length > 30) t = '…' + t.slice(-29);
        if (rs.length > 1) t += `  +${rs.length - 1}`;
        routeEls.push(html`<g key=${nk(a) + '>' + nk(b)} class=${'froute' + hl} transform=${`translate(${x2 - 6},${y2 - 7})`}><text x="0" y="0" text-anchor="end">${t}</text><title>${rs.join('\n')}</title></g>`);
      }
    }
    function card(n) {
      const x = xOf(n), y = Y.get(n);
      fpos.set(n, [x, y]);
      const col = n.kind === 'source' ? 'var(--k-source)' : cssColor(n);
      const title = label(n);
      const lines = wrap(title, n.kind === 'workload' ? 22 : 26, 2);
      const sub = n.kind === 'source' ? n.sub
        : n.pseudo ? (n.type === 'Gateway' ? 'Gateway not found' : `${n.ctrl || 'controller not exposed'}`)
          : n.kind === 'controller' || n.kind === 'gateway' ? `${n.kind === 'gateway' ? n.ctrl.replace(/\/gatewayclass-controller$|^gateway\./g, '') : n.ctrl} · ${n.ip[0] || 'no address'}`
            : LAYER[n.kind] === 1 ? `${n.ip[0] || (n.type === 'NodePort' ? 'node ports' : 'pending')} ${n.ports.map((p) => p.split('/')[0].split(':')[n.type === 'NodePort' ? 1 : 0] || p).join(',')}`
              : n.kind === 'ingress' ? `${n.rkind !== 'Ingress' ? n.rkind + ' · ' : ''}${n.ns} · ${routeCount(n) ? `${routeCount(n)} route${routeCount(n) === 1 ? '' : 's'}` : 'no backends'}${n.tls ? ' · TLS' : ''}`
                : n.kind === 'service' ? `${n.ns} · ${n.ports.map((p) => p.split('/')[0]).join(',')}`
                  : n.kind === 'pod' ? `${n.status}${n.restarts ? ` · ${n.restarts}↻` : ''} · ${n.node || ''}`
                    : `${n.wkind} · ${n.ns}`;
      const icon = ({ source: '◎', gateway: 'GW', controller: n.pseudo ? (n.type === 'Gateway' ? 'GW' : 'IC') : '⇄', lb: 'LB', nodeport: 'NP', ingress: '⌘', service: 'S', workload: '▣', pod: '●' })[n.kind];
      let toggle = null;
      if (n.kind === 'workload') { // pod counter doubles as the expand toggle
        const expanded = open(n);
        const click = (ev) => {
          ev.stopPropagation();
          const key = nk(n);
          if (S.depth >= 5) S.collapsed.has(key) ? S.collapsed.delete(key) : S.collapsed.add(key);
          else if (S.expanded.has(key) || S.sel === n) { S.expanded.delete(key); if (S.sel === n) { select(null); return; } }
          else S.expanded.add(key);
          buildFlow(false);
        };
        toggle = html`<g class="fpods" transform=${`translate(${NW - 26},${NH / 2})`} style=${`color:${col}`} onClick=${click}>
          <circle r="15" fill=${col} fill-opacity=${expanded ? .3 : .15} />
          <text y="4" text-anchor="middle" style=${`fill:${col};font-size:11px;font-weight:700`}>${n.total === n.ready ? `×${n.total}` : `${n.ready}/${n.total}`}</text>
          <title>${expanded ? 'Hide pods' : 'Show pods'}</title></g>`;
      } else if (n.kind !== 'source' && n.kind !== 'pod') {
        const hidden = n.children.filter((k) => LAYER[k.kind] <= S.depth).length;
        if (hidden) {
          const click = (ev) => { ev.stopPropagation(); const key = nk(n); S.collapsed.has(key) ? S.collapsed.delete(key) : S.collapsed.add(key); buildFlow(false); };
          toggle = html`<g class="ftog" transform=${`translate(${NW},${NH / 2})`} onClick=${click}><circle r="9" /><text y="3.5" text-anchor="middle">${S.collapsed.has(nk(n)) ? '+' + hidden : '−'}</text></g>`;
        }
      }
      const dim = !!rel && (n.kind === 'source' ? !n.kids.some((k) => rel.has(k)) : !rel.has(n));
      nodeEls.push(html`<g key=${nk(n)} class=${'fnode' + (S.sel === n ? ' sel' : '') + (dim ? ' dim' : '')} transform=${`translate(${x},${y})`}
          onClick=${(ev) => { ev.stopPropagation(); if (fdrag?.moved || n.kind === 'source') return; select(n); }}
          onMouseEnter=${(ev) => showTip(n, ev.clientX, ev.clientY)} onMouseLeave=${hideTip}>
        <rect class="card" width=${NW} height=${NH} rx="10" />
        <rect x="0" y="0" width="4" height=${NH} rx="2" fill=${col} />
        <circle cx="22" cy=${NH / 2} r="11" fill=${col} fill-opacity=${.16} />
        <text x="22" y=${NH / 2 + 4} text-anchor="middle" style=${`fill:${col};font-size:10.5px;font-weight:700`}>${icon}</text>
        ${lines.map((l, i) => html`<text x="40" y=${(lines.length > 1 ? 17 : 22) + i * 15}>${l}</text>`)}
        ${lines.join('') !== title ? html`<title>${title}</title>` : null}
        <text x="40" y=${lines.length > 1 ? 47 : 40} class="s">${sub.length > 31 ? sub.slice(0, 30) + '…' : sub}</text>
        ${n.dangling && S.depth >= 4 && !n.children.length ? html`<g class="fdangle" transform=${`translate(${NW},${NH / 2})`}><path d="M0,0 H44" /><path d="M40,-4 L48,4 M48,-4 L40,4" class="x" /><title>${n.issue}</title></g>` : null}
        ${n.issue ? html`<text x=${NW - 14} y="16" text-anchor="middle" style="fill:var(--bad);font-size:12px">⚠</text>` : null}
        ${n.asev ? html`<g transform=${`translate(${n.issue ? NW - 32 : NW - 16},12)`}><circle r="7" fill=${SEV[n.asev]} /><text y="3.5" text-anchor="middle" style="fill:#0b0e14;font-size:9.5px;font-weight:700">${String(n.alerts.length)}</text><title>${n.alerts.map((a) => `${a.severity}: ${a.title}`).join('\n')}</title></g>` : null}
        ${toggle}
      </g>`);
    }

    for (const l of lanes) { // edges and nodes, once every lane has its rows
      if (!l.isOpen) continue;
      for (const s of l.src) for (const k of s.kids) edge(s, k);
      for (const n of l.vis) if (open(n)) for (const k of n.children) if (l.vis.has(k)) edge(n, k);
      l.src.forEach(card);
      l.vis.forEach(card);
    }
    const maxRight = COLX[deepest] + NW;
    const heads = ['Traffic source', 'Entry point', 'Ingress', 'Service', 'Workload', 'Pod'];
    for (const l of lanes) { // lane header: name, counts, collapse chevron
      const c = l.c, s = c.stats;
      const toggleLane = (ev) => { ev.stopPropagation(); S.lanes.has(c.name) ? S.lanes.delete(c.name) : S.lanes.add(c.name); buildFlow(false); };
      const cols = [];
      if (l.isOpen) for (let i = 1; i <= deepest; i++) cols.push(html`<text x=${COLX[i] + 12} y="23" class="xp-colhead" text-anchor="start">${i === 1 ? '' : heads[i]}</text>`);
      laneEls.push(html`<g key=${c.name} class=${'flane' + (l.usable ? '' : ' off')} transform=${`translate(-12,${l.top})`} onClick=${l.usable ? toggleLane : null}>
        <rect width=${maxRight + 24} height=${LANE_H - 8} rx="9" />
        <text x="14" y="23" class="chev">${l.usable ? (l.isOpen ? '▾' : '▸') : '·'}</text>
        <text x="30" y="23" class="name">${c.name}</text>
        <text x=${30 + c.name.length * 7.4 + 14} y="23" class="meta">${c.status !== 'ok' ? (c.status === 'error' ? 'unreachable' : 'syncing…')
          : !s.entries ? 'exposes nothing' : `${s.entries} entry · ${s.ing} ingress · ${s.hosts} hosts · ${s.pods} pods${s.issues ? ` · ⚠ ${s.issues}` : ''}`}</text>
        ${cols}
      </g>`);
    }
    fsize = { w: maxRight + 30, h: top + 20 };
    return html`<g>${laneEls}</g><g>${edgeEls}</g><g>${nodeEls}</g><g>${routeEls}</g>`;
  }
  function fitFlow() {
    const r = fsvg.getBoundingClientRect();
    if (!r.width) return;
    // Fit the width and scroll the lanes vertically; only shrink for height when it all nearly fits.
    const kw = (r.width - 60) / fsize.w, kh = (r.height - 30) / fsize.h;
    const k = clamp(kh > kw * .7 ? Math.min(kw, kh) : kw, .5, 1.1);
    fview = { k, x: Math.max(24, (r.width - fsize.w * k) / 2), y: 10 };
    applyF();
  }
  function flowReveal(n) {
    const p = fpos.get(n);
    if (!p) return;
    const r = fsvg.getBoundingClientRect();
    const [x, y] = p;
    fview.x = r.width / 2 - (x + NW / 2) * fview.k; fview.y = r.height / 2 - (y + NH / 2) * fview.k;
    applyF();
  }
  let fdrag = null;
  const fzoom = (mx, my, f) => { const k = clamp(fview.k * f, .2, 2.5); const wx = (mx - fview.x) / fview.k, wy = (my - fview.y) / fview.k; fview = { k, x: mx - wx * k, y: my - wy * k }; applyF(); };
  const fPointerDown = (e) => { fdrag = { x: e.clientX, y: e.clientY, vx: fview.x, vy: fview.y, moved: false }; };
  const fClick = (e) => { if (e.target === fsvg && !fdrag?.moved) select(null); };
  const fcenter = (f) => { const r = fsvg.getBoundingClientRect(); fzoom(r.width / 2, r.height / 2, f); };

  // ---------- controls ----------
  const LEGEND = [['controller', 'Ingress controller'], ['gateway', 'Gateway'], ['lb', 'LoadBalancer'], ['nodeport', 'NodePort'], ['ingress', 'Ingress'], ['service', 'Service'], ['workload', 'Workload / pod']];
  const galaxyLegend = html`${LEGEND.map(([k, l]) => html`<span><i style=${`background:${GCOL[k]};box-shadow:0 0 6px ${GCOL[k]}`}></i>${l}</span>`)}<span><i style=${`background:${HCOL.warn}`}></i>degraded</span><span><i style=${`background:${HCOL.bad}`}></i>down / issue</span><span><b style=${`color:${HCOL.bad}`}>- - ✕</b> dangling service</span><span><b style=${`color:${SEV.critical}`}>◯</b><b style=${`color:${SEV.warning}`}>◯</b><b style=${`color:${SEV.notice}`}>◌</b> alerts</span><span style="opacity:.7">dashed = shared backend · click a workload for its pods</span>`;
  const flowLegend = html`${LEGEND.map(([k, l]) => html`<span><i style=${`background:var(--k-${k})`}></i>${l}</span>`)}<span><i style=${`background:${HCOL.warn}`}></i>degraded</span><span><i style=${`background:${HCOL.bad}`}></i>down</span><span><b style="color:var(--bad)">- - ✕</b> dangling service</span><span>×N = pods, click to expand · − / + collapse</span>`;
  function setDepth(d, rebuild = true) {
    S.depth = d;
    saveState();
    if (rebuild) S.view === 'flow' ? buildFlow(true) : draw();
    gDirty();
  }
  function setView(v) {
    S.view = v;
    hideTip();
    saveState();
    if (v === 'flow') {
      if (S.sel) S.lanes.add(S.clusters[S.sel.ci].name);
      if (S.loaded) buildFlow(true); else draw();
    } else { draw(); resize(); }
  }
  const search = (e) => {
    if (e.key !== 'Enter') return;
    const q = e.target.value.trim().toLowerCase();
    if (!q) return;
    const pool = allNodes();
    const m = pool.find((n) => n.kind !== 'cluster' && (n.name.toLowerCase().includes(q) || (n.hosts || []).some((h) => h.toLowerCase().includes(q)) || (n.ip && [].concat(n.ip).some((ip) => String(ip).includes(q)))))
      || pool.find((n) => n.name.toLowerCase().includes(q));
    if (m) select(m, { fly: true, reveal: true });
    else { e.target.style.borderColor = 'var(--bad)'; setTimeout(() => { e.target.style.borderColor = ''; }, 900); }
  };

  function Page() {
    const n = S.sel;
    const flowShown = S.view === 'flow' && S.flowOn;
    const flowEmpty = flowShown && !S.clusters.length;
    if (flowShown && !flowEmpty) S.flowBuilt = true;
    return html`
      <div class="xp-bar">
        <div class="xp-seg" data-role="views">${[['galaxy', 'Galaxy'], ['flow', 'Flow']].map(([v, l]) => html`<button data-v=${v} class=${S.view === v ? 'on' : undefined} onClick=${() => setView(v)}>${l}</button>`)}</div>
        <span class="xp-label">Depth</span>
        <div class="xp-seg" data-role="depth">${DEPTHS.map(([l, d]) => html`<button data-d=${d} title=${`Show down to ${l.toLowerCase()} (key ${d})`} class=${S.depth === d ? 'on' : undefined} onClick=${() => setDepth(d)}>${l}</button>`)}</div>
        <input class="input search" data-role="search" placeholder="Find host, service, pod, IP…  ⏎" autocomplete="off" spellcheck=${false} onKeyDown=${search} />
        <span class="spacer" style="flex:1"></span><span class="muted" data-role="summary">${S.summary}</span>
      </div>
      <div class="xp-stage">
        <div class="xp-views">
          <div class=${'xp-view xp-galaxy' + (S.view === 'galaxy' ? ' on' : '')} data-role="galaxy">
            <canvas onPointerDown=${gPointerDown} onPointerMove=${gPointerMove} onPointerUp=${gPointerUp} onDblClick=${gDblClick} onPointerLeave=${hideTip}></canvas>
            <${Crumb} />
            <div class="xp-zoom"><button data-z="in" title="Zoom in" onClick=${() => zoomAt(W / 2, H / 2, 1.6)}>+</button><button data-z="out" title="Zoom out" onClick=${() => zoomAt(W / 2, H / 2, 1 / 1.6)}>−</button><button data-z="fit" title="Fit all (F)" onClick=${() => animateTo(fitAllView())}>⤢</button></div>
            <div class="xp-legend" data-role="glegend">${galaxyLegend}</div>
            <div class="xp-note" data-role="gnote" hidden=${S.gnoteHidden}>${S.gnote}</div>
          </div>
          <div class=${'xp-view xp-flow' + (S.view === 'flow' ? ' on' : '')} data-role="flow">
            <svg onPointerDown=${fPointerDown} onClick=${fClick}><g>${flowShown && !flowEmpty ? flowGroups() : null}</g></svg>
            <div class="xp-zoom"><button data-fz="in" onClick=${() => fcenter(1.3)}>+</button><button data-fz="out" onClick=${() => fcenter(1 / 1.3)}>−</button><button data-fz="fit" onClick=${fitFlow}>⤢</button></div>
            <div class="xp-legend" data-role="flegend">${flowLegend}</div>
            <div class="xp-note" data-role="fnote" hidden=${!flowEmpty}>${flowEmpty ? 'No clusters selected.' : ''}</div>
          </div>
        </div>
        <aside class=${'xp-panel' + (n ? ' on' : '')} data-role="panel">${n ? panelBody(n) : null}</aside>
      </div>`;
  }

  // draw re-renders the page from S. When the side panel opens or closes the stage changes width,
  // so the canvas is resized on the next frame.
  let panelOpen = false;
  function draw() {
    if (destroyed) return;
    mount(root, html`<${Page} />`);
    if (!!S.sel !== panelOpen) { panelOpen = !!S.sel; requestAnimationFrame(() => { if (!destroyed) resize(); }); }
  }

  draw();
  gEl = root.querySelector('[data-role=galaxy]'); cv = gEl.querySelector('canvas'); ctx = cv.getContext('2d');
  fEl = root.querySelector('[data-role=flow]'); fsvg = fEl.querySelector('svg'); fg = fsvg.querySelector('g');
  // Wheel listeners are added directly because they must be non-passive to stop the page scrolling;
  // both elements stay for the life of the page.
  on(gEl, 'wheel', (e) => { anim = null; wheel(e, zoomAt, (dx, dy) => { vw.x += dx; vw.y += dy; gDirty(); }); }, { passive: false });
  on(fEl, 'wheel', (e) => wheel(e, fzoom, (dx, dy) => { fview.x += dx; fview.y += dy; applyF(); }), { passive: false });
  pinch(gEl, zoomAt, () => { anim = null; });
  pinch(fEl, fzoom);
  // The Mac app hands a trackpad pinch to window.buddyPinch (see BuddyWebView in internal/ui): zoom
  // whichever view is under the fingers, around them.
  const nativePinch = (f, x, y, phase) => {
    pinching = phase !== 'end';
    const under = document.elementFromPoint(x, y);
    for (const [el, zoomFn] of [[gEl, zoomAt], [fEl, fzoom]]) {
      if (!el.contains(under) || !(f > 0)) continue;
      if (el === gEl) anim = null;
      const r = el.getBoundingClientRect();
      zoomFn(x - r.left, y - r.top, f);
    }
  };
  window.buddyPinch = nativePinch;
  cleanups.push(() => { if (window.buddyPinch === nativePinch) delete window.buddyPinch; });
  on(window, 'pointermove', (e) => {
    if (!fdrag) return;
    const dx = e.clientX - fdrag.x, dy = e.clientY - fdrag.y;
    if (Math.abs(dx) + Math.abs(dy) > 4) { fdrag.moved = true; fEl.classList.add('drag'); }
    if (fdrag.moved) { fview.x = fdrag.vx + dx; fview.y = fdrag.vy + dy; applyF(); }
  });
  on(window, 'pointerup', () => { fEl.classList.remove('drag'); setTimeout(() => { fdrag = null; }, 0); });
  on(window, 'keydown', (e) => {
    if (e.target.closest?.('input,select,textarea') || document.getElementById('drawer')?.hidden === false) return;
    if (e.key === 'Escape') select(null);
    if (e.key === 'f' && S.view === 'galaxy') animateTo(fitAllView());
    if (e.key >= '1' && e.key <= '5') setDepth(+e.key);
  });
  on(window, 'resize', () => { resize(); if (S.view === 'flow') fitFlow(); });
  const ro = new ResizeObserver(() => resize());
  ro.observe(gEl);
  cleanups.push(() => ro.disconnect());

  saveState();
  if (S.view === 'galaxy') resize();
  requestAnimationFrame(loop);
  load();
  timer = setInterval(() => { if (!document.hidden) load(); }, REFRESH_MS);

  return {
    destroy() {
      destroyed = true;
      clearInterval(timer);
      cleanups.forEach((f) => f());
      unmount(root);
    },
  };
}
