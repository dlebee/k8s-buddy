// Collected logs: search what local log collection kept on this computer (Settings → Log collection).
import { api, esc } from '/static/common.js';
import { ansiHTML, stamp, LEVEL } from '/static/logs.js';

const PAGE = 500;
const RANGES = [['1h', 'Last hour'], ['6h', 'Last 6 hours'], ['24h', 'Last 24 hours'], ['7d', 'Last 7 days'], ['90d', 'Everything kept']];

export async function collectedView(view, { head, current }) {
  const [s, cs] = await Promise.all([api('/api/settings'), api('/api/collected-logs/containers')]);
  if (current() !== 'logs') return;
  const lc = s.logCollection || {};
  const clusters = [...new Set(cs.containers.map((c) => c.cluster))].sort();
  const sub = lc.enabled
    ? `Logs of the namespaces you chose in Settings, kept on this computer for ${lc.retentionDays} day${lc.retentionDays === 1 ? '' : 's'}.`
    : 'Log collection is off: these are the logs collected while it was on. Turn it on in Settings.';
  if (!cs.containers.length) {
    view.innerHTML = `${head('Collected logs', sub)}<div class="card empty"><span class="big">📜</span>${lc.enabled ? 'Nothing collected yet. Lines show up here within a minute of being logged.' : 'No logs collected.'}<br><a class="btn sm" style="margin-top:10px" href="#settings">Open Settings</a></div>`;
    return;
  }
  const opt = (v, l, sel) => `<option value="${esc(v)}" ${sel ? 'selected' : ''}>${esc(l)}</option>`;
  view.innerHTML = `${head('Collected logs', sub)}
    <div class="lg">
      <form class="lg-bar" data-l="form">
        <select class="lg-sel" data-l="cluster" title="Cluster">${opt('', 'All clusters')}${clusters.map((c) => opt(c, c, clusters.length === 1)).join('')}</select>
        <input class="input lg-q" data-l="namespace" placeholder="Namespace" spellcheck="false" autocomplete="off">
        <input class="input lg-q" data-l="pod" placeholder="Pod (or its start)" spellcheck="false" autocomplete="off">
        <input class="input lg-q" data-l="container" placeholder="Container" spellcheck="false" autocomplete="off">
        <input class="input lg-q" data-l="q" placeholder="Text…" spellcheck="false" autocomplete="off" style="width:200px">
        <select class="lg-sel" data-l="since" title="Time range">${RANGES.map(([v, l]) => opt(v, l, v === '24h')).join('')}</select>
        <button class="btn sm primary" type="submit">Search</button>
        <span class="spacer"></span>
        <label class="lg-chk"><input type="checkbox" data-l="wrap" checked> Wrap</label>
      </form>
      <div class="lg-status muted" data-l="status"></div>
      <div class="lg-out wrap" data-l="out"></div>
    </div>`;
  const $ = (k) => view.querySelector(`[data-l="${k}"]`);
  const out = $('out'), status = $('status');
  let lines = [], params = null, more = false;
  const lineHTML = (l) => {
    const lvl = LEVEL.find(([re]) => re.test(l.text))?.[1] || '';
    return `<div class="lg-l ${lvl}"><s title="${esc(new Date(l.time).toLocaleString())}">${esc(stamp(l.time))}</s><b title="${esc(l.cluster)} · ${esc(l.namespace)}">${esc(l.pod)}</b><i>${esc(l.container)}</i><span>${ansiHTML(l.text)}</span></div>`;
  };
  const draw = () => {
    out.innerHTML = (more ? '<div style="text-align:center;margin:4px 0 10px"><button class="btn sm" data-l="older">Load older lines</button></div>' : '')
      + (lines.length ? lines.map(lineHTML).join('') : '<div class="muted" style="padding:8px">No lines match.</div>');
    status.textContent = `${lines.length} line${lines.length === 1 ? '' : 's'}${more ? ', older ones match too' : ''}`;
    $('older')?.addEventListener('click', () => search(true));
  };
  const search = async (older = false) => {
    if (!older) {
      params = Object.fromEntries(['cluster', 'namespace', 'pod', 'container', 'q', 'since'].map((k) => [k, $(k).value.trim()]).filter(([, v]) => v));
      lines = [];
    }
    const q = new URLSearchParams({ ...params, limit: PAGE });
    if (older && lines.length) q.set('until', lines[0].time);
    status.textContent = 'Searching…';
    let r;
    try { r = await api('/api/collected-logs?' + q); } catch (e) { status.textContent = e.message.replace(/^\d+ /, ''); return; }
    if (current() !== 'logs') return;
    const got = r.lines.reverse(); // oldest first on screen
    lines = older ? got.concat(lines) : got;
    more = r.more;
    const keep = older ? out.scrollHeight - out.scrollTop : -1;
    draw();
    out.scrollTop = keep < 0 ? out.scrollHeight : out.scrollHeight - keep;
  };
  $('form').onsubmit = (e) => { e.preventDefault(); search(); };
  $('since').onchange = () => search();
  $('cluster').onchange = () => search();
  $('wrap').onchange = (e) => out.classList.toggle('wrap', e.target.checked);
  search();
}
