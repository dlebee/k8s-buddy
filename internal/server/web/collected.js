// Collected logs: search what local log collection kept on this computer (Settings → Log collection).
// Deleted pods and earlier runs of restarted containers are what people come here for, so the pod
// list marks the gone ones and the container list says how often a live one restarted.
import { api } from '/static/common.js';
import { ansi, stamp, LEVEL } from '/static/logs.js';
import { html, mountScreen, useState, useRef, useEffect, useLayoutEffect } from '/static/ui.js';
import { Head } from '/static/components.js';

const PAGE = 500;
const RANGES = [['1h', 'Last hour', 3600], ['6h', 'Last 6 hours', 21600], ['24h', 'Last 24 hours', 86400], ['7d', 'Last 7 days', 604800], ['90d', 'Everything kept', Infinity]];
const uniq = (xs) => [...new Set(xs)].sort();

let viewGen = 0;

// params (from #logs?…): c (cluster), ns, pod (a pod, or the start of pod names, e.g. "web-"),
// container. Not "cluster"/"namespace": the router takes those for the global scope.
export async function collectedView(view, { current, params }) {
  const gen = ++viewGen;
  const [s, cs] = await Promise.all([api('/api/settings'), api('/api/collected-logs/containers')]);
  if (current() !== 'logs' || gen !== viewGen) return;
  const lc = s.logCollection || {};
  const sub = lc.enabled
    ? `Logs of the namespaces picked in Settings → Log collection, kept on this computer for ${lc.retentionDays} day${lc.retentionDays === 1 ? '' : 's'}, deleted pods and earlier container runs included.`
    : 'Log collection is off: these are the logs collected while it was on.';
  if (!cs.containers.length) {
    mountScreen(view, html`<${Head} title="Collected logs" sub=${sub} /><div class="card empty"><span class="big">📜</span>${lc.enabled
      ? (Object.keys(lc.namespaces || {}).length ? 'Nothing collected yet. Lines show up here within a minute of being logged.' : 'No namespaces picked yet: choose which to collect, per cluster.')
      : 'No logs collected. Turn log collection on and pick the namespaces to keep.'}<br /><a class="btn sm" style="margin-top:10px" href="#settings?tab=logs">Open Log collection settings</a></div>`);
    return;
  }
  const all = cs.containers;
  const f = { c: params?.get('c') || '', ns: params?.get('ns') || '', pod: params?.get('pod') || '', container: params?.get('container') || '', q: '', since: '24h' };
  const clusters = uniq(all.map((x) => x.cluster));
  if (f.c && !clusters.includes(f.c)) f.c = '';
  if (!f.c && clusters.length === 1) f.c = clusters[0];
  fitSince(all, f);
  mountScreen(view, html`<${Head} title="Collected logs" sub=${sub}><a class="btn sm" href="#settings?tab=logs">Settings</a><//>
    <${Collected} key=${gen} all=${all} clusters=${clusters} first=${normalize(all, f).f} current=${current} />`);
}

// A pod picked from a drawer may be gone or older than the window: widen it to reach the pod.
function fitSince(all, f) {
  const podLast = (pod) => Math.max(0, ...all.filter((x) => (!f.c || x.cluster === f.c) && (!f.ns || x.namespace === f.ns)
    && (x.pod === pod || (pod.endsWith('-') && x.pod.startsWith(pod)))).map((x) => +new Date(x.last)));
  if (!f.pod || !podLast(f.pod)) return;
  const age = (Date.now() - podLast(f.pod)) / 1000;
  const r = RANGES.find(([, , sec]) => sec > age) || RANGES.at(-1);
  if (RANGES.findIndex(([k]) => k === r[0]) > RANGES.findIndex(([k]) => k === f.since)) f.since = r[0];
}

// normalize works out the four dropdowns from the containers that match the choices above each
// one, dropping a choice that no longer fits. It returns the choices as kept and what the
// dropdowns list.
function normalize(all, f0) {
  const f = { ...f0 };
  const inC = all.filter((x) => !f.c || x.cluster === f.c);
  const nss = uniq(inC.map((x) => x.namespace));
  if (f.ns && !nss.includes(f.ns)) f.ns = '';
  const inNs = inC.filter((x) => !f.ns || x.namespace === f.ns);
  const pods = new Map();
  for (const x of inNs) {
    // gone: true or false when the cluster said so; missing while it isn't connected. A name
    // in several namespaces counts as running if any of them runs.
    const p = pods.get(x.pod) || { name: x.pod, gone: x.gone, last: 0, restarts: 0 };
    if (x.gone === false) p.gone = false;
    else if (x.gone === true && p.gone === undefined) p.gone = true;
    p.last = Math.max(p.last, +new Date(x.last));
    p.restarts += x.restarts || 0;
    pods.set(x.pod, p);
  }
  const exact = pods.has(f.pod);
  if (f.pod && !exact && !(f.pod.endsWith('-') && [...pods.keys()].some((p) => p.startsWith(f.pod)))) f.pod = '';
  const inPod = inNs.filter((x) => !f.pod || x.pod === f.pod || (!exact && x.pod.startsWith(f.pod)));
  const ctrs = new Map();
  for (const x of inPod) ctrs.set(x.container, (ctrs.get(x.container) || 0) + (x.restarts || 0));
  if (f.container && !ctrs.has(f.container)) f.container = '';
  return {
    f, nss, pods, ctrs, exact,
    restarts: !exact ? 0 : f.container ? ctrs.get(f.container) || 0 : [...ctrs.values()].reduce((a, b) => a + b, 0),
    goneOnly: f.pod && exact && pods.get(f.pod)?.gone,
  };
}

// CLine is one collected line. exact: one pod is picked, so the pod column is left out; container:
// one container is picked, so the container column is left out.
function CLine({ l, exact, container }) {
  const lvl = LEVEL.find(([re]) => re.test(l.text))?.[1] || '';
  return html`<div class=${`lg-l ${lvl}`}><s title=${new Date(l.time).toLocaleString()}>${stamp(l.time)}</s>${!exact ? html`<b title=${`${l.cluster} · ${l.namespace}`}>${l.pod}</b>` : null}${container ? null : html`<i>${l.container}</i>`}<span>${ansi(l.text)}</span></div>`;
}

function Collected({ all, clusters, first, current }) {
  const [f, setF] = useState(first);
  const [wrap, setWrap] = useState(true);
  const [status, setStatus] = useState('');
  // shown: the last search's result as drawn: its lines (oldest first), whether older ones match
  // too, and the choices it was made with, which decide the pod and container columns. null until
  // the first search answers.
  const [shown, setShown] = useState(null);
  const qRef = useRef(null);
  const outRef = useRef(null);
  // lines: the lines shown, for "Load older lines" to page back from. key numbers lines for Preact:
  // up for a new search, down for older pages put in front, so a line keeps its key. keep: where to
  // scroll once the result is drawn.
  const S = useRef({ lines: [], more: false, seq: 0, alive: true, key: 0, keep: -1 });
  const s = S.current;
  useEffect(() => () => { s.alive = false; }, []);
  const info = normalize(all, f);

  const note = (inf) => [
    inf.goneOnly ? 'this pod is gone: these lines are all that is left of it' : '',
    inf.restarts ? `restarted ${inf.restarts}×: earlier runs are in the lines, in time order` : '',
  ].filter(Boolean).join(' · ');
  // draw shows the lines in s.lines with the choices they were searched with.
  const draw = (ff, inf) => {
    setShown({ lines: s.lines, more: s.more, ff, exact: inf.exact });
    setStatus([`${s.lines.length} line${s.lines.length === 1 ? '' : 's'}${s.more ? ', older ones match too' : ''}`, note(inf)].filter(Boolean).join(' · '));
  };
  // Keep the choices in the address, so a reload or the back button returns to them.
  const remember = (ff) => {
    const p = new URLSearchParams(Object.entries({ c: ff.c, ns: ff.ns, pod: ff.pod, container: ff.container }).filter(([, v]) => v));
    history.replaceState(null, '', '#logs' + (p.toString() ? '?' + p : ''));
  };
  // search loads the newest PAGE lines for the choices, or the PAGE before the oldest shown. Only
  // the latest search is shown, and none once the user has left the screen.
  const search = async (ff, older = false) => {
    const q = new URLSearchParams(Object.entries({ cluster: ff.c, namespace: ff.ns, pod: ff.pod, container: ff.container, q: ff.q, since: ff.since }).filter(([, v]) => v));
    q.set('limit', PAGE);
    if (older && s.lines.length) q.set('until', s.lines[0].time);
    if (!older) remember(ff);
    const me = ++s.seq;
    setStatus('Searching…');
    let r;
    try { r = await api('/api/collected-logs?' + q); } catch (e) { if (s.alive && me === s.seq) setStatus(e.message.replace(/^\d+ /, '')); return; }
    if (!s.alive || current() !== 'logs' || me !== s.seq) return;
    const got = r.lines.reverse(); // oldest first on screen
    if (older) { let k = s.lines[0]?.key ?? 0; for (let i = got.length - 1; i >= 0; i--) got[i].key = --k; } else for (const l of got) l.key = ++s.key;
    s.lines = older ? got.concat(s.lines) : got;
    s.more = r.more;
    // Older lines go on top: keep the lines on screen where they are. A new search starts at the end.
    const out = outRef.current;
    s.keep = older ? out.scrollHeight - out.scrollTop : -1;
    draw(ff, normalize(all, ff));
  };
  useEffect(() => { search(f); }, []);
  useLayoutEffect(() => {
    const out = outRef.current;
    if (!shown || !out) return;
    out.scrollTop = s.keep < 0 ? out.scrollHeight : out.scrollHeight - s.keep;
  }, [shown]);

  const pick = (k) => (e) => {
    const next = { ...f, [k]: e.target.value };
    if (k === 'c') next.ns = next.pod = next.container = '';
    if (k === 'ns') next.pod = next.container = '';
    if (k === 'pod') { next.container = ''; fitSince(all, next); }
    const kept = normalize(all, next).f;
    setF(kept);
    search(kept);
  };
  const submit = (e) => { e.preventDefault(); const next = { ...f, q: qRef.current.value.trim() }; setF(next); search(next); };

  // A line's element is made once per way of showing it, so a re-render (a new status, Wrap, a
  // picker) leaves the drawn lines alone.
  const lineVN = (l) => {
    const how = `${shown.exact}|${shown.ff.container}`;
    if (l.how !== how) { l.how = how; l.vn = html`<${CLine} key=${l.key} l=${l} exact=${shown.exact} container=${shown.ff.container} />`; }
    return l.vn;
  };
  const byName = (a, b) => a.name.localeCompare(b.name);
  const pods = [...info.pods.values()];
  const live = pods.filter((p) => p.gone === false).sort(byName), gone = pods.filter((p) => p.gone === true).sort((a, b) => b.last - a.last);
  const unknown = pods.filter((p) => p.gone === undefined).sort(byName);
  const podOpt = (p) => html`<option key=${p.name} value=${p.name}>${p.name}${p.gone ? ` · gone, last ${stamp(new Date(p.last).toISOString())}` : p.restarts ? ` · ↻ ${p.restarts}` : ''}</option>`;
  return html`<div class="lg">
    <form class="lg-bar" data-l="form" onSubmit=${submit}>
      <select class="lg-sel" data-l="c" title="Cluster" value=${f.c} onChange=${pick('c')}><option value="">All clusters</option>${clusters.map((c) => html`<option key=${c}>${c}</option>`)}</select>
      <select class="lg-sel" data-l="ns" title="Namespace" value=${f.ns} onChange=${pick('ns')}><option value="">All namespaces</option>${info.nss.map((n) => html`<option key=${n}>${n}</option>`)}</select>
      <select class="lg-sel" data-l="pod" title="Pod" value=${f.pod} onChange=${pick('pod')}>
        <option value="">All pods (${info.pods.size})</option>
        ${f.pod && !info.exact ? html`<option value=${f.pod}>${f.pod}* (every pod)</option>` : null}
        ${live.length ? html`<optgroup label="Running">${live.map(podOpt)}</optgroup>` : null}
        ${gone.length ? html`<optgroup label="Gone (deleted pods)">${gone.map(podOpt)}</optgroup>` : null}
        ${unknown.length ? html`<optgroup label="Cluster not connected">${unknown.map(podOpt)}</optgroup>` : null}
      </select>
      <select class="lg-sel" data-l="container" title="Container" value=${f.container} onChange=${pick('container')}><option value="">All containers</option>${[...info.ctrs].sort().map(([n, r]) => html`<option key=${n} value=${n}>${n}${info.exact && r ? ` · restarted ${r}×` : ''}</option>`)}</select>
      <select class="lg-sel" data-l="since" title="Time range" value=${f.since} onChange=${pick('since')}>${RANGES.map(([v, l]) => html`<option key=${v} value=${v}>${l}</option>`)}</select>
      <input class="input lg-q" data-l="q" ref=${qRef} placeholder="Search text…" spellcheck=${false} autocomplete="off" style="width:200px" />
      <button class="btn sm primary" type="submit">Search</button>
      <span class="spacer"></span>
      <label class="lg-chk"><input type="checkbox" role="switch" data-l="wrap" checked=${wrap} onChange=${(e) => setWrap(e.target.checked)} /> Wrap</label>
    </form>
    <div class="lg-status muted" data-l="status">${status}</div>
    <div class=${wrap ? 'lg-out wrap' : 'lg-out'} data-l="out" ref=${outRef}>${shown ? html`
      ${shown.more ? html`<div key="older" style="text-align:center;margin:4px 0 10px"><button class="btn sm" data-l="older" onClick=${() => search(shown.ff, true)}>Load older lines</button></div>` : null}
      ${shown.lines.length ? shown.lines.map(lineVN)
        : html`<div key="none" class="muted" style="padding:8px">No lines match. Try a longer time range.</div>`}` : null}</div>
  </div>`;
}
