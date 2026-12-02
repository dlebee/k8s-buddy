// Collected logs: search what local log collection kept on this computer (Settings → Log collection).
// Deleted pods and earlier runs of restarted containers are what people come here for, so the pod
// list marks the gone ones and the container list says how often a live one restarted.
import { api, esc } from '/static/common.js';
import { ansiHTML, stamp, LEVEL } from '/static/logs.js';

const PAGE = 500;
const RANGES = [['1h', 'Last hour', 3600], ['6h', 'Last 6 hours', 21600], ['24h', 'Last 24 hours', 86400], ['7d', 'Last 7 days', 604800], ['90d', 'Everything kept', Infinity]];
const uniq = (xs) => [...new Set(xs)].sort();

// params (from #logs?…): c (cluster), ns, pod (a pod, or the start of pod names, e.g. "web-"),
// container. Not "cluster"/"namespace": the router takes those for the global scope.
export async function collectedView(view, { head, current, params }) {
  const [s, cs] = await Promise.all([api('/api/settings'), api('/api/collected-logs/containers')]);
  if (current() !== 'logs') return;
  const lc = s.logCollection || {};
  const sub = lc.enabled
    ? `Logs of the namespaces picked in Settings → Log collection, kept on this computer for ${lc.retentionDays} day${lc.retentionDays === 1 ? '' : 's'}, deleted pods and earlier container runs included.`
    : 'Log collection is off: these are the logs collected while it was on.';
  const settingsLink = '<a class="btn sm" style="margin-top:10px" href="#settings?tab=logs">Open Log collection settings</a>';
  if (!cs.containers.length) {
    view.innerHTML = `${head('Collected logs', sub)}<div class="card empty"><span class="big">📜</span>${lc.enabled
      ? (Object.keys(lc.namespaces || {}).length ? 'Nothing collected yet. Lines show up here within a minute of being logged.' : 'No namespaces picked yet: choose which to collect, per cluster.')
      : 'No logs collected. Turn log collection on and pick the namespaces to keep.'}<br>${settingsLink}</div>`;
    return;
  }
  const all = cs.containers;
  const f = { c: params?.get('c') || '', ns: params?.get('ns') || '', pod: params?.get('pod') || '', container: params?.get('container') || '', q: '', since: '24h' };
  const clusters = uniq(all.map((x) => x.cluster));
  if (f.c && !clusters.includes(f.c)) f.c = '';
  if (!f.c && clusters.length === 1) f.c = clusters[0];
  // A pod picked from a drawer may be gone or older than the window: widen it to reach the pod.
  const podLast = (pod) => Math.max(0, ...all.filter((x) => (!f.c || x.cluster === f.c) && (!f.ns || x.namespace === f.ns)
    && (x.pod === pod || (pod.endsWith('-') && x.pod.startsWith(pod)))).map((x) => +new Date(x.last)));
  const fitSince = () => {
    if (!f.pod || !podLast(f.pod)) return;
    const age = (Date.now() - podLast(f.pod)) / 1000;
    const r = RANGES.find(([, , sec]) => sec > age) || RANGES.at(-1);
    if (RANGES.findIndex(([k]) => k === r[0]) > RANGES.findIndex(([k]) => k === f.since)) f.since = r[0];
  };
  fitSince();

  view.innerHTML = `${head('Collected logs', sub, '<a class="btn sm" href="#settings?tab=logs">Settings</a>')}
    <div class="lg">
      <form class="lg-bar" data-l="form">
        <select class="lg-sel" data-l="c" title="Cluster"></select>
        <select class="lg-sel" data-l="ns" title="Namespace"></select>
        <select class="lg-sel" data-l="pod" title="Pod"></select>
        <select class="lg-sel" data-l="container" title="Container"></select>
        <select class="lg-sel" data-l="since" title="Time range">${RANGES.map(([v, l]) => `<option value="${v}">${l}</option>`).join('')}</select>
        <input class="input lg-q" data-l="q" placeholder="Search text…" spellcheck="false" autocomplete="off" style="width:200px">
        <button class="btn sm primary" type="submit">Search</button>
        <span class="spacer"></span>
        <label class="lg-chk"><input type="checkbox" data-l="wrap" checked> Wrap</label>
      </form>
      <div class="lg-status muted" data-l="status"></div>
      <div class="lg-out wrap" data-l="out"></div>
    </div>`;
  const $ = (k) => view.querySelector(`[data-l="${k}"]`);
  const out = $('out'), status = $('status');

  // fill draws the four dropdowns from the containers that match the choices above each one,
  // dropping a choice that no longer fits.
  const fill = () => {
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

    $('c').innerHTML = `<option value="">All clusters</option>${clusters.map((c) => `<option ${c === f.c ? 'selected' : ''}>${esc(c)}</option>`).join('')}`;
    $('ns').innerHTML = `<option value="">All namespaces</option>${nss.map((n) => `<option ${n === f.ns ? 'selected' : ''}>${esc(n)}</option>`).join('')}`;
    const byName = (a, b) => a.name.localeCompare(b.name);
    const live = [...pods.values()].filter((p) => p.gone === false).sort(byName), gone = [...pods.values()].filter((p) => p.gone === true).sort((a, b) => b.last - a.last);
    const unknown = [...pods.values()].filter((p) => p.gone === undefined).sort(byName);
    const podOpt = (p) => `<option value="${esc(p.name)}" ${p.name === f.pod ? 'selected' : ''}>${esc(p.name)}${p.gone ? ` · gone, last ${esc(stamp(new Date(p.last).toISOString()))}` : p.restarts ? ` · ↻ ${p.restarts}` : ''}</option>`;
    $('pod').innerHTML = `<option value="">All pods (${pods.size})</option>`
      + (f.pod && !exact ? `<option value="${esc(f.pod)}" selected>${esc(f.pod)}* (every pod)</option>` : '')
      + (live.length ? `<optgroup label="Running">${live.map(podOpt).join('')}</optgroup>` : '')
      + (gone.length ? `<optgroup label="Gone (deleted pods)">${gone.map(podOpt).join('')}</optgroup>` : '')
      + (unknown.length ? `<optgroup label="Cluster not connected">${unknown.map(podOpt).join('')}</optgroup>` : '');
    // Restart counts only for one pod: across several, a sum would mislead.
    $('container').innerHTML = `<option value="">All containers</option>${[...ctrs].sort().map(([n, r]) => `<option value="${esc(n)}" ${n === f.container ? 'selected' : ''}>${esc(n)}${exact && r ? ` · restarted ${r}×` : ''}</option>`).join('')}`;
    $('since').value = f.since;
    return { exact, restarts: !exact ? 0 : f.container ? ctrs.get(f.container) || 0 : [...ctrs.values()].reduce((a, b) => a + b, 0), goneOnly: f.pod && exact && pods.get(f.pod)?.gone };
  };

  let lines = [], more = false, info = fill();
  const multiPod = () => !info.exact;
  const lineHTML = (l) => {
    const lvl = LEVEL.find(([re]) => re.test(l.text))?.[1] || '';
    return `<div class="lg-l ${lvl}"><s title="${esc(new Date(l.time).toLocaleString())}">${esc(stamp(l.time))}</s>${multiPod() ? `<b title="${esc(l.cluster)} · ${esc(l.namespace)}">${esc(l.pod)}</b>` : ''}${f.container ? '' : `<i>${esc(l.container)}</i>`}<span>${ansiHTML(l.text)}</span></div>`;
  };
  const note = () => [
    info.goneOnly ? 'this pod is gone: these lines are all that is left of it' : '',
    info.restarts ? `restarted ${info.restarts}×: earlier runs are in the lines, in time order` : '',
  ].filter(Boolean).join(' · ');
  const draw = () => {
    out.innerHTML = (more ? '<div style="text-align:center;margin:4px 0 10px"><button class="btn sm" data-l="older">Load older lines</button></div>' : '')
      + (lines.length ? lines.map(lineHTML).join('') : '<div class="muted" style="padding:8px">No lines match. Try a longer time range.</div>');
    status.textContent = [`${lines.length} line${lines.length === 1 ? '' : 's'}${more ? ', older ones match too' : ''}`, note()].filter(Boolean).join(' · ');
    $('older')?.addEventListener('click', () => search(true));
  };
  // Keep the choices in the address, so a reload or the back button returns to them.
  const remember = () => {
    const p = new URLSearchParams(Object.entries({ c: f.c, ns: f.ns, pod: f.pod, container: f.container }).filter(([, v]) => v));
    history.replaceState(null, '', '#logs' + (p.toString() ? '?' + p : ''));
  };
  let seq = 0;
  const search = async (older = false) => {
    const q = new URLSearchParams(Object.entries({ cluster: f.c, namespace: f.ns, pod: f.pod, container: f.container, q: f.q, since: f.since }).filter(([, v]) => v));
    q.set('limit', PAGE);
    if (older && lines.length) q.set('until', lines[0].time);
    if (!older) remember();
    const me = ++seq;
    status.textContent = 'Searching…';
    let r;
    try { r = await api('/api/collected-logs?' + q); } catch (e) { status.textContent = e.message.replace(/^\d+ /, ''); return; }
    if (current() !== 'logs' || me !== seq) return;
    const got = r.lines.reverse(); // oldest first on screen
    lines = older ? got.concat(lines) : got;
    more = r.more;
    const keep = older ? out.scrollHeight - out.scrollTop : -1;
    draw();
    out.scrollTop = keep < 0 ? out.scrollHeight : out.scrollHeight - keep;
  };
  const pick = (k) => () => {
    f[k] = $(k).value;
    if (k === 'c') f.ns = f.pod = f.container = '';
    if (k === 'ns') f.pod = f.container = '';
    if (k === 'pod') { f.container = ''; fitSince(); }
    info = fill();
    search();
  };
  ['c', 'ns', 'pod', 'container', 'since'].forEach((k) => $(k).onchange = pick(k));
  $('form').onsubmit = (e) => { e.preventDefault(); f.q = $('q').value.trim(); search(); };
  $('wrap').onchange = (e) => out.classList.toggle('wrap', e.target.checked);
  search();
}
