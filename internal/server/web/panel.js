import { api, post, stream, ago, copy, debounce, showVersion } from '/static/common.js';
import { html, mount, useState } from '/static/ui.js';
import { PairAlertRow } from '/static/components.js';
import { useUpdate, UPDATE_TIP } from '/static/update.js';

let scope = 'pending';
const open = new Set();
const list = document.getElementById('list');

async function renderAzure() {
  const az = await api('/api/azure').catch(() => null);
  const el = document.getElementById('azure');
  el.hidden = !az || (!az.needed && !az.login.running);
  if (el.hidden) return;
  mount(el, html`<span>🔑</span><div><b>Azure sign-in expired</b>${az.clusters.length} cluster${az.clusters.length === 1 ? '' : 's'} waiting${az.login.error && html` · <span style="color:#ff453a">${az.login.error}</span>`}</div>
    <button disabled=${!!az.login.running} onClick=${async () => { await post('/api/azure/login'); renderAzure(); }}>${az.login.running ? 'Check your browser…' : 'Sign in'}</button>`);
  if (az.login.running) setTimeout(renderAzure, 2000);
}

async function render() {
  renderAzure();
  const [alerts, sum] = await Promise.all([api(`/api/alerts?scope=${scope}&limit=300${scope === 'all' ? '&muted=1' : ''}`), api('/api/summary')]);
  drawDoctor(sum.doctor);
  drawUpdate(sum.update);
  showVersion(document.getElementById('ver'), sum.version);
  // sum.clusters counts clusters with alerts; a pairing request alone has none.
  document.getElementById('sub').textContent = !sum.pending ? '· all quiet' : sum.clusters ? `· ${sum.pending} open on ${sum.clusters} cluster${sum.clusters > 1 ? 's' : ''}` : `· ${sum.pending} open`;
  // An app waiting to pair is listed first on every tab, so the click on the buddy always lands on it.
  const pair = sum.pairRequest;
  mount(list, alerts.length || pair
    ? html`${pair && html`<${PairAlertRow} key=${'pair-' + pair.id} kr=${pair} variant="panel" />`}${alerts.map((a) => html`<${Item} key=${a.id} a=${a} />`)}`
    : html`<div class="empty"><span class="big">${scope === 'pending' ? '😌' : '🗂️'}</span>${scope === 'pending' ? 'Nothing needs your attention.' : 'No alerts yet.'}</div>`);
}

// Item is one alert: a click opens or closes its details (kept open across refreshes).
function Item({ a }) {
  const [, redraw] = useState(0);
  const [copied, setCopied] = useState(false);
  const [muting, setMuting] = useState(false); // choosing for how long
  const isOpen = open.has(a.id);
  const toggle = () => { isOpen ? open.delete(a.id) : open.add(a.id); redraw((n) => n + 1); };
  const act = (name) => async (e) => {
    e.stopPropagation();
    if (name === 'copy') { await copy(a.hint.split('\n').filter((l) => l.startsWith('kubectl')).join('\n') || a.hint); setCopied(true); setTimeout(() => setCopied(false), 1500); return; }
    await post(`/api/alerts/${a.id}/${name}`);
    render();
  };
  return html`<div class=${`item sev-${a.severity} ${a.resolved ? 'resolved' : ''} ${isOpen ? 'open' : ''}`} data-id=${a.id} onClick=${toggle}>
    <div class="bar"></div>
    <div class="meta"><span class="chip" title=${a.cluster}>${a.cluster}</span>
      ${a.namespace && html`<span>${a.namespace}</span>`}
      <span>${a.resolved ? 'resolved ' + ago(a.resolvedAt) + ' ago' : ago(a.lastSeen) + ' ago'}</span>
      ${a.count > 1 && html`<span>×${a.count}</span>`}${a.muted && html`<span>· muted</span>`}</div>
    <div class="title">${a.title}</div>
    <div>
      ${a.detail && html`<div class="detail">${a.detail}</div>`}
      <div class="more">
        ${a.hint && html`<pre>${a.hint}</pre>`}
        <div class="actions">
          ${a.hint && html`<button data-act="copy" onClick=${act('copy')}>${copied ? 'Copied!' : 'Copy commands'}</button>`}
          ${!a.resolved && html`<button data-act="ack" onClick=${act('ack')}>Snooze</button>`}
          ${a.muted ? html`<button data-act="unmute" title="Show and count this alert again" onClick=${async (e) => { e.stopPropagation(); await api('/api/alerts/unmute', { method: 'POST', body: JSON.stringify({ key: `${a.cluster}|${a.key}` }) }); render(); }}>Unmute</button>`
            : html`<button data-act="mute" aria-expanded=${muting} title="Hide this alert for some days, or for good" onClick=${(e) => { e.stopPropagation(); setMuting(!muting); }}>Mute…</button>`}
        </div>
        ${muting && !a.muted && html`<div class="actions" style="margin-top:6px">${[1, 7, 30, 90].map((d) => html`<button data-mute=${d} onClick=${act(`mute?days=${d}`)}>${d} day${d > 1 ? 's' : ''}</button>`)}<button data-mute="0" onClick=${act('mute')}>For good</button></div>`}
      </div>
    </div>
  </div>`;
}

document.querySelectorAll('.tabs button').forEach((b) => b.addEventListener('click', () => {
  document.querySelectorAll('.tabs button').forEach((x) => x.classList.toggle('on', x === b));
  scope = b.dataset.scope;
  render();
}));
document.getElementById('close').onclick = () => post('/api/action/hide-panel');
document.getElementById('openOverview').onclick = () => post('/api/action/overview');
document.getElementById('settings').onclick = () => post('/api/action/overview?tab=settings');
document.getElementById('ackAll').onclick = async () => { await post('/api/alerts/ack-all'); render(); };
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') post('/api/action/hide-panel'); });

const refresh = debounce(render, 300);
// The latest Doctor checkup, when it found something: one line that opens the Doctor page.
function drawDoctor(d) {
  const el = document.getElementById('doc');
  const n = d && d.ran ? d.findings : 0;
  el.hidden = !n;
  if (!n) return;
  const mins = d.nextAt ? Math.max(1, Math.round((new Date(d.nextAt) - Date.now()) / 60000)) : 0;
  const next = mins ? ` · next check in ${mins < 60 ? `${mins}m` : `${Math.round(mins / 60)}h`}` : '';
  mount(el, html`<svg viewBox="0 0 14 14" aria-hidden="true"><path d="M5 1.5h4v3.5h3.5v4H9v3.5H5V9H1.5V5H5z" fill="#ff3b30"/></svg>
    <div><b>The doctor found ${n} thing${n === 1 ? '' : 's'} to look at</b><span class="sub">${d.critical ? `${d.critical} critical · ` : ''}${d.clusters} cluster${d.clusters === 1 ? '' : 's'} · checked ${ago(d.at)} ago${next}</span></div>
    <button id="openDoctor" onClick=${() => post('/api/action/overview?tab=doctor')}>Open Doctor</button>`);
}

// A newer release on GitHub: a button that installs it, or where k8s-buddy can't replace itself, the
// link to the file for this computer.
function drawUpdate(sum) {
  const el = document.getElementById('upd');
  el.hidden = !sum?.available && !sum?.state;
  if (!el.hidden) mount(el, html`<${UpdateRow} sum=${sum} />`);
}

function UpdateRow({ sum }) {
  const { u, start, busy, step, failed } = useUpdate(`${sum.latest} ${sum.state || ''}`);
  const sub = busy ? step : failed ? `It wasn't installed: ${failed}.` : u?.canInstall ? 'k8s-buddy restarts when it\'s installed.' : 'Download it and install it over this one.';
  return html`<svg viewBox="0 0 14 14" aria-hidden="true"><circle cx="7" cy="7" r="6.5" fill="#0a84ff"/><path d="M7 10.5V4M4.2 6.6 7 3.8l2.8 2.8" stroke="#fff" stroke-width="1.6" fill="none" stroke-linecap="round" stroke-linejoin="round"/></svg>
    <div><b>${busy ? `Updating to ${sum.latest}` : `k8s-buddy ${sum.latest} is out`}</b><span class="sub" aria-live="polite">${sub}</span></div>
    ${!busy && u && html`<button id="updNotes" onClick=${() => post('/api/update/open?what=notes')}>What's new</button>
      ${u.canInstall ? html`<button id="updNow" title=${UPDATE_TIP} onClick=${start}>${failed ? 'Try again' : 'Update now'}</button>`
        : html`<button id="updGet" title=${u.whyNot || ''} onClick=${() => post('/api/update/open?what=download')}>Download</button>`}`}`;
}

stream({ summary: refresh });
document.addEventListener('visibilitychange', () => { if (!document.hidden) render(); });
render();
