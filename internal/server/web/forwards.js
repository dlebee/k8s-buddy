// Port forwards and shells: the floating "Port forwards" dock plus the pickers used by drawer summaries.
import { api, ago, copy } from '/static/common.js';
import { html, mount, unmount, unzoom, useLayoutEffect, useRef } from '/static/ui.js';

let dock;
let list = [];
let pollTimer;
let open = false;

const say = (msg) => window.buddyToast?.(msg);
const label = (f) => `${{ services: 'svc', pods: 'pod', deployments: 'deploy', statefulsets: 'sts' }[f.kind] || f.kind}/${f.name}`;

function renderDock() {
  if (!dock) return;
  document.body.classList.toggle('has-forwards', list.length > 0);
  dock.hidden = !list.length;
  if (!list.length) open = false;
  mount(dock, list.length ? html`<${Dock} list=${list} open=${open} />` : null);
}

const stop = async (id) => { await api(`/api/portforwards/${id}`, { method: 'DELETE' }).catch(() => {}); refreshForwards(); };

function Dock({ list, open: isOpen }) {
  const failed = list.filter((f) => f.state === 'failed').length;
  const stopAll = async () => { await Promise.all(list.map((f) => api(`/api/portforwards/${f.id}`, { method: 'DELETE' }).catch(() => {}))); refreshForwards(); };
  const retry = async (f) => {
    await api(`/api/portforwards/${f.id}`, { method: 'DELETE' }).catch(() => {});
    startForward({ cluster: f.cluster, namespace: f.namespace, kind: f.kind, name: f.name, port: f.remotePort, localPort: f.localPort });
  };
  return html`
    <button class=${`pf-pill ${failed ? 'bad' : ''}`} data-toggle onClick=${() => { open = !open; renderDock(); }}>
      <span class="pf-live"></span>${list.length} port forward${list.length === 1 ? '' : 's'}${failed > 0 && ` · ${failed} stopped`}<span class="pf-chev">${isOpen ? '▾' : '▴'}</span>
    </button>
    ${isOpen && html`<div class="pf-panel">
      <div class="pf-head"><b>Port forwards</b><span class="muted">stop when k8s-buddy quits</span><button class="btn sm" data-stop-all onClick=${stopAll}>Stop all</button></div>
      ${list.map((f) => html`<div class=${`pf-row ${f.state}`} key=${f.id}>
        <span class=${`dot ${f.state === 'active' ? (f.error ? 'warn' : 'ok') : f.state === 'failed' ? 'bad' : 'connecting'}`}></span>
        <div class="pf-main">
          <div class="pf-target" title=${`${f.cluster} · ${f.namespace}`}>${label(f)}<span class="muted"> :${f.remotePort} · ${f.cluster}/${f.namespace}</span></div>
          ${f.state === 'failed' ? html`<div class="pf-err">${f.error || 'stopped'}</div>`
            : html`<a class="pf-link" href=${f.url} data-open=${f.id} onClick=${(e) => { e.preventDefault(); openForward(f.id, f.url); }}>${f.url.replace('http://', '')}</a><span class="muted pf-age">${ago(f.startedAt)}</span>
               ${f.error && html`<div class="pf-err warn">${f.error}</div>`}`}
        </div>
        ${f.state === 'failed'
          ? html`<button class="btn sm" data-retry=${f.id} onClick=${() => retry(f)}>Retry</button><button class="icon-btn" data-stop=${f.id} title="Dismiss" onClick=${() => stop(f.id)}>✕</button>`
          : html`<button class="btn sm" data-copy-url=${f.url} onClick=${async () => { await copy(f.url); say('Copied link'); }}>Copy</button><button class="icon-btn" data-stop=${f.id} title="Stop" onClick=${() => stop(f.id)}>■</button>`}
      </div>`)}
    </div>`}`;
}

export async function openForward(id, url) {
  try { await api(`/api/portforwards/${id}/open`, { method: 'POST' }); } catch { window.open(url, '_blank'); }
}

let lastSig = '';
export async function refreshForwards() {
  try { list = await api('/api/portforwards'); } catch { return list; }
  const sig = JSON.stringify(list.map((f) => [f.id, f.state, f.error, f.url]));
  if (sig === lastSig) return list;
  lastSig = sig;
  renderDock();
  document.dispatchEvent(new CustomEvent('buddy:forwards', { detail: list }));
  return list;
}

export function forwardsFor(t) {
  return list.filter((f) => f.cluster === t.cluster && f.namespace === t.namespace && f.kind === t.kind && f.name === t.name);
}

export function mountForwardsDock() {
  dock = document.createElement('div');
  dock.className = 'pf-dock';
  dock.hidden = true;
  document.body.appendChild(dock);
  // composedPath, not dock.contains: a click inside can re-render the dock and detach the target.
  document.addEventListener('click', (e) => { if (open && !e.composedPath().includes(dock)) { open = false; renderDock(); } });
  const tick = () => { if (!document.hidden) refreshForwards(); };
  tick();
  clearInterval(pollTimer);
  pollTimer = setInterval(tick, 4000);
}

export async function startForward(target) {
  say(`Forwarding ${label(target)}:${target.port}…`);
  try {
    const f = await api('/api/portforwards', { method: 'POST', body: JSON.stringify(target) });
    await refreshForwards();
    open = true; renderDock();
    say(`Forwarding on ${f.url.replace('http://', '')}`);
    return f;
  } catch (e) {
    say(e.message.replace(/^\d+ /, '').trim().split('\n').pop().slice(0, 160));
    return null;
  }
}

// ---------- pickers ----------
let menuEl;
function closeMenu() { if (menuEl) { unmount(menuEl); menuEl.remove(); } menuEl = null; }
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && menuEl) { e.stopPropagation(); closeMenu(); } }, true);
document.addEventListener('mousedown', (e) => { if (menuEl && !menuEl.contains(e.target)) closeMenu(); });

// menu shows a small popover under anchor. items: [{label, sub, onPick, disabled}]; custom: optional {placeholder, onSubmit}.
export function menu(anchor, { title, items, custom }) {
  closeMenu();
  menuEl = document.createElement('div');
  menuEl.className = 'rv-menu';
  document.body.appendChild(menuEl);
  mount(menuEl, html`<${Menu} el=${menuEl} anchor=${anchor} title=${title} items=${items} custom=${custom} />`);
}

function Menu({ el, anchor, title, items, custom }) {
  const input = useRef(null);
  useLayoutEffect(() => {
    const r = anchor.getBoundingClientRect(), me = el.getBoundingClientRect();
    el.style.top = `${unzoom(Math.min(r.bottom + 6, innerHeight - me.height - 8))}px`;
    el.style.left = `${unzoom(Math.max(8, Math.min(r.left, innerWidth - me.width - 8)))}px`;
    if (custom && !items.length) input.current.focus();
  }, []);
  const submit = (e) => { e.preventDefault(); const v = +input.current.value; if (v > 0 && v < 65536) { closeMenu(); custom.onSubmit(v); } };
  return html`${title && html`<div class="rv-menu-title">${title}</div>`}
    ${items.map((it, i) => html`<button data-i=${i} disabled=${!!it.disabled} onClick=${() => { closeMenu(); it.onPick(); }}><span>${it.label}</span>${it.sub && html`<small>${it.sub}</small>`}</button>`)}
    ${custom && html`<form class="rv-menu-custom" onSubmit=${submit}><input type="number" min="1" max="65535" placeholder=${custom.placeholder} ref=${input} /><button class="btn sm primary">Go</button></form>`}`;
}

// pickForward asks which remote port (unless there's only one), then which local port.
export function pickForward(anchor, target, ports) {
  const uniq = [...new Map(ports.map((p) => [p.port, p])).values()];
  const next = (port) => pickLocalPort(anchor, target, port);
  if (uniq.length === 1 && !anchor.dataset.always) return next(uniq[0].port);
  menu(anchor, {
    title: uniq.length ? 'Forward which port?' : 'No ports declared — which port?',
    items: uniq.map((p) => ({ label: `:${p.port}`, sub: p.label || '', onPick: () => next(p.port) })),
    custom: { placeholder: 'Other port…', onSubmit: next },
  });
}

// pickLocalPort lets you choose the port on this Mac; "Any free port" keeps it automatic.
function pickLocalPort(anchor, target, port) {
  const used = new Set(list.filter((f) => f.state !== 'failed').map((f) => f.localPort));
  menu(anchor, {
    title: `Forward :${port} to which local port?`,
    items: [
      { label: 'Any free port', sub: 'picked automatically', onPick: () => startForward({ ...target, port }) },
      { label: `localhost:${port}`, sub: used.has(port) ? 'already used by another forward' : 'same as remote', disabled: used.has(port),
        onPick: () => startForward({ ...target, port, localPort: port }) },
    ],
    custom: { placeholder: 'Local port, e.g. 8080', onSubmit: (localPort) => startForward({ ...target, port, localPort }) },
  });
}

export async function openShell(t) {
  try {
    const res = await api('/api/shell', { method: 'POST', body: JSON.stringify(t) });
    if (res.opened) say(`Opening a shell in ${t.container} on Terminal`);
    else { await copy(res.command); say(`${res.error} — command copied`); }
  } catch (e) {
    say(e.message.replace(/^\d+ /, '').trim().slice(0, 160));
  }
}

// pickShell offers containers (and pods, for workloads). choices: [{pod, container, status}]
export function pickShell(anchor, base, choices) {
  const runnable = choices.filter((c) => c.running);
  if (choices.length === 1 && runnable.length === 1) return openShell({ ...base, pod: runnable[0].pod, container: runnable[0].container });
  const multiPod = new Set(choices.map((c) => c.pod)).size > 1;
  menu(anchor, {
    title: multiPod ? 'Shell into…' : 'Which container?',
    items: choices.slice(0, 12).map((c) => ({
      label: multiPod ? `${c.pod} › ${c.container}` : c.container,
      sub: c.running ? '' : c.status || 'not running',
      disabled: !c.running,
      onPick: () => openShell({ ...base, pod: c.pod, container: c.container }),
    })),
  });
}
