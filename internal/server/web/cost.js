// Cost: pick clusters by name, or tags (the clusters carrying all of them); those are studied for worker nodes that could be
// removed by moving their replicas onto other worker nodes. Up to 10 scenarios, compared side by
// side, each showing exactly what moves. A simulation only: nothing changes in any cluster.
import { api } from '/static/common.js';
import { html, mountScreen, Fragment, useState, useRef, useEffect } from '/static/ui.js';
import { Head } from '/static/components.js';

const usd = (v) => `$${Math.round(v).toLocaleString()}`;
const fmtCPU = (m) => (m >= 1000 ? `${+(m / 1000).toFixed(m >= 10000 ? 0 : 1)} core${m === 1000 ? '' : 's'}` : `${Math.round(m)}m`);
const fmtMem = (b) => { const u = ['B', 'Ki', 'Mi', 'Gi', 'Ti']; let i = 0; while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; } return `${b >= 100 || i === 0 ? Math.round(b) : b.toFixed(1)}${u[i]}`; };
const pct = (a, b) => (b > 0 ? Math.round((a / b) * 100) : 0);
const EST = html`<span class="cost-est" title="Estimated from public pay-as-you-go Linux list prices (Azure Retail Prices API, Linode public API) for the node's VM size and region. Reservations, savings plans, spot, discounts, disks and networking are not included.">est.</span>`;
const SUB = 'Find worker nodes you could remove by moving their replicas onto other worker nodes. A simulation on the pods running now: nothing is changed.';

const KEY = 'buddy.cost.tags';
const savedTags = () => { try { return JSON.parse(localStorage.getItem(KEY) || '[]'); } catch { return []; } };
const saveTags = (t) => { try { localStorage.setItem(KEY, JSON.stringify(t)); } catch { /* ignore */ } };
const load = (k, d) => { try { return JSON.parse(localStorage.getItem(k)) ?? d; } catch { return d; } };
const store = (k, v) => { try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* ignore */ } };
const NSKEY = 'buddy.cost.ns'; // [] = every app namespace (the default)
const savedNs = () => { try { return JSON.parse(localStorage.getItem(NSKEY) || '[]'); } catch { return []; } };
const saveNs = (v) => { try { localStorage.setItem(NSKEY, JSON.stringify(v)); } catch { /* ignore */ } };
const plural = (n, w) => `${w}${n === 1 ? '' : 's'}`;
// join puts a separator between vnodes, like Array.join does for strings.
const join = (items, sep) => items.flatMap((x, i) => (i ? [sep, x] : [x]));

// CopyButton copies a command and says so for a moment.
function CopyButton({ text }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => { if (!copied) return; const h = setTimeout(() => setCopied(false), 1200); return () => clearTimeout(h); }, [copied]);
  return html`<button class="btn sm" data-copy=${text} onClick=${(e) => { e.stopPropagation(); navigator.clipboard?.writeText(text); setCopied(true); }}>${copied ? 'Copied' : 'Copy'}</button>`;
}

// NsPicker: which namespaces' pods the scenarios move. Default: every app namespace. The ticks are
// only applied with Apply; a click outside closes the menu.
function NsPicker({ r, chosen, onPick: pick }) {
  const [open, setOpen] = useState(false);
  const onPick = (ns) => { setOpen(false); pick(ns); };
  const [find, setFind] = useState('');
  const [sel, setSel] = useState(() => new Set(r.studiedNamespaces));
  const findRef = useRef(null);
  useEffect(() => { setSel(new Set(r.studiedNamespaces)); }, [r]);
  useEffect(() => {
    if (!open) return;
    findRef.current?.focus();
    const close = () => setOpen(false);
    document.addEventListener('click', close);
    return () => document.removeEventListener('click', close);
  }, [open]);
  const label = !chosen.length ? `All app namespaces (${r.studiedNamespaces.length})` : chosen.length === 1 ? chosen[0] : `${chosen.length} namespaces`;
  const toggle = (name, on) => { const s = new Set(sel); on ? s.add(name) : s.delete(name); setSel(s); };
  const apply = () => {
    const picked = r.namespaces.map((n) => n.name).filter((n) => sel.has(n));
    const defaults = r.namespaces.filter((n) => !n.system).map((n) => n.name);
    onPick(picked.length === defaults.length && picked.every((n) => defaults.includes(n)) ? [] : picked);
  };
  const q = find.toLowerCase();
  return html`<span class="colpick"><button class=${`btn sm ${chosen.length ? 'primary' : ''}`} id="nsBtn" title=${r.studiedNamespaces.join(', ')} onClick=${(e) => { e.stopPropagation(); setOpen(!open); }}>Namespaces: ${label} ▾</button>
    <div class="colpick-menu ns-menu" id="nsMenu" hidden=${!open} onClick=${(e) => e.stopPropagation()}>
      <div class="colpick-head">Namespaces to study<button class="btn sm" data-ns-reset="" onClick=${() => onPick([])}>App only (default)</button></div>
      <input class="input" id="nsFind" ref=${findRef} placeholder="Filter…" style="margin:0 6px 6px;width:calc(100% - 12px)" spellcheck=${false} value=${find} onInput=${(e) => setFind(e.target.value)} />
      <div id="nsList">${r.namespaces.map((n) => html`<label key=${n.name} data-name=${n.name} hidden=${!n.name.toLowerCase().includes(q)}><input type="checkbox" value=${n.name} checked=${sel.has(n.name)} onChange=${(e) => toggle(n.name, e.target.checked)} /> ${n.name}${n.system ? html` <span class="muted">system</span>` : null}<span class="spacer"></span><small class="muted">${n.pods} ${plural(n.pods, 'pod')}</small></label>`)}</div>
      <div class="colpick-head"><span></span><button class="btn sm primary" data-ns-apply="" onClick=${apply}>Apply</button></div>
    </div></span>`;
}

// What makes a scenario different, in plain words, for the comparison table.
const CONF = { high: 'High', medium: 'Medium', low: 'Low' };
const confBadge = (s) => html`<span class=${`conf conf-${s.confidence}`} title=${s.why.length ? s.why.map((w) => w.text).join('\n') : (s.basis || []).join(' · ')}>${CONF[s.confidence] || s.confidence} confidence</span>`;

function traits(s) {
  const t = [];
  for (const w of s.why.filter((x) => x.short)) t.push(html`<span class=${w.level === 'low' ? 'sc-bad' : 'sc-warn'}>${w.short}</span>`);
  t.push(s.strategy === 'in-cluster' ? html`<span class="sc-ok">stays in cluster</span>` : html`<span class="sc-warn">${s.crossCluster} ${plural(s.crossCluster, 'replica')} → ${s.targetsUsed.join(', ')}</span>`);
  if (s.disksMoved) t.push(`${s.disksMoved} ${plural(s.disksMoved, 'disk')} re-attach`);
  if (s.dataMigration) t.push(html`<span class="sc-warn">${s.dataMigration} ${plural(s.dataMigration, 'volume')} to migrate</span>`);
  if (s.outages) t.push(html`<span class="sc-warn">${s.outages} brief ${plural(s.outages, 'outage')}</span>`);
  return join(t, ' · ');
}

const bar = (v, cap) => html`<span class="pbar"><i style=${`width:${Math.min(100, pct(v, cap))}%`}></i></span>`;

function Detail({ s }) {
  const vols = s.moves.flatMap((m) => (m.volumes || []).map((v) => ({ ...v, pod: m.pod, cross: m.crossCluster })));
  const byWl = {};
  for (const m of s.moves) (byWl[`${m.namespace}/${m.kind}/${m.workload}`] ||= []).push(m);
  const diskCls = (a) => (a.diskLimit > 0 && a.disks >= a.diskLimit ? 'bad' : a.diskLimit > 0 && a.disks >= a.diskLimit * 0.8 ? 'warn' : '');
  return html`<div class="sc-detail">
    <div class=${`conf-box conf-box-${s.confidence}`}><div>${confBadge(s)}${s.priced ? html` <span class="muted">· saves ≈ ${usd(s.savings)}/mo ${EST} · ranked by ≈ ${usd(s.weight)}/mo after confidence</span>` : null}</div>
      ${s.why.length ? html`<ul>${s.why.map((w, i) => html`<li key=${i} class=${w.level === 'low' ? 'sc-bad' : 'sc-warn'}>${w.text}</li>`)}</ul>` : null}
      ${(s.basis || []).length ? html`<div class="muted small">Backed by: ${s.basis.join(' · ')}</div>` : null}</div>
    <h4>1 · Drain ${s.drain.length === 1 ? 'this worker node' : `these ${s.drain.length} worker nodes`} <span class="muted">from ${s.cluster} / ${s.pool} (${s.nodesFrom} → ${s.nodesTo} nodes)</span></h4>
    <table class="ptable"><thead><tr><th>Node</th><th>Replicas on it</th><th>Disks attached</th></tr></thead><tbody>
      ${s.drain.map((d) => html`<tr key=${d.name}><td class="mono">${d.name}</td><td>${d.pods}</td><td>${d.disks}</td></tr>`)}</tbody></table>
    <h4>2 · Exactly what moves <span class="muted">${s.replicas} ${plural(s.replicas, 'replica')} of ${s.workloads} ${plural(s.workloads, 'workload')}</span></h4>
    <table class="ptable"><thead><tr><th>Workload · pod</th><th>Requests</th><th>Mem limit</th><th>Disks</th><th>From → to</th></tr></thead><tbody>
      ${Object.entries(byWl).map(([k, ms]) => html`<${Fragment} key=${k}>${ms.map((m, i) => html`<tr class=${i ? 'cont' : ''}>
        <td>${i ? null : html`<b>${m.workload}</b> <span class="muted">${m.kind} · ${m.namespace} · ${ms.length} of ${m.replicas} ${plural(m.replicas, 'replica')}</span><br />`}<span class="mono small">${m.pod}</span></td>
        <td>${fmtCPU(m.cpu)} · ${fmtMem(m.mem)}</td><td>${fmtMem(m.memLim)}</td><td>${m.disks || '–'}</td>
        <td class="mono small">${m.fromNode} → ${m.crossCluster ? html`<b class="sc-warn">${m.toCluster}</b> / ` : null}${m.toNode}</td></tr>`)}<//>`)}
    </tbody></table>
    ${vols.length ? html`<h4>Volumes <span class="muted">disks follow their pod within the cluster; across clusters the data must be copied</span></h4>
      <table class="ptable"><thead><tr><th>Claim</th><th>Pod</th><th>Size</th><th>Storage class</th><th></th></tr></thead><tbody>
      ${vols.map((v, i) => html`<tr key=${i}><td class="mono">${v.claim}</td><td class="mono small">${v.pod}</td><td>${v.size || '?'}</td><td>${v.storageClass || '–'}</td><td>${v.cross ? html`<span class="sc-warn">migrate data</span>` : v.disk ? 're-attaches' : ''}</td></tr>`)}</tbody></table>` : null}
    <h4>3 · Receiving nodes, before → after</h4>
    <table class="ptable"><thead><tr><th>Node</th><th>Gets</th><th>CPU requested</th><th>Memory requested</th><th>Mem limits</th><th>Disks</th></tr></thead><tbody>
      ${s.after.map((a) => html`<tr key=${`${a.cluster}/${a.name}`}><td class="mono small">${a.cluster !== s.cluster ? html`<b>${a.cluster}</b> / ` : null}${a.name}</td><td>+${a.gains}</td>
        <td>${bar(a.cpu, a.allocCpu)} ${pct(a.cpuBefore, a.allocCpu)}% → <b>${pct(a.cpu, a.allocCpu)}%</b> <span class="muted">of ${fmtCPU(a.allocCpu)}</span></td>
        <td>${bar(a.mem, a.allocMem)} ${pct(a.memBefore, a.allocMem)}% → <b>${pct(a.mem, a.allocMem)}%</b> <span class="muted">of ${fmtMem(a.allocMem)}</span></td>
        <td class=${a.memLim > a.allocMem ? 'warn' : ''} title="Sum of memory limits on the node vs its allocatable memory">${pct(a.memLim, a.allocMem)}%</td>
        <td class=${diskCls(a)}>${a.disksBefore} → <b>${a.disks}</b>${a.diskLimit >= 0 ? ` / ${a.diskLimit}` : ''}</td></tr>`)}
    </tbody></table>
    <h4>Notes</h4><ul class="plan-notes">${s.notes.map((n, i) => html`<li key=${i}>${n}</li>`)}</ul>
    <h4>Commands <span class="muted">(suggestions to run yourself; nothing runs from here)</span></h4>
    <div class="plan-cmds">${s.commands.map((c, i) => html`<div class="cmd" key=${i}><pre class="code">${c}</pre><${CopyButton} text=${c} /></div>`)}</div>
  </div>`;
}

// simulate asks for the scenarios of a selection, dropping picked tags and clusters that no longer
// exist (and saving that).
async function simulate(sel) {
  const qs = new URLSearchParams();
  if (sel.mode === 'clusters') for (const c of sel.clusters) qs.append('cluster', c);
  else for (const t of sel.tags) qs.append('tag', t);
  for (const n of sel.ns) qs.append('ns', n);
  const r = await api('/api/cost/scenarios?' + qs);
  const tags = sel.tags.filter((t) => r.tags[t]);
  const clusters = sel.clusters.filter((c) => r.available.includes(c));
  saveTags(tags);
  store('buddy.cost.clusters', clusters);
  return { r, sel: { ...sel, tags, clusters } };
}

let viewGen = 0;

export async function costView(view, head, current) {
  const gen = ++viewGen;
  mountScreen(view, html`<${Head} title="Cost" sub="Find worker nodes you could remove by moving their replicas onto other worker nodes." /><div class="card empty">Loading…</div>`);
  // mode: 'tags' | 'clusters'; '' = tags when any exist.
  let sel = { mode: load('buddy.cost.mode', ''), tags: savedTags(), clusters: load('buddy.cost.clusters', []), ns: savedNs() };
  let got = await simulate(sel);
  if (current() !== 'cost' || gen !== viewGen) return;
  if (!got.sel.mode) {
    sel = { ...got.sel, mode: Object.keys(got.r.tags).length ? 'tags' : 'clusters' };
    if (sel.mode === 'clusters') {
      got = await simulate(sel);
      if (current() !== 'cost' || gen !== viewGen) return;
    } else got = { ...got, sel };
  }
  mountScreen(view, html`<${Cost} key=${gen} first=${got} current=${current} />`);
}

function Cost({ first, current }) {
  const [r, setR] = useState(first.r);
  const [sel, setSel] = useState(first.sel);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState('');
  const [pickedSc, setPickedSc] = useState(first.r.scenarios[0]?.id);
  const [scrollReq, setScrollReq] = useState(0);
  const detailRef = useRef(null);
  const seq = useRef(0);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);
  useEffect(() => { if (scrollReq) detailRef.current?.scrollIntoView({ block: 'start', behavior: 'smooth' }); }, [scrollReq]);

  // change applies a new selection at once and simulates it; only the latest answer is shown.
  const change = async (next) => {
    setSel(next);
    const me = ++seq.current;
    setBusy(true); setFailed('');
    let got;
    try { got = await simulate(next); } catch (e) {
      if (alive.current && me === seq.current) { setBusy(false); setFailed(e.message.replace(/^\d+ /, '')); }
      return;
    }
    if (!alive.current || me !== seq.current || current() !== 'cost') return;
    setR(got.r); setSel(got.sel); setBusy(false);
    setPickedSc(got.r.scenarios[0]?.id);
  };
  const setMode = (mode) => { store('buddy.cost.mode', mode); change({ ...sel, mode }); };
  const toggleIn = (list, v) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);
  const pickTag = (t) => { const tags = toggleIn(sel.tags, t); saveTags(tags); change({ ...sel, tags }); };
  const pickCluster = (c) => { const clusters = toggleIn(sel.clusters, c); store('buddy.cost.clusters', clusters); change({ ...sel, clusters }); };
  const setAll = (clusters) => { store('buddy.cost.clusters', clusters); change({ ...sel, clusters: [...clusters] }); };
  const pickNs = (ns) => { saveNs(ns); change({ ...sel, ns }); };

  const { mode } = sel;
  const tags = Object.entries(r.tags).sort(([a], [b]) => a.localeCompare(b));
  const any = mode === 'clusters' ? sel.clusters.length : sel.tags.length;
  const studied = any ? html`<div class="sc-studied">Studying <b>${r.clusters.length}</b> ${plural(r.clusters.length, 'cluster')}${r.clusters.length ? `: ${r.clusters.join(', ')}` : mode === 'tags' ? ' (no cluster has all of these tags)' : ' (not connected yet)'}</div>
    ${r.clusters.length ? html`<div class="sc-ns"><${NsPicker} r=${r} chosen=${sel.ns} onPick=${pickNs} /> <span class="muted">Only these namespaces' replicas are moved and listed; system and add-on namespaces are left out by default (their pods are still checked to fit).</span></div>` : null}` : null;
  const tagPick = tags.length ? html`<div class="fold-q">Pick tags. Studied clusters must have <b>all</b> the tags you pick (they can have others too).</div>
      <div class="fold-tags">${tags.map(([t, cs]) => html`<button key=${t} class=${`ms-tag ${sel.tags.includes(t) ? 'on' : ''}`} data-t=${t} title=${cs.join(', ')} onClick=${() => pickTag(t)}>#${t} <small>${cs.length}</small></button>`)}</div>`
    // The tag editor opens from app.js's delegated [data-tag-edit] listener.
    : html`<div class="fold-q">No tags yet. Tag your clusters (e.g. by environment, team or region) to study groups of them, or pick clusters by name.</div><button class="btn sm" data-tag-edit="">Tag clusters…</button>`;
  const clusterPick = html`<div class="fold-q">Pick the clusters to study. Replicas can move between nodes of a cluster, or onto the other clusters you pick.
      <span class="sc-quick"><button class="linkish" data-call="" onClick=${() => setAll(r.available)}>All</button> · <button class="linkish" data-cnone="" onClick=${() => setAll([])}>None</button></span></div>
    <div class="fold-tags">${r.available.map((c) => html`<button key=${c} class=${`ms-tag ${sel.clusters.includes(c) ? 'on' : ''}`} data-c=${c} onClick=${() => pickCluster(c)}>${c}</button>`)}</div>`;
  const sc = r.scenarios.find((x) => x.id === pickedSc) || r.scenarios[0];
  const body = busy ? html`<div class="card empty">Simulating…</div>`
    : failed ? html`<div class="card empty" style="color:var(--bad)">${failed}</div>`
    : !any ? null
    : !r.scenarios.length ? html`<div class="card empty"><span class="big">✨</span>No worker node can be removed from ${r.clusters.length === 1 ? 'this cluster' : 'these clusters'}: in every case some replica, disk or memory limit doesn't fit elsewhere.</div>`
    : html`<div class="cost-note">💡 Savings are <b>estimates</b> from public list prices for the node's VM size and region. To look a price up, k8s-buddy sends that VM size and region (and nothing else about your clusters) to the Azure Retail Prices API; Linode's full price list is downloaded instead. A simulation only: run the commands yourself if you agree. Each scenario is independent: after doing one, re-check the others.</div>
      <p class="muted plans-intro">${r.scenarios.length} ${plural(r.scenarios.length, 'scenario')}${r.considered > r.scenarios.length ? ` (best of ${r.considered} that fit)` : ''}, ranked by weight: the saving scaled by confidence (high ×1, medium ×0.6, low ×0.25), so a big saving that loses high availability ranks below a safer one. Confidence drops for losing high availability (pools under 2 nodes, system pools under 3), thin usage history, recorded peaks near capacity, single replicas, PodDisruptionBudgets that block the drain, and replicas or zones losing their spread. Every replica lands where its requests fit with 15% headroom, memory limits stay within the overcommit its cluster already runs with, its node selector, affinity and taints allow it, and each disk gets an attach slot under the VM's limit.</p>
      <div class="card sc-table"><table><thead><tr><th>#</th><th>Remove</th><th>From</th><th>Saves ${EST}</th><th>Replicas move</th><th>What's different</th></tr></thead><tbody>
      ${r.scenarios.map((s, i) => html`<tr key=${s.id} data-sc=${s.id} class=${s === sc ? 'on' : ''} onClick=${() => { setPickedSc(s.id); setScrollReq((n) => n + 1); }}><td>${i + 1}</td>
        <td><b>${s.drain.length} ${plural(s.drain.length, 'node')}</b><div class="muted mono small">${s.drain.map((d) => d.name.replace(/^aks-/, '')).join(', ')}</div></td>
        <td>${s.cluster}<div class="muted">${s.pool} · ${s.nodesFrom} → ${s.nodesTo}${s.sku ? ` · ${s.sku}` : ''}</div></td>
        <td>${s.priced ? html`<b class="ok">≈ ${usd(s.savings)}/mo</b>` : html`<span class="muted">no price</span>`}<div>${confBadge(s)}</div></td>
        <td><b>${s.replicas}</b> ${plural(s.replicas, 'replica')}<div class="muted">${s.workloads} ${plural(s.workloads, 'workload')}</div></td>
        <td class="sc-traits">${traits(s)}</td></tr>`)}
      </tbody></table></div>
      <div id="scDetail" ref=${detailRef}><${Detail} key=${sc.id} s=${sc} /></div>`;
  return html`
    <${Head} title="Cost" sub=${SUB} />
    <div class="card fold-pick">
      <div class="seg sc-mode"><button class=${mode === 'tags' ? 'on' : ''} data-mode="tags" onClick=${() => setMode('tags')}>By tags</button><button class=${mode === 'clusters' ? 'on' : ''} data-mode="clusters" onClick=${() => setMode('clusters')}>By cluster</button></div>
      ${mode === 'clusters' ? clusterPick : tagPick}
      ${studied}
    </div>
    <div id="scBody">${body}</div>`;
}
