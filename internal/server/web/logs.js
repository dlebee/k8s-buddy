// Logs tab: streams a pod's containers, or every pod of a workload merged, over server-sent events.
import { api, TOKEN } from '/static/common.js';
import { html, useState, useRef, useEffect, useLayoutEffect } from '/static/ui.js';

const MAX_LINES = 5000;
// Lines are rendered in blocks of this many, so a new line re-renders only the last block, not all
// MAX_LINES of them.
const BLOCK = 100;
const PALETTE = ['#60a5fa', '#f472b6', '#34d399', '#fbbf24', '#a78bfa', '#f87171', '#2dd4bf', '#fb923c', '#93c5fd', '#c084fc'];
// ---------- ANSI colour codes ----------
// Programs that log with terminal colours (tracing, zap, logrus…) emit SGR escape sequences. We
// render them as styles and keep a plain copy for filtering, copying and error detection.
const ANSI = /\x1b\[[0-9;?]*[ -\/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]/g;
const BASE = ['#4b5563', '#f87171', '#4ade80', '#facc15', '#60a5fa', '#e879f9', '#22d3ee', '#d1d5db'];
const BRIGHT = ['#9ca3af', '#fca5a5', '#86efac', '#fde047', '#93c5fd', '#f0abfc', '#67e8f9', '#ffffff'];
function color256(n) {
  if (n < 8) return BASE[n];
  if (n < 16) return BRIGHT[n - 8];
  if (n >= 232) { const v = 8 + (n - 232) * 10; return `rgb(${v},${v},${v})`; }
  n -= 16;
  const c = (x) => (x ? 55 + x * 40 : 0);
  return `rgb(${c(Math.floor(n / 36))},${c(Math.floor(n / 6) % 6)},${c(n % 6)})`;
}
export const stripAnsi = (t) => t.replace(ANSI, '');
// ansiSegments splits a line at its escape sequences into pieces of text, each with the inline style
// its colour codes give it ('' for none). Unstyled text next to unstyled text is one piece.
export function ansiSegments(t) {
  const st = {};
  const out = [];
  const piece = (text) => {
    if (!text) return;
    const css = [];
    if (st.fg) css.push(`color:${st.fg}`);
    if (st.bg) css.push(`background:${st.bg}`);
    if (st.bold) css.push('font-weight:700');
    if (st.dim) css.push('opacity:.6');
    if (st.italic) css.push('font-style:italic');
    if (st.under) css.push('text-decoration:underline');
    const style = css.join(';');
    const prev = out.at(-1);
    if (!style && prev && !prev.style) prev.text += text;
    else out.push({ text, style });
  };
  let last = 0;
  for (const m of t.matchAll(ANSI)) {
    piece(t.slice(last, m.index));
    last = m.index + m[0].length;
    if (!m[0].endsWith('m') || m[0][1] !== '[') continue; // only colours/styles; drop cursor moves etc.
    const codes = m[0].slice(2, -1).split(';').map((x) => (x === '' ? 0 : +x));
    for (let i = 0; i < codes.length; i++) {
      const c = codes[i];
      if (c === 0) Object.keys(st).forEach((k) => delete st[k]);
      else if (c === 1) st.bold = true;
      else if (c === 2) st.dim = true;
      else if (c === 3) st.italic = true;
      else if (c === 4) st.under = true;
      else if (c === 22) { st.bold = false; st.dim = false; }
      else if (c === 23) st.italic = false;
      else if (c === 24) st.under = false;
      else if (c >= 30 && c <= 37) st.fg = BASE[c - 30];
      else if (c >= 90 && c <= 97) st.fg = BRIGHT[c - 90];
      else if (c >= 40 && c <= 47) st.bg = BASE[c - 40];
      else if (c >= 100 && c <= 107) st.bg = BRIGHT[c - 100];
      else if (c === 39) delete st.fg;
      else if (c === 49) delete st.bg;
      else if ((c === 38 || c === 48) && codes[i + 1] === 5) { st[c === 38 ? 'fg' : 'bg'] = color256(codes[i + 2] || 0); i += 2; }
      else if ((c === 38 || c === 48) && codes[i + 1] === 2) { st[c === 38 ? 'fg' : 'bg'] = `rgb(${codes[i + 2] || 0},${codes[i + 3] || 0},${codes[i + 4] || 0})`; i += 4; }
    }
  }
  piece(t.slice(last));
  return out;
}

// ansi renders a line's text with its colours: a styled span per coloured piece, plain text for the
// rest. Preact escapes the text.
export const ansi = (t) => ansiSegments(t).map((x) => (x.style ? html`<span style=${x.style}>${x.text}</span>` : x.text));

// Log time in local time: HH:MM:SS.mmm today, with the date in front for older lines.
export function stamp(ts) {
  const d = new Date(ts);
  const t = d.toLocaleTimeString([], { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0');
  return d.toDateString() === new Date().toDateString() ? t : `${d.toLocaleDateString([], { month: 'short', day: 'numeric' })} ${t}`;
}
export const LEVEL = [[/\b(panic|fatal|error|err|exception|failed|crit(ical)?)\b|level=error|"level":"error"/i, 'bad'], [/\b(warn(ing)?)\b|level=warn|"level":"warn/i, 'warn']];

// logsTab is the drawer's Logs tab.
export function logsTab(kind, t) {
  let shows = 0;
  const ctl = { stop: () => {} };
  const tab = {
    label: 'Logs',
    // A fresh tree each time the tab is shown, so it starts a new stream and picks up a preset
    // from Summary's "Previous logs" button, as it did when the tab was an HTML string.
    get html() { return html`<${LogsTab} key=${++shows} kind=${kind} t=${t} tab=${tab} ctl=${ctl} />`; },
    set html(_) { /* nothing to cache: the tab has no load() */ },
    // The drawer runs this when another tab or drawer replaces this one: it closes the stream.
    cleanup: () => ctl.stop(),
  };
  return tab;
}

const shortPod = (p) => { const m = /-([a-z0-9]{4,6}|\d+)$/.exec(p); return m ? m[1] : p; };

// LogLine is one line of the output. Its props don't change once it is drawn, and each line keeps
// the same element, so Preact leaves drawn lines alone while new ones stream in.
function LogLine({ l, ts, multiPod, multiC, color }) {
  const lvl = l.raw ? '' : LEVEL.find(([re]) => re.test(l.text))?.[1] || '';
  return html`<div class=${`lg-l ${lvl}`}>${ts && l.ts ? html`<s title=${`${new Date(l.ts).toLocaleString()} · ${l.ts}`}>${stamp(l.ts)}</s>` : null}${multiPod ? html`<b style=${`color:${color}`} title=${l.pod}>${shortPod(l.pod)}</b>` : null}${multiC ? html`<i>${l.container}</i>` : null}<span>${l.raw ? ansi(l.raw) : l.text}</span></div>`;
}

// LineBlock renders up to BLOCK lines straight into the output (no wrapper element). Preact looks at
// a block again only when lines are added to it or cut from it.
const LineBlock = ({ items }) => items.map((x) => x.vn);

function LogsTab({ kind, t, tab, ctl }) {
  const workload = kind !== 'pods';
  // Opened from a container's "Previous logs" button: start on that container's previous run.
  const [preset] = useState(() => { const p = tab.preset || {}; tab.preset = null; return p; });
  const [pod, setPod] = useState('');
  const [container, setContainer] = useState(preset.container || '');
  const [tail, setTail] = useState('500');
  const [follow, setFollow] = useState(true);
  const [previous, setPrevious] = useState(!!preset.previous);
  const [ts, setTs] = useState(() => { try { return localStorage.getItem('buddy.logs.ts') !== '0'; } catch { return true; } });
  const [wrap, setWrap] = useState(true);
  const [paused, setPaused] = useState(false);
  const [pods, setPods] = useState([]);
  const [containers, setContainers] = useState(preset.container ? [preset.container] : []);
  const [legend, setLegend] = useState([]);
  const [restart, setRestart] = useState(0);
  const [historyHref, setHistoryHref] = useState('');
  const [copied, setCopied] = useState(false);
  const [, setTick] = useState(0);
  const bump = () => setTick((n) => n + 1);
  // s: what the stream and the line output share, outside Preact's state so a line doesn't cost a
  // state change of its own. msg, when set, replaces the computed status line. lines are every line
  // kept; blocks hold the elements of the ones the filter shows, in the same order.
  const S = useRef(null);
  if (!S.current) {
    S.current = { es: null, lines: [], pending: [], raf: 0, colors: new Map(), multiPod: workload, multiC: false,
      q: '', ts, paused: false, streams: 0, omitted: 0, failed: [], msg: 'Connecting…', disconnected: false, shown: undefined,
      blocks: [], seq: 0, blockSeq: 0, toEnd: false, keepTop: null, gen: 0 };
  }
  const s = S.current;
  const outRef = useRef(null);
  // Previous run needs one pod: a workload's pods don't all have one.
  const noPrev = workload && !pod;
  const prevOn = previous && !noPrev;

  const color = (p) => { if (!s.colors.has(p)) s.colors.set(p, PALETTE[s.colors.size % PALETTE.length]); return s.colors.get(p); };
  const match = (l) => { const f = s.q.trim().toLowerCase(); return !f || l.text.toLowerCase().includes(f) || l.pod.toLowerCase().includes(f); };
  const setMsg = (msg = null) => { s.msg = msg; bump(); };
  // show adds the lines the filter lets through to the last block, starting a new block when it is
  // full. A line's element is made once, with the Time and pod/container columns as they are now.
  const show = (ls) => {
    for (const l of ls) {
      if (!match(l)) continue;
      let b = s.blocks.at(-1);
      if (!b || b.items.length >= BLOCK) s.blocks.push(b = { id: ++s.blockSeq, items: [], vn: null });
      b.items.push({ l, vn: html`<${LogLine} key=${l.seq} l=${l} ts=${s.ts} multiPod=${s.multiPod} multiC=${s.multiC} color=${s.multiPod ? color(l.pod) : ''} />` });
      b.vn = null;
    }
  };
  // reset starts the output over in a new element: dropping thousands of lines one by one is much
  // slower than replacing the element that holds them.
  const reset = () => { s.blocks = []; s.gen++; };
  // renderAll redraws every kept line, for a new filter or Time setting, and scrolls to the end.
  const renderAll = () => { reset(); show(s.lines); s.toEnd = true; bump(); };
  const flush = () => {
    s.raf = 0;
    if (s.paused || !s.pending.length) return;
    const out = outRef.current;
    // Near the bottom: stay at the bottom once the new lines are drawn.
    if (out.scrollHeight - out.scrollTop - out.clientHeight < 40) s.toEnd = true;
    const add = s.pending; s.pending = [];
    for (const l of add) l.seq = ++s.seq;
    add.sort((a, b) => (a.ts < b.ts ? -1 : a.ts > b.ts ? 1 : 0));
    // Streams start with their own backlog, so keep the merged view in time order.
    const last = s.lines.at(-1)?.ts || '';
    const inOrder = !last || !add[0].ts || add[0].ts >= last;
    s.lines.push(...add);
    if (!inOrder) {
      // A line older than what is shown: sort and redraw everything, at the same scroll position
      // unless following the end.
      if (!s.toEnd) s.keepTop = out.scrollTop;
      s.lines.sort((a, b) => (a.ts < b.ts ? -1 : a.ts > b.ts ? 1 : 0));
      s.lines = s.lines.slice(-MAX_LINES);
      reset();
      show(s.lines);
    } else {
      // Keep the newest MAX_LINES: mark the oldest as cut, then drop their elements from the front.
      const cut = s.lines.length - MAX_LINES;
      for (let i = 0; i < cut; i++) s.lines[i].cut = true;
      if (cut > 0) s.lines = s.lines.slice(cut);
      show(add.filter((l) => !l.cut));
      while (s.blocks.length) {
        const b = s.blocks[0];
        let n = 0;
        while (n < b.items.length && b.items[n].l.cut) n++;
        if (!n) break;
        if (n === b.items.length) { s.blocks.shift(); continue; }
        b.items = b.items.slice(n); b.vn = null;
        break;
      }
    }
    s.shown = s.lines.length;
    setMsg();
  };
  // After a render: scroll to the end when flush or renderAll asked for it, or back to where the
  // reader was after a redraw.
  useLayoutEffect(() => {
    const out = outRef.current;
    if (!out) return;
    if (s.toEnd) out.scrollTop = out.scrollHeight;
    else if (s.keepTop != null) out.scrollTop = s.keepTop;
    s.toEnd = false; s.keepTop = null;
  });

  // When this namespace's logs are collected, link to them: a workload's are every pod whose
  // name starts with its name, deleted ones included.
  useEffect(() => {
    let alive = true;
    api('/api/settings').then((st) => {
      const lc = st.logCollection;
      if (!alive || !lc?.enabled || !(lc.namespaces?.[t.cluster] || []).includes(t.namespace)) return;
      setHistoryHref('#logs?' + new URLSearchParams({ c: t.cluster, ns: t.namespace, pod: workload ? `${t.name}-` : t.name }));
    }).catch(() => {});
    return () => { alive = false; };
  }, []);

  // One stream per choice of pod, container, lines, follow and previous run; a new choice (or
  // reconnect) closes the old stream before opening the next.
  useEffect(() => {
    s.lines = []; s.pending = []; reset(); s.streams = 0; s.omitted = 0; s.failed = []; s.disconnected = false;
    const p = new URLSearchParams({ cluster: t.cluster, kind, namespace: t.namespace || '', name: t.name, tail, follow: follow && !prevOn ? '1' : '0', t: TOKEN });
    if (workload && pod) p.set('pod', pod);
    if (container) p.set('container', container);
    if (prevOn) p.set('previous', '1');
    setMsg('Connecting…');
    let opened = false, dead = false;
    const es = new EventSource('/api/logs?' + p);
    s.es = es;
    const stop = () => { dead = true; es.close(); if (s.es === es) s.es = null; cancelAnimationFrame(s.raf); s.raf = 0; };
    ctl.stop = stop;
    es.addEventListener('meta', (e) => {
      opened = true;
      const m = JSON.parse(e.data);
      s.streams = m.streams.length; s.omitted = m.omitted;
      s.multiPod = workload && !pod && new Set(m.streams.map((x) => x.pod)).size > 1;
      s.multiC = new Set(m.streams.map((x) => x.container)).size > 1;
      // Colours follow pod order so a pod keeps its colour across reconnects.
      m.pods.forEach(color);
      setLegend(s.multiPod ? [...new Set(m.streams.map((x) => x.pod))] : []);
      const add = (have, items) => have.concat(items.filter((x) => !have.includes(x)));
      if (workload) setPods((have) => add(have, m.pods));
      setContainers((have) => add(have, m.containers));
      setMsg(s.streams ? null : 'No containers to show.');
    });
    es.addEventListener('line', (e) => {
      const l = JSON.parse(e.data);
      if (l.text.includes('\x1b')) { l.raw = l.text; l.text = stripAnsi(l.text); } // keep colours, search the plain text
      s.pending.push(l);
      if (!s.raf) s.raf = requestAnimationFrame(flush);
    });
    es.addEventListener('end', (e) => { const x = JSON.parse(e.data); if (x.error) s.failed.push(`${x.pod}/${x.container}: ${x.error}`); setMsg(); });
    es.addEventListener('done', () => {
      es.close(); s.es = null; flush(); setMsg();
      // Nothing loaded and every stream failed: say why instead of "1 failed".
      if (!s.lines.length && s.failed.length && s.failed.length === s.streams) {
        setMsg(prevOn && s.failed.every((f) => /previous terminated container/.test(f))
          ? 'No previous run to show: this container hasn\'t restarted since the pod started.' : s.failed.join(' · '));
      }
    });
    es.onerror = async () => {
      if (s.es !== es) return;
      es.close(); s.es = null;
      if (opened) { s.disconnected = true; setMsg(); return; }
      // The stream never opened: fetch once to show the server's reason.
      try {
        const r = await fetch('/api/logs?' + new URLSearchParams({ ...Object.fromEntries(p), follow: '0', tail: '1' }), { headers: { 'X-Buddy-Token': TOKEN } });
        const why = r.ok ? 'Stream closed.' : (await r.text()).trim();
        if (!dead) setMsg(why);
      } catch (err) { if (!dead) setMsg(err.message); }
    };
    return stop;
  }, [pod, container, tail, follow, prevOn, restart]);

  const qTimer = useRef(0);
  useEffect(() => () => clearTimeout(qTimer.current), []);
  useEffect(() => { if (!copied) return; const h = setTimeout(() => setCopied(false), 1200); return () => clearTimeout(h); }, [copied]);

  const live = follow && !!s.es;
  const status = s.msg != null ? s.msg : html`${live ? html`<span class="dot ok"></span> streaming` : 'loaded'} ${s.streams} container${s.streams === 1 ? '' : 's'}${s.omitted ? ` (+${s.omitted} not shown)` : ''} · ${s.lines.length.toLocaleString()} lines${paused ? html` · <b>paused</b>` : null}${s.failed.length ? html` · <span style="color:var(--bad)" title=${s.failed.join('\n')}>${s.failed.length} failed</span>` : null}${s.disconnected ? html` · <span style="color:var(--warn)">disconnected</span> <a href="#" data-l="re" onClick=${(e) => { e.preventDefault(); setRestart((n) => n + 1); }}>reconnect</a>` : null}`;
  const chk = (key, on, set, label, extra = {}) => html`<label class="lg-chk" title=${extra.title}><input type="checkbox" role="switch" data-l=${key} checked=${on} disabled=${extra.disabled} onChange=${(e) => set(e.target.checked)} /> ${label}</label>`;
  return html`<div class="lg">
    <div class="lg-bar">
      ${workload ? html`<select class="lg-sel" data-l="pod" title="Pod" value=${pod} onChange=${(e) => { const v = e.target.value; if (!v) setPrevious(false); setPod(v); }}><option value="">All pods</option>${pods.map((x) => html`<option key=${x}>${x}</option>`)}</select>` : null}
      <select class="lg-sel" data-l="container" title="Container" value=${container} onChange=${(e) => setContainer(e.target.value)}><option value="">All containers</option>${containers.map((x) => html`<option key=${x}>${x}</option>`)}</select>
      <select class="lg-sel" data-l="tail" title="Lines to load first" value=${tail} onChange=${(e) => setTail(e.target.value)}><option value="100">last 100</option><option value="500">last 500</option><option value="2000">last 2000</option></select>
      ${chk('follow', follow, setFollow, 'Follow', { disabled: prevOn /* a finished run has nothing more to follow */ })}
      ${chk('previous', prevOn, setPrevious, 'Previous run', { disabled: noPrev, title: `${workload ? 'Pick a pod first: l' : 'L'}ogs of the container's previous run, the one that crashed or was restarted` })}
      ${chk('ts', ts, (v) => { setTs(v); s.ts = v; try { localStorage.setItem('buddy.logs.ts', v ? '1' : '0'); } catch { /* ignore */ } renderAll(); }, 'Time')}
      ${chk('wrap', wrap, setWrap, 'Wrap')}
      <input class="input lg-q" data-l="q" placeholder="Filter…" spellcheck=${false} autocomplete="off" onInput=${(e) => { s.q = e.target.value; clearTimeout(qTimer.current); qTimer.current = setTimeout(renderAll, 120); }} />
      <span class="spacer"></span>
      <button class="btn sm" data-l="pause" onClick=${() => { s.paused = !s.paused; setPaused(s.paused); if (!s.paused && s.pending.length) flush(); setMsg(); }}>${paused ? 'Resume' : 'Pause'}</button>
      <button class="btn sm" data-l="copy" title="Copy the visible lines" onClick=${() => { navigator.clipboard?.writeText(s.lines.filter(match).map((l) => (s.multiPod ? l.pod + ' ' : '') + l.text).join('\n')); setCopied(true); }}>${copied ? 'Copied' : 'Copy'}</button>
      <button class="btn sm" data-l="clear" onClick=${() => { s.lines = []; reset(); setMsg(); }}>Clear</button>
      <a class="btn sm" data-l="history" hidden=${!historyHref} href=${historyHref || undefined} title="Logs k8s-buddy collected on this computer: earlier runs and deleted pods too">Collected history</a>
    </div>
    <div class="lg-status muted" data-l="status" data-lines=${s.shown}>${status}</div>
    <div class="lg-legend" data-l="legend" hidden=${!legend.length}>${legend.map((x) => html`<button key=${x} class="lg-key" data-pod=${x} title="Show only this pod" onClick=${() => setPod(x)}><b style=${`color:${color(x)}`}>${shortPod(x)}</b>${x}</button>`)}</div>
    <div key=${s.gen} class=${wrap ? 'lg-out wrap' : 'lg-out'} data-l="out" ref=${outRef}>${s.blocks.map((b) => (b.vn ||= html`<${LineBlock} key=${b.id} items=${b.items} />`))}</div>
  </div>`;
}
