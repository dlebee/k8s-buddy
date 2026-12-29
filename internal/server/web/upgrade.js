// Upgrading k8s: watch a cluster being upgraded. Before it: which disruption budgets would hold a
// drain up, and where each node's pods and disks could go. During it: which node is being drained,
// where its pods went, and whether the ingress controllers and gateways keep answering. Only for
// watching: the upgrade is started elsewhere.
import { api, ago, post } from '/static/common.js';
import { inScope } from '/static/scope.js';
import { html, mountScreen, useState, useRef, useEffect } from '/static/ui.js';
import { Galaxy } from '/static/galaxy.js';
import { Head, ScopeChip, Pickers } from '/static/components.js';

const TITLE = 'Upgrading k8s';
const SUB = 'Preview what draining each node would do, then follow the upgrade. k8s-buddy only watches.';
const EVERY = 5000, EVERY_GALAXY = 2000, EVERY_LOGS = 10000; // pods in flight are followed more closely
const plural = (n, w, many = `${w}s`) => `${n} ${n === 1 ? w : many}`;
const dur = (s) => (s < 60 ? `${Math.round(s)}s` : s < 3600 ? `${Math.floor(s / 60)}m ${Math.round(s % 60)}s` : `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`);
const clean = (e) => e.message.replace(/^\d+ /, '');

const STATE = {
  upgrading: ['accent', 'Upgrading'], draining: ['warn', 'Draining a node'], mixed: ['notice', 'Partly upgraded'],
  finishing: ['notice', 'Finishing'], complete: ['ok', 'Complete'], behind: ['', 'Nodes behind'], idle: ['ok', 'Not upgrading'],
};
const STATE_TEXT = {
  upgrading: 'This cluster is being upgraded.',
  draining: 'A node is being emptied. Nothing shows a new version yet: it may be the start of an upgrade, or maintenance.',
  mixed: 'A node pool runs more than one version and nothing is moving: the upgrade is paused, stopped, or stuck.',
  finishing: 'The nodes are done. Some pods that had to move are still on their way, or a spare node is being removed.',
  complete: 'Every pool that was being upgraded is on one version, and the pods that had to move are ready again. If another pool follows, it shows here.',
  behind: 'The control plane is newer than some nodes: their pools still have to be upgraded.',
  idle: 'No upgrade is going on. Below is what one would do to the pods running now.',
};
const PHASE = {
  idle: ['', ''], waiting: ['', 'Old version'], draining: ['warn', 'Draining'], drained: ['notice', 'Emptied'], replacing: ['notice', 'Being replaced'],
  down: ['bad', 'Not ready'], joining: ['notice', 'Joining'], done: ['ok', 'Upgraded'],
};
const VERDICT = { moves: ['ok', 'Moves'], waits: ['warn', 'Waits for a node'], held: ['warn', 'Waits for its budget'], blocked: ['bad', 'Blocked by budget'], lost: ['bad', "Won't come back"] };
const BUDGET = { never: ['bad', 'Never allows it'], now: ['warn', 'Not right now'], ok: ['ok', 'Lets it through'], unused: ['', 'No pods'] };
const MOVE = { ready: ['ok', 'Ready'], starting: ['warn', 'Starting'], pending: ['bad', 'Pending'], waiting: ['warn', 'Not replaced yet'], covered: ['', 'Not needed'] };
const REACH = {
  node: 'only on its node', zone: 'one zone', zones: 'several zones', any: 'any node', unknown: "can't tell",
};
const REACH_TIP = {
  node: "The disk is part of the node: replacing the node loses the data.",
  zone: 'The disk exists in one zone (LRS, EBS, a zonal disk). Its pod can only run on a node in that zone.',
  zones: 'The disk is copied across zones (ZRS, a regional disk). Its pod can move to any of them.',
  any: "The volume isn't tied to a zone.",
  unknown: "k8s-buddy can't read the volume, or it isn't bound yet.",
};
const Pill = ({ p: [tone, text], title }) => (text ? html`<span class=${`pill ${tone}`} title=${title}>${text}</span>` : null);

const PICK = 'buddy.upgrade';
let picked = { tab: 'live', simulate: '', look: 'panels' }; // the open tab, the cluster to simulate, panels or galaxy
try { picked = { ...picked, ...JSON.parse(sessionStorage.getItem(PICK)) }; } catch { /* no storage */ }

let gen = 0;
export async function upgradeView(view, { current, monitored, open, drawer, toast, count }) {
  const g = ++gen;
  const clusters = monitored.filter((n) => inScope('clusters', n));
  mountScreen(view, html`<${Upgrade} key=${g} clusters=${clusters} monitored=${monitored} current=${current} open=${open} drawer=${drawer} toast=${toast} count=${count} />`);
}

// usePoll asks for url every few seconds and keeps the last good answer when one fails. Another url
// starts empty; an answer to an earlier one is dropped. Another turn (Refresh was pressed) asks again
// at once and keeps what is on screen until the answer is there.
function usePoll(url, turn, every = EVERY) {
  const asked = useRef(turn);
  const [got, setGot] = useState({});
  useEffect(() => {
    if (!url) return undefined;
    let live = true, timer;
    const ask = async () => {
      if (!document.hidden) {
        const fresh = asked.current !== turn ? '&fresh=1' : '';
        asked.current = turn;
        try { const data = await api(url + fresh); if (live) setGot({ url, turn, data, at: new Date() }); }
        catch (e) { if (live) setGot((g) => ({ ...(g.url === url ? g : {}), url, turn, error: clean(e) })); }
      }
      if (live) timer = setTimeout(ask, every);
    };
    ask();
    return () => { live = false; clearTimeout(timer); };
  }, [url, turn, every]);
  return got.url === url ? got : {};
}

function Upgrade({ clusters, monitored, open, drawer, toast, count }) {
  const scope = clusters.join(',');
  const [turn, setTurn] = useState(0);
  const { data: list, error, at, turn: answered } = usePoll(clusters.length ? '/api/upgrades?' + new URLSearchParams({ cluster: scope }) : null, turn);
  const busy = clusters.length > 0 && answered !== turn;
  const [mine, setMine] = useState(picked);
  const pick = (change) => { picked = { ...picked, ...change }; setMine(picked); try { sessionStorage.setItem(PICK, JSON.stringify(picked)); } catch { /* no storage */ } };
  const shell = (body) => html`<${Head} title=${TITLE} sub=${SUB}>${at ? html`<span class="muted small" id="upAt">Updated ${at.toLocaleTimeString()}</span>` : null}
    <button type="button" class="btn sm" id="upRefresh" title="Refresh now (it also updates on its own every 5s)" disabled=${busy} onClick=${() => setTurn((n) => n + 1)}>↻ Refresh</button><${Pickers} clusters=${monitored} /><//><${ScopeChip} total=${monitored.length} /><div class="up-view">${body}</div>`;
  if (!clusters.length) return shell(html`<div class="card empty">No cluster to show.</div>`);
  if (!list) return shell(html`<div class="card empty">${error || 'Looking at your clusters…'}</div>`);
  if (!list.length) return shell(html`<div class="card empty">No cluster is connected yet.</div>`);
  const names = list.map((c) => c.cluster).sort((a, b) => a.localeCompare(b));
  // Being upgraded: also one stopped halfway, and one whose last node was replaced a moment ago.
  const going = list.filter((c) => ['upgrading', 'draining', 'finishing', 'mixed'].includes(c.state) || (c.run && !c.run.ended));
  const active = going.filter((c) => !c.marked), marked = going.filter((c) => c.marked).sort((a, b) => a.cluster.localeCompare(b.cluster));
  // Marking only takes it out of this view. It comes back by itself when something new happens.
  const mark = async (name, undo) => {
    try { await post('/api/upgrade/done?' + new URLSearchParams({ cluster: name, ...(undo ? { undo: 1 } : {}) })); } catch (e) { toast(clean(e)); return; }
    if (!undo) toast(`${name} is marked as completed. It comes back if another node is drained, joins or changes version.`);
    setTurn((n) => n + 1); count();
  };
  const sim = names.includes(mine.simulate) ? mine.simulate : names.length === 1 ? names[0] : '';
  const galaxy = mine.look === 'galaxy';
  const tabs = html`<div class="tabs up-tabs" role="tablist">${[['live', 'Upgrading', active.length], ['simulate', 'Simulate']].map(([k, l, n]) => html`<button key=${k} type="button" role="tab" data-uptab=${k}
    aria-selected=${String(mine.tab === k)} class=${mine.tab === k ? 'on' : ''} onClick=${() => pick({ tab: k })}>${l}${n ? ` (${n})` : ''}</button>`)}</div>`;
  if (mine.tab === 'simulate') return shell(html`${tabs}
    <div class="up-preview"><label>Cluster <select class="input" id="upPreview" value=${sim} onChange=${(e) => pick({ simulate: e.target.value })}>
      <option value="">Pick a cluster…</option>${names.map((n) => html`<option key=${n} value=${n}>${n}</option>`)}</select></label>
      <span class="muted small">Drains each node on paper, with the pods and budgets as they are now. Nothing is changed.</span></div>
    ${sim ? html`<${Cluster} key=${'sim ' + sim} name=${sim} open=${open} turn=${turn} sim=${true} />` : null}`);
  active.sort((a, b) => a.cluster.localeCompare(b.cluster)); // each stays where it is while states change
  const hidden = marked.length ? html`<div class="up-marked small muted">Marked as completed: ${marked.map((c) => html`<span key=${c.cluster}>${c.cluster} <button type="button" class="btn small" data-unmark=${c.cluster} onClick=${() => mark(c.cluster, true)}>Show again</button></span>`)}</div>` : null;
  if (!active.length) return shell(html`${tabs}${hidden}<div class="card empty">No cluster is being upgraded right now. One shows up here by itself once a node is being drained or replaced.</div>`);
  return shell(html`${tabs}${hidden}
    <div class="up-look"><div class="seg">${[['panels', 'Panels'], ['galaxy', 'Galaxy']].map(([k, l]) => html`<button key=${k} type="button" data-look=${k} aria-pressed=${String(mine.look === k)} class=${mine.look === k ? 'on' : ''} onClick=${() => pick({ look: k })}>${l}</button>`)}</div></div>
    ${galaxy ? html`<${Galaxies} names=${active.map((c) => c.cluster)} open=${open} drawer=${drawer} mark=${mark} turn=${turn} close=${() => pick({ look: 'panels' })} />` : html`<div class="up-all">${active.map((c) => html`<div class="up-one" key=${c.cluster} data-cluster=${c.cluster}><${Cluster} name=${c.cluster} open=${open} turn=${turn} mark=${mark} /></div>`)}</div>`}`);
}

function Progress({ s }) {
  return html`<span class="up-prog" title=${movesTip(s)}><i style=${`width:${percent(s)}%`}></i></span>`;
}

// percent counts pod moves, not nodes: a full node is more work than an empty one, and a pod that
// lands on an old node moves again. A move counts once
// the new pod is ready, and it is only 100 when the upgrade is complete.
function percent(s) {
  const p = s.progress;
  const total = p ? p.moved + p.unseen + p.toGo : 0;
  if (s.state === 'complete') return 100;
  const part = total ? Math.max(0, p.moved + p.unseen - s.settling) / total : s.scope ? s.done / s.scope : 0;
  return Math.min(99, Math.round(100 * part));
}

function movesTip(s) {
  const p = s.progress;
  return [s.done > 0 && `${s.done} of ${s.scope} nodes on the new version${s.scope < s.nodes ? ` (the other ${s.nodes - s.scope} are surge nodes or in pools that aren't being upgraded)` : ''}`, s.settling && `${plural(s.settling, 'moved pod')} not ready yet`, p && `${p.moved} pod moves seen, about ${p.toGo} still to come`,
    p && p.unseen && `About ${p.unseen} more happened before k8s-buddy was watching`,
    p && p.again && `${plural(p.again, 'pod')} will probably move again (up to ${p.most} times): they'd land on a node that still has to be upgraded`,
    p && 'An estimate: nodes one after the other, each coming back empty. It is worked out again as pods move.'].filter(Boolean).join('\n');
}

// nodesText is where the nodes are, and at the end of the upgrade what it is still waiting for.
function nodesText(s) {
  if (s.state === 'idle') return s.progress && s.progress.moved ? 'the drain is over, moved pods ready' : plural(s.nodes, 'node');
  if (s.state === 'complete') return `all ${plural(s.scope, 'node')} upgraded, moved pods ready`;
  if (s.state !== 'finishing') return `${s.done} of ${s.scope} nodes done${(s.away || []).length ? `, ${s.away.length} being replaced` : ''}`;
  const at = (ph) => (s.nodeList || []).filter((n) => n.phase === ph).map((n) => n.name).join(', ');
  const back = [at('replacing'), ...(s.away || [])].filter(Boolean).join(', ');
  const leaving = (s.nodeList || []).filter((n) => n.phase === 'draining');
  return [s.done && (s.done === s.scope ? `all ${plural(s.scope, 'node')} upgraded` : `${s.done} of ${s.scope} nodes ready`),
    s.settling && `${plural(s.settling, 'moved pod')} not ready yet`,
    leaving.length && `${plural(leaving.reduce((t, n) => t + n.pods, 0), 'pod')} still to leave ${leaving.map((n) => n.name).join(', ')}`,
    at('drained') && `${at('drained')} emptied, still closed to pods`, back && `${back} being replaced`, at('down') && `${at('down')} not ready`, at('joining') && `${at('joining')} joining`].filter(Boolean).join(' · ');
}

function movesText(s) {
  const p = s.progress;
  if (!p || !(p.toGo + p.moved + p.unseen)) return '';
  const again = p.again ? `, ${p.again} of them more than once` : '';
  if (s.state === 'idle') return p.moved ? `${plural(p.moved, 'pod move')} done` : `about ${plural(p.toGo, 'pod move')} for ${plural(p.pods, 'pod')}${again}`;
  if (s.state === 'complete') return p.moved ? `${plural(p.moved, 'pod move')} seen` : '';
  if (s.state === 'finishing') return `${percent(s)}%`;
  return `${percent(s)}% · about ${Math.max(0, p.moved + p.unseen - s.settling)} of ${p.moved + p.unseen + p.toGo} pod moves`;
}

// Failing is what the access log of an ingress controller says, in the side drawer. With a service, only
// what failed for that one.
function Failing({ door, service, open }) {
  if (!door) return html`<div class="empty">This ingress controller isn't there any more.</div>`;
  const time = (t) => new Date(t).toLocaleTimeString(), of = (c) => (c.requests ? `${c.errors} of ${c.requests} requests failed` : 'no requests');
  const list = door.failures.filter((f) => !service || f.service === service), [ns, name] = service ? service.split('/') : [door.namespace, door.name];
  const row = (f, i, what) => html`<div class="up-fail" key=${i}>${what}<span class="small muted">×${f.count}<br />${ago(f.last)} ago</span></div>`;
  return html`<div class="up-fails">
    ${door.readable ? html`<dl class="kv"><dt>Last 5 minutes</dt><dd>${of(service ? door.services[service] || {} : door.recent)}</dd>${service ? html`<dt>Service</dt><dd>${service}</dd>` : html`<dt>Since ${time(door.since)}</dt><dd>${of(door.total)}</dd>`}</dl>` : null}
    ${door.problem || !door.readable ? html`<p>${door.problem || 'No access log lines that k8s-buddy can read. The access log may be turned off, or have a format of its own, so there is no error rate to show.'}</p>` : null}
    <p><button class="btn small" onClick=${() => open(ns, name)}>Open the service</button></p>
    ${door.readable ? html`<div class="section-title">Answered with a 5xx</div>${list.length ? list.map((f, i) => row(f, i, html`<span class="pill bad">${f.status}</span><span><b>${f.method || 'Unreadable request'} ${f.path}</b><br /><span class="small muted">${[f.host, f.service].filter(Boolean).join(' · ')}</span></span>`)) : html`<p class="muted">None since ${time(door.since)}.</p>`}` : null}
    ${door.reasons.length ? html`<div class="section-title">What nginx wrote in its error log${service ? ', for all services' : ''}</div>${door.reasons.map((f, i) => row(f, i, html`<span><b>${f.reason}</b><br /><span class="small muted">${f.host}</span></span>`))}` : null}
    <p class="small muted">Read from the controller's own logs while Galaxy is open, and kept for an hour in memory only. Client addresses and whatever follows a ? in a request are left out.${door.sampled ? ' This controller is too busy to read every line: these are counts of the newest ones.' : ''}</p>
  </div>`;
}

// Feed keeps asking about one cluster and hands its answers on. It shows nothing itself.
function Feed({ name, turn, give }) {
  const { data, error } = usePoll('/api/upgrade?' + new URLSearchParams({ cluster: name, node: '', pods: 1 }), turn, EVERY_GALAXY);
  const { data: errors } = usePoll('/api/upgrade/errors?' + new URLSearchParams({ cluster: name }), turn, EVERY_LOGS);
  useEffect(() => { if (data || error) give(name, { ...(data ? { d: data } : {}), error }); }, [data, error]);
  useEffect(() => { if (errors) give(name, { errors }); }, [errors]);
  return null;
}

// Galaxies shows all the clusters being upgraded in one sky.
function Galaxies({ names, open, drawer, mark, turn, close }) {
  const [got, setGot] = useState({});
  const give = (name, news) => setGot((old) => ({ ...old, [name]: { ...old[name], ...news } }));
  const list = names.map((name) => {
    const { d, error, errors } = got[name] || {};
    return d && d.status === 'ok' ? { name, d, error, errors, state: STATE[d.state][1], moves: movesText(d), percent: percent(d) } : { name, d, error };
  });
  const known = list.filter((c) => c.state), many = names.length > 1;
  const events = known.flatMap((c) => c.d.events.map((e) => ({ ...e, cluster: many ? c.name : '' }))).sort((a, b) => new Date(b.at) - new Date(a.at)).slice(0, 200);
  const go = (cluster, kind, namespace, name) => open(kind, { cluster, namespace, name });
  const unmet = (cluster) => drawer({
    eyebrow: html`<span class="pill warn">Workloads</span>${cluster}`, title: 'Not at the desired state',
    tabs: [{ label: 'Workloads', live: true, load: async () => {
      const d = await api('/api/upgrade?' + new URLSearchParams({ cluster }));
      return d.status === 'ok' ? html`<${UnmetList} d=${d} go=${(kind, ns, n) => go(cluster, kind, ns, n)} />` : html`<div class="empty">${d.error || 'Still loading this cluster…'}</div>`;
    } }],
  });
  const requests = (cluster, namespace, name, service) => drawer({
    eyebrow: html`<span class="pill accent">Ingress controller</span>${cluster} · ${namespace}`, title: name,
    tabs: [{ label: 'Failing requests', live: true, load: async () => {
      const door = (await api('/api/upgrade/errors?' + new URLSearchParams({ cluster }))).find((e) => e.namespace === namespace && e.name === name);
      return html`<${Failing} door=${door} service=${service} open=${(ns, n) => go(cluster, 'services', ns, n)} />`;
    } }],
  });
  return html`${names.map((n) => html`<${Feed} key=${n} name=${n} turn=${turn} give=${give} />`)}
    <${Galaxy} list=${list} go=${go} requests=${requests} unmet=${unmet} mark=${mark} events=${eventList({ events }, true)} close=${close} />`;
}

function Cluster({ name, open, sim, turn, mark }) {
  const [node, setNode] = useState('');
  const url = '/api/upgrade?' + new URLSearchParams({ cluster: name, node, ...(sim ? { simulate: 1 } : {}) });
  const { data, error } = usePoll(url, turn);
  // While the answer for a newly picked node is on its way, the last one stays on screen.
  const last = useRef(null);
  if (data) last.current = data;
  const d = data || last.current;
  if (!d) return html`<div class="card empty">${error || 'Working out what a drain would do…'}</div>`;
  if (d.status !== 'ok') return html`<div class="card empty">${d.status === 'loading' ? 'Still loading this cluster…' : d.error || 'This cluster can\'t be reached.'}</div>`;
  const go = (kind, namespace, n) => open(kind, { cluster: name, namespace, name: n });
  // The Upgrading tab shows only what is happening: a node opens there while it is being emptied, to
  // show what is left on it. Where pods would go is for the Simulate tab.
  const emptying = (n) => ['draining', 'drained', 'replacing'].includes(n.phase);
  const sel = d.nodeList.find((n) => n.name === node && (sim || emptying(n)));
  const pick = (n) => (sim || emptying(d.nodeList.find((x) => x.name === n)) ? setNode(n === node ? '' : n) : go('nodes', '', n));
  const notes = d.unavailable.map((u) => (u.reason === 'loading' ? `Reading ${u.cluster}…` : `Can't read ${u.cluster} (${u.reason})${sim ? ': left out of the preview' : ''}.`));
  if (error) notes.unshift(`Couldn't refresh: ${error}. Showing the last answer.`);
  if (d.error) notes.unshift('The API server isn\'t answering, normal for a moment while the control plane is upgraded. Showing what was last known.');
  return html`
    ${notes.length ? html`<div class="q-banner" title=${d.error || ''}><div>${notes.map((t) => html`<div key=${t}>${t}</div>`)}</div></div>` : null}
    <div class="up-grid">
      <${Status} d=${d} sim=${sim} mark=${mark} />
      ${sim ? null : html`<${Unmet} d=${d} go=${go} />`}
      ${sim ? html`<${Risks} d=${d} go=${go} />` : html`<${Holding} d=${d} go=${go} />`}
      <${Nodes} d=${d} sim=${sim} node=${sel ? node : ''} pick=${pick} />
      <${Doors} d=${d} />
      ${sel ? html`<${Drain} key=${sel.name} n=${sel} sim=${sim} ready=${!!data} go=${go} close=${() => setNode('')} />` : null}
      ${sim ? null : html`<${Moves} d=${d} go=${go} />`}
      <${Budgets} d=${d} go=${go} sim=${sim} />
      ${sim ? html`<${Disks} d=${d} />` : null}
      ${sim ? null : html`<${Events} d=${d} />`}
    </div>`;
}

// Panel is one box of the grid: a title with a short count, and a body that scrolls by itself.
function Panel({ id, title, info, tip, wide, full, empty, actions, children }) {
  return html`<section class=${`card up-panel ${wide ? 'wide' : ''} ${full ? 'full' : ''}`} data-panel=${id}>
    <header title=${tip}><b>${title}</b>${info ? html`<span class="muted small">${info}</span>` : null}<span class="spacer"></span>${actions}</header>
    <div class="up-body">${empty ? html`<div class="up-none muted small">${empty}</div>` : children}</div></section>`;
}

// Row is one line of a panel: what it is, how it is, and a second line only where it says something.
function Row({ name, sub, pill, right, why, onClick }) {
  const inner = html`<div class="up-row-top"><b title=${name}>${name}</b>${pill}<span class="spacer"></span>${right}</div>
    ${sub ? html`<div class="muted small up-cut" title=${sub}>${sub}</div>` : null}${why ? html`<div class="small up-clamp" title=${why}>${why}</div>` : null}`;
  return onClick ? html`<button type="button" class="up-row" onClick=${onClick}>${inner}</button>` : html`<div class="up-row">${inner}</div>`;
}

function Status({ d, sim, mark }) {
  const ahead = d.nodeList.filter((n) => n.phase !== 'done' && n.phase !== 'joining');
  const sum = (k) => ahead.reduce((t, n) => t + n[k], 0);
  const run = d.run;
  const tiles = [
    ['Nodes blocked', ahead.filter((n) => n.blocked).length, 'bad', `Nodes whose drain gets stuck: a disruption budget holds ${plural(sum('blocked'), 'pod')} there. One that only waits for a starting pod isn't counted.`],
    ['Pods lost', sum('lost'), 'bad', "Pods that won't come back after a drain, or leave their data behind on the node."],
    ['Pods waiting', sum('waits'), 'warn', "Pods that would be Pending until a new or upgraded node is there. Providers usually add a spare node first, which helps if it's in the right zone."],
    ['Single pods', sum('singles'), 'warn', "Pods that are their workload's only one: down while they move."],
  ];
  return html`<section class="card up-panel full up-status" data-panel="status">
    <div class="up-now" title=${[STATE_TEXT[d.state], ...d.signals].join('\n')}>
      <div class="up-row-top"><${Pill} p=${STATE[d.state]} /><b>${d.cluster}</b><span class="muted small">${nodesText(d)}</span><span class="spacer"></span><span class="small" title=${movesTip(d)}>${movesText(d)}</span>${sim ? null : html`<button type="button" class="btn small" data-mark=${d.cluster} title="Take this cluster out of the view. Nothing changes in the cluster, and it comes back when something new happens." onClick=${() => mark(d.cluster)}>Mark completed</button>`}</div>
      ${d.state === 'idle' ? null : html`<${Progress} s=${d} />`}
      <div class="muted small up-cut">${d.version}${run ? (run.ended ? ` · ended ${ago(run.ended)} ago, took ${dur((new Date(run.ended) - new Date(run.started)) / 1000)}` : ` · watched for ${ago(run.started)}`) : ''}${d.signals.length ? ` · ${d.signals[0]}` : ''}</div>
    </div>
    ${sim && tiles.map(([label, n, tone, tip]) => html`<div class=${`up-tile ${n ? tone : ''}`} key=${label} title=${`${tip}\nNodes still to go, each simulated on its own with the others as they are now.`}><b>${n}</b><span class="small muted">${label}</span></div>`)}
  </section>`;
}

const RISK = { budget: 'Budget', zone: 'One-zone disk', local: 'Disk on the node' };

// Risks answers "would this get stuck?" in one place.
function Risks({ d, go }) {
  const stuck = d.risks.filter((r) => r.level === 'stuck').length;
  const reading = d.unavailable.some((u) => u.reason === 'loading'), blind = d.unavailable.length > 0;
  const title = stuck ? 'This upgrade may get stuck' : d.risks.length ? 'It should get through, with some waiting' : reading ? 'Working out whether it would get stuck…' : blind ? "Can't tell whether it would get stuck" : 'Nothing looks like it would get stuck';
  return html`<${RiskList} id="risks" title=${title} tone=${stuck ? 'bad' : reading ? '' : d.risks.length || blind ? 'warn' : 'ok'} risks=${d.risks} go=${go}
    tip="A prediction from the pods, budgets, disks and nodes as they are now. A pool's zones are taken from the nodes it has." />`;
}

// Holding is what stops a drain that is going on right now: budgets that refuse to let its pods go.
// Unmet lists the workloads that don't have what they ask for, whether or not the upgrade is why.
const KIND = { deployments: 'Deployment', statefulsets: 'StatefulSet', daemonsets: 'DaemonSet' };
function UnmetList({ d, go }) {
  return html`${d.unread.length ? html`<p class="small muted">Can't read ${d.unread.join(', ')}: they are left out.</p>` : null}
    ${d.unmet.map((w) => html`<button type="button" class="up-unmet" key=${`${w.kind}/${w.namespace}/${w.name}`} onClick=${() => go(w.kind, w.namespace, w.name)}>
      <span class=${`pill ${w.ready ? 'warn' : 'bad'}`}>${w.ready}/${w.desired}</span><span><b>${w.name}</b> <span class="small muted">${KIND[w.kind]} · ${w.namespace}</span></span>
      <span class="small muted">${[w.ready < w.desired && `${plural(w.desired - w.ready, 'pod')} not ready`, w.old && `${plural(w.old, 'old pod')} to replace`].filter(Boolean).join(' · ')}</span></button>`)}
    ${d.unmet.length ? null : html`<p class="small muted">${d.workloads ? `All ${d.workloads} have the pods they ask for.` : 'Nothing to show.'}</p>`}`;
}
function Unmet({ d, go }) {
  if (!d.unmet.length && !d.unread.length) return null;
  return html`<${Panel} id="unmet" full=${true} title="Not at the desired state" info=${d.unmet.length ? `${d.unmet.length} of ${d.workloads} workloads` : ''} tip="Workloads without all the ready pods they ask for, or still rolling out, whether or not the upgrade is why"><${UnmetList} d=${d} go=${go} /><//>`;
}

function Holding({ d, go }) {
  const draining = d.nodeList.filter((n) => n.phase === 'draining').map((n) => n.name);
  const risks = d.risks.filter((r) => r.kind === 'budget').map((r) => ({ ...r, nodes: r.nodes.filter((n) => draining.includes(n)) })).filter((r) => r.nodes.length);
  if (!risks.length) return null;
  const stuck = risks.some((r) => r.level === 'stuck');
  return html`<${RiskList} id="holding" title=${stuck ? 'A drain is stuck' : 'A drain is waiting for pods to be ready'} tone=${stuck ? 'bad' : 'warn'} risks=${risks} go=${go} />`;
}

function RiskList({ id, title, tone, tip, risks, go }) {
  return html`<section class=${`card up-panel full up-risks ${tone}`} data-panel=${id}>
    <header title=${tip}><b>${title}</b></header>
    ${risks.length ? html`<div class="up-body up-cols">${risks.map((r) => html`<${Row} key=${r.kind + r.namespace + r.name} name=${r.name}
      pill=${html`<span class=${`pill ${r.level === 'stuck' ? 'bad' : 'warn'}`}>${RISK[r.kind]}</span>`} sub=${`${r.namespace} · on ${r.nodes.join(', ')}`} why=${r.text}
      onClick=${r.name.includes(', ') ? null : () => go(r.kind === 'budget' ? 'pdbs' : 'pods', r.namespace, r.name)} />`)}</div>` : null}</section>`;
}

function Nodes({ d, sim, node, pick }) {
  return html`<${Panel} id="nodes" title="Nodes" info=${sim ? 'click one to see where its pods go' : ''} wide>
    ${d.pools.map((p) => {
      const nodes = d.nodeList.filter((n) => n.pool === p.name);
      const zones = d.zones.filter((z) => nodes.some((n) => (n.zone || '') === z));
      return html`<div class="up-pool" key=${p.name}>
        <div class="small"><b>${p.name}</b> <span class="muted">${p.versions.join(' · ')}${p.mixed ? ` · ${p.done}/${p.nodes - (p.surge || 0)} done` : ''}</span></div>
        <div class="up-zones">${zones.map((z) => html`<div class="up-zone" key=${z}>
          ${zones.length > 1 || z ? html`<div class="up-zone-name">${z ? `Zone ${z}` : 'No zone'}</div>` : null}
          <div class="up-nodes">${nodes.filter((n) => (n.zone || '') === z).map((n) => html`<${Node} key=${n.name} n=${n} sim=${sim} on=${n.name === node} dim=${sim && !!node && n.name !== node && !n.arrivals} pick=${pick} />`)}</div>
        </div>`)}</div></div>`;
    })}<//>`;
}

function Node({ n, sim, on, dim, pick }) {
  const held = sim || n.phase === 'draining'; // on any other node it is only a prediction
  const tip = [n.name, `kubelet ${n.kubelet}`, n.os, `Kernel ${n.kernel}`, n.image && `Image ${n.image}`, `${n.disks}${n.slots >= 0 ? ` of ${n.slots}` : ''} disks attached`,
    PHASE[n.phase][1] && `${PHASE[n.phase][1]}${n.since ? ` for ${ago(n.since)}` : ''}`].filter(Boolean).join('\n');
  return html`<button type="button" class=${`up-node ph-${n.phase} ${on ? 'on' : ''} ${dim ? 'dim' : ''}`} data-node=${n.name} title=${tip} onClick=${() => pick(n.name)}>
    <span class="up-node-name">${n.name}</span>
    <span class="up-node-tags">${n.surge ? html`<span class="pill accent" title="An extra node that holds pods during the upgrade, normally removed at the end">Surge</span>` : null}<${Pill} p=${PHASE[n.phase]} />${sim && n.arrivals ? html`<span class="pill accent">+${n.arrivals}</span>` : null}
      <span class="small muted">${plural(n.pods, 'pod')}</span>${held && n.blocked ? html`<span class="up-bad">${n.blocked} blocked</span>` : null}${held && n.held ? html`<span class="up-warn" title="Their budget lets them go once a pod that is starting is ready">${n.held} on hold</span>` : null}${sim && n.lost ? html`<span class="up-bad">${n.lost} lost</span>` : null}${sim && n.waits ? html`<span class="up-warn">${n.waits} waiting</span>` : null}</span>
  </button>`;
}

const volumeTip = (v) => `${v.claim}${v.class ? ` · class ${v.class}` : ''}${v.sku ? ` · ${v.sku}` : ''}\n${REACH_TIP[v.reach]}`;
const Volume = ({ v }) => html`<span class=${`up-vol ${v.reach}`} title=${volumeTip(v)}>${v.redundancy || v.sku || v.class || 'disk'} · ${v.reach === 'zone' ? v.zones[0] : REACH[v.reach]}</span>`;
const volumes = (list) => (list || []).map((v) => html`<${Volume} key=${v.claim} v=${v} />`);

function Drain({ n, sim, ready, go, close }) {
  // Outside the simulation only a refused eviction is a fact: what else would happen isn't shown.
  const fact = (p) => sim || p.verdict === 'blocked' || p.verdict === 'held';
  const one = n.drain.oneByOne || [];
  return html`<${Panel} id="drain" full title=${!sim ? `Left on ${n.name}` : `If ${n.name} is drained now`} info=${sim && one.length ? `one pod at a time for ${one.join(', ')}` : ''}
    actions=${html`<button type="button" class="btn sm" onClick=${() => go('nodes', '', n.name)}>Open node</button><button type="button" class="btn sm" onClick=${close}>Close</button>`}
    empty=${!ready ? 'Working it out…' : !n.drain.pods.length ? sim ? 'Nothing to move: only DaemonSet and static pods run here.' : 'Nothing left but DaemonSet and static pods.' : ''}>
    <div class="up-cols">${n.drain.pods.map((p) => html`<${Row} key=${p.namespace + '/' + p.name} name=${p.name} pill=${fact(p) ? html`<${Pill} p=${VERDICT[p.verdict]} />` : null} right=${volumes(p.volumes)}
      sub=${[p.namespace, sim && p.to && `→ ${p.to}`, p.single && 'only pod', p.budget && `budget ${p.budget}`, ...(p.rules || [])].filter(Boolean).join(' · ')} why=${fact(p) ? p.why : ''} onClick=${() => go('pods', p.namespace, p.name)} />`)}</div><//>`;
}

function Doors({ d }) {
  const bad = d.entries.filter((e) => e.health !== 'ok').length;
  return html`<${Panel} id="doors" title="Ingress and gateways" info=${d.entries.length ? (bad ? `${bad} of ${d.entries.length} to look at` : 'all fine') : ''} tip="Judged by their pods, budgets and addresses. No traffic is sent."
    empty=${d.entries.length ? '' : 'No ingress controller or gateway found.'}>
    ${d.entries.map((e) => html`<${Row} key=${e.kind + e.namespace + e.name} name=${e.name} pill=${html`<span class=${`dot ${e.health}`}></span>`}
      right=${e.total ? html`<span class="small">${e.ready}/${e.total} ready</span>` : null}
      sub=${[e.namespace, e.kind === 'gateway' ? 'gateway' : e.controller, e.internal && 'internal', plural(e.routes, 'route'), ...e.addresses, e.least >= 0 && e.total && `fewest ready ${e.least}`, e.downSec && `none for ${dur(e.downSec)}`].filter(Boolean).join(' · ')}
      why=${e.notes.join(' ')} />`)}<//>`;
}

function Moves({ d, go }) {
  const open = d.moves.filter((m) => m.state !== 'ready' && m.state !== 'covered');
  const rows = [...open, ...d.moves.filter((m) => !open.includes(m))];
  return html`<${Panel} id="moves" title="Moved pods" info=${rows.length ? (open.length ? `${open.length} of ${rows.length} not ready` : `all ${rows.length} settled`) : ''} empty=${rows.length ? '' : 'No pod has had to leave a node yet.'}>
    ${rows.map((m) => html`<${Row} key=${m.pod + m.leftAt} name=${m.newPod || m.pod} pill=${html`<${Pill} p=${MOVE[m.state]} />`}
      right=${html`<span class="small muted">${m.readyAt ? dur((new Date(m.readyAt) - new Date(m.leftAt)) / 1000) : `for ${ago(m.leftAt)}`}</span>`}
      sub=${`${m.from} → ${m.to || '?'}${(m.volumes || []).map((v) => ` · ${v.redundancy || v.class || 'disk'}, ${v.reach === 'zone' ? v.zones[0] : REACH[v.reach]}`).join('')}`} why=${m.why}
      onClick=${m.newPod ? () => go('pods', m.namespace, m.newPod) : null} />`)}<//>`;
}

function Budgets({ d, go, sim }) {
  const bad = d.budgets.filter((b) => (b.verdict === 'never' || b.verdict === 'now') && b.ahead).length;
  const unread = d.unavailable.find((u) => u.cluster === 'disruption budgets');
  return html`<${Panel} id="budgets" title="Disruption budgets" info=${d.budgets.length ? `${bad} of ${d.budgets.length} refuse an eviction now` : ''}
    empty=${d.budgets.length ? '' : unread && unread.reason === 'loading' ? 'Reading them…' : unread ? "Not known: k8s-buddy can't read them here." : 'None: a drain takes every pod off a node at once.'}>
    ${d.budgets.map((b) => html`<${Row} key=${b.namespace + '/' + b.name} name=${b.name} why=${b.verdict === 'now' && b.ahead ? b.why : ''} pill=${html`<${Pill} p=${BUDGET[b.verdict]} title=${b.why} />`}
      right=${html`<span class="small muted" title="Healthy pods of all it covers">${b.healthy}/${b.expected}</span>`}
      sub=${`${b.namespace} · ${b.rule} · ${b.allowed} can leave now · ${b.ahead ? `on ${plural(b.ahead, 'node')}${sim ? '' : ' to go'}` : 'no node to go'}`} onClick=${() => go('pdbs', b.namespace, b.name)} />`)}<//>`;
}

function Disks({ d }) {
  const stuck = d.disks.reduce((t, v) => t + v.stuck, 0);
  return html`<${Panel} id="disks" title="Disks" info=${stuck ? `${stuck} with no node to go to now` : ''} empty=${d.disks.length ? '' : 'No pod that would move uses a volume.'}>
    ${d.disks.map((v) => html`<${Row} key=${v.class + v.sku + v.redundancy + v.reach + v.shared} name=${v.class || '(no class)'} pill=${html`<span class=${`up-vol ${v.reach}`} title=${REACH_TIP[v.reach]}>${v.redundancy ? `${v.redundancy} · ` : ''}${REACH[v.reach]}</span>`}
      right=${html`<span class="small">${v.volumes}${v.stuck ? html` · <span class="up-warn">${v.stuck} stuck</span>` : null}</span>`} sub=${[v.sku, v.shared && 'shared between nodes'].filter(Boolean).join(' · ')} />`)}<//>`;
}

// One line per event keeps only the end of the node's name, or it would hide what happened.
const eventList = (d, line) => (d.events.length ? html`<div class="up-events">${d.events.map((e, i) => html`<div key=${e.at + i} title=${`${new Date(e.at).toLocaleString()}\n${[e.cluster, e.node].filter(Boolean).join(' ')}${e.cluster || e.node ? ': ' : ''}${e.text}`}><span class="muted">${ago(e.at)}</span>
  <span class=${`dot ${e.tone === 'ok' ? '' : e.tone || 'neutral'}`}></span><span>${line ? html`${e.node ? html`<b>…${e.node.slice(-6)}</b> ` : null}${e.text}` : html`${e.cluster ? html`<span class="muted">${e.cluster}</span> ` : null}${e.node ? html`<b>${e.node}</b> ` : null}${e.text}`}</span></div>`)}</div>` : html`<div class="muted small">Nothing yet since k8s-buddy started.</div>`);

function Events({ d }) {
  return html`<${Panel} id="events" title="What happened" tip="Since k8s-buddy started, newest first" empty=${d.events.length ? '' : 'Nothing yet since k8s-buddy started.'}>${eventList(d)}<//>`;
}
