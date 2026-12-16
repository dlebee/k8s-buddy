// Usage-over-time charts from the local history: median line, min–max band, request (dashed) and
// limit/allocatable (solid) lines, and optionally a spike line with everything above it in red.
// Drag across a chart to zoom into that stretch. Plain SVG drawn by Preact, no library.
import { api } from '/static/common.js';
import { html, Fragment, useState, useEffect, useRef, useMemo } from '/static/ui.js';

const W = 600, H = 150, PAD = { l: 46, r: 8, t: 10, b: 20 };
const fmtCPU = (m) => (m >= 1000 ? `${+(m / 1000).toFixed(m >= 10000 ? 0 : 1)} core${m === 1000 ? '' : 's'}` : `${Math.round(m)}m`);
const fmtMem = (b) => { const u = ['B', 'Ki', 'Mi', 'Gi', 'Ti']; let i = 0; while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; } return `${b >= 100 || i === 0 ? Math.round(b) : b.toFixed(1)}${u[i]}`; };
const fmtWhen = (t) => new Date(t * 1000).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
const fmtRange = ([a, b]) => `${fmtWhen(a)} – ${fmtWhen(b)}`;

// Each chart gets its own id for the clip path of its red "above the spike line" part, so two
// charts on one page don't clip each other.
let uid = 0;

const WINDOWS = [[6, '6h'], [24, '24h'], [168, '7d'], [336, '14d']];

// Chart draws one resource (CPU or memory). onZoom(from, to) zooms the whole box into that stretch.
function Chart({ points, k, lines, fmt, label, bucket, onZoom }) {
  const svgRef = useRef(null);
  const [clipId] = useState(() => `uc-over-${++uid}`);
  const [hover, setHover] = useState(null); // { px, left, p } while the pointer is over the plot
  const [drag, setDrag] = useState(null); // { start, x } while dragging: the selection drawn

  const avg = points.map((p) => p[k]), peak = points.map((p) => p[k + 'Max']), low = points.map((p) => p[k + 'Min'] ?? p[k]);
  const gapAt = (i) => i > 0 && points[i].t - points[i - 1].t > (points[i - 1].step || bucket) * 2.5;
  const t0 = points[0].t, t1 = Math.max(points.at(-1).t, t0 + bucket);
  const top = Math.max(...peak, lines.req > 0 ? lines.req : 0, lines.lim > 0 ? lines.lim : 0, lines.over > 0 ? lines.over : 0, 1) * 1.1;
  const x = (t) => PAD.l + ((t - t0) / (t1 - t0 || 1)) * (W - PAD.l - PAD.r);
  const y = (v) => PAD.t + (1 - v / top) * (H - PAD.t - PAD.b);
  // The mouse's x in chart units, kept inside the plot area.
  const fx = (e) => { const r = svgRef.current.getBoundingClientRect(); return Math.min(W - PAD.r, Math.max(PAD.l, (e.clientX - r.left) / r.width * W)); };
  const tAt = (px) => t0 + ((px - PAD.l) / (W - PAD.l - PAD.r)) * (t1 - t0);

  // Press, drag across, release to zoom into that stretch. While the button is down the mouse is
  // followed anywhere in the window. A short click does nothing, except on a red column: that zooms
  // into the spike with some time around it. Unmounting mid-drag removes the window listeners.
  const stopDrag = useRef(null);
  useEffect(() => () => stopDrag.current?.(), []);
  const onMouseDown = (e) => {
    if (e.button !== 0) return;
    e.preventDefault();
    stopDrag.current?.();
    const c = e.target.closest?.('.spike-col');
    const col = c ? [+c.dataset.from, +c.dataset.to] : null;
    const start = fx(e);
    const move = (ev) => setDrag({ start, x: fx(ev) });
    const up = (ev) => {
      stop();
      const px = fx(ev);
      if (Math.abs(px - start) < 6) {
        if (col) { const [a, b] = col, pad = Math.max(1800, (b - a) * 2); onZoom(a - pad, b + pad); }
        return;
      }
      const a = tAt(Math.min(start, px)), b = tAt(Math.max(start, px));
      if (b - a >= 120) onZoom(a, b);
    };
    const stop = () => {
      window.removeEventListener('mousemove', move);
      window.removeEventListener('mouseup', up);
      stopDrag.current = null;
      setDrag(null);
    };
    window.addEventListener('mousemove', move);
    window.addEventListener('mouseup', up);
    stopDrag.current = stop;
  };
  // The tooltip shows the sample nearest the pointer, with a vertical line through it.
  const onMouseMove = (e) => {
    const r = svgRef.current.getBoundingClientRect();
    const ht1 = Math.max(points.at(-1).t, t0 + 1);
    const t = t0 + (((e.clientX - r.left) / r.width * W - PAD.l) / (W - PAD.l - PAD.r)) * (ht1 - t0);
    let best = points[0];
    for (const p of points) if (Math.abs(p.t - t) < Math.abs(best.t - t)) best = p;
    const px = PAD.l + ((best.t - t0) / (ht1 - t0)) * (W - PAD.l - PAD.r);
    setHover({ px, left: Math.min(Math.max(0, (px / W) * r.width - 80), r.width - 230), p: best });
  };
  // A new set of points (another window or zoom) drops a tooltip for a sample that may be gone.
  useEffect(() => { setHover(null); }, [points]);

  // Break lines where buckets are missing (history off, cluster unreachable) instead of bridging.
  const segs = (vals) => { let d = ''; points.forEach((p, i) => { d += `${!i || gapAt(i) ? 'M' : 'L'}${x(p.t).toFixed(1)},${y(vals[i]).toFixed(1)}`; }); return d; };
  const bands = [];
  { let run = []; const flush = () => { if (run.length) bands.push(`M${run.map((i) => `${x(points[i].t).toFixed(1)},${y(peak[i]).toFixed(1)}`).join('L')}L${run.slice().reverse().map((i) => `${x(points[i].t).toFixed(1)},${y(low[i]).toFixed(1)}`).join('L')}Z`); run = []; };
    points.forEach((p, i) => { if (gapAt(i)) flush(); run.push(i); }); flush(); }
  // A function, not a list of nodes: the band is drawn twice (plain, and red above the spike line),
  // and Preact needs fresh nodes for each place.
  const band = () => bands.map((d) => html`<path class="band" d=${d}/>`);
  const hline = (v, cls, txt) => v > 0 ? html`<line class=${cls} x1=${PAD.l} x2=${W - PAD.r} y1=${y(v)} y2=${y(v)}/><text class=${`lbl ${cls}`} x=${W - PAD.r - 2} y=${y(v) - 3} text-anchor="end">${txt} ${fmt(v)}</text>` : null;
  const ticks = [0, top / 2, top / 1.1].map((v) => html`<text class="ax" x=${PAD.l - 6} y=${y(v) + 3} text-anchor="end">${fmt(v)}</text><line class="grid" x1=${PAD.l} x2=${W - PAD.r} y1=${y(v)} y2=${y(v)}/>`);
  const span = t1 - t0, tf = (t) => new Date(t * 1000).toLocaleString([], span > 2 * 86400 ? { month: 'short', day: 'numeric' } : { hour: '2-digit', minute: '2-digit', hour12: false });
  const xt = [t0, (t0 + t1) / 2, t1].map((t, i) => html`<text class="ax" x=${x(t)} y=${H - 5} text-anchor=${['start', 'middle', 'end'][i]}>${tf(t)}</text>`);
  const peakAll = Math.max(...peak), avgAll = avg.reduce((a, b) => a + b, 0) / avg.length;
  // Above the spike line: the same band and line again, clipped to the area over it, in red.
  const hot = lines.over > 0 ? html`<clipPath id=${clipId}><rect x="0" y="0" width=${W} height=${Math.max(0, y(lines.over)).toFixed(1)}/></clipPath>
    <g clip-path=${`url(#${clipId})`} class="hot">${band()}<path class="avg" d=${segs(avg)}/></g>${hline(lines.over, 'over', lines.overLabel || 'spike line')}` : null;
  // Each run of points over the spike line: a red column behind the chart (never thinner than a
  // few pixels, so a 5-minute spike still shows in 14 days; click it to zoom in) and a dot on its peak.
  const runs = [];
  if (lines.over > 0) {
    points.forEach((p, i) => {
      if (!(peak[i] > lines.over)) return;
      const end = p.t + (p.step || bucket), last = runs.at(-1);
      if (last && !gapAt(i) && last.i === i - 1) { last.to = end; last.i = i; if (peak[i] > last.peak) { last.peak = peak[i]; last.at = p.t; } return; }
      runs.push({ from: p.t, to: end, i, peak: peak[i], at: p.t });
    });
  }
  const cols = runs.map((r) => {
    const a = x(r.from), b = x(r.to), w = Math.max(b - a, 4), left = (a + b) / 2 - w / 2;
    return html`<rect class="spike-col" data-from=${r.from} data-to=${r.to} x=${left.toFixed(1)} y=${PAD.t} width=${w.toFixed(1)} height=${H - PAD.t - PAD.b}><title>Over the line from ${fmtWhen(r.from)}, peak ${fmt(r.peak)}: click to zoom in</title></rect>`;
  });
  const dots = runs.map((r) => html`<i class="spike-dot" style=${`left:${(x(r.at) / W * 100).toFixed(2)}%;top:${(y(r.peak) / H * 100).toFixed(2)}%`}></i>`);
  const selOn = !!drag;
  return html`<div class="uc-chart" data-key=${k} data-t0=${t0} data-t1=${t1}>
    <div class="uc-head"><b>${label}${runs.length ? html` <span class="spike-n">${runs.length} spike${runs.length === 1 ? '' : 's'}</span>` : null}</b><span class="muted">avg ${fmt(avgAll)} · peak ${fmt(peakAll)}</span></div>
    <div class="uc-plot"><svg viewBox=${`0 0 ${W} ${H}`} preserveAspectRatio="none" ref=${svgRef}
      onMouseDown=${onMouseDown} onMouseMove=${onMouseMove} onMouseLeave=${() => setHover(null)}>${ticks}${cols}${band()}<path class="avg" d=${segs(avg)}/>${points.length < 4 ? points.map((p, i) => html`<circle class="dot" cx=${x(p.t).toFixed(1)} cy=${y(avg[i]).toFixed(1)} r="3"/>`) : null}${hline(lines.req, 'req', 'request')}${hline(lines.lim, 'lim', lines.limLabel || 'limit')}${hot}
      <rect class="sel" x=${selOn ? Math.min(drag.start, drag.x) : 0} y=${PAD.t} width=${selOn ? Math.abs(drag.x - drag.start) : 0} height=${H - PAD.t - PAD.b} visibility=${selOn ? 'visible' : 'hidden'}/>
      <line class="cross" x1=${hover ? hover.px : 0} x2=${hover ? hover.px : 0} y1=${PAD.t} y2=${H - PAD.b} visibility=${hover ? 'visible' : 'hidden'}/>${xt}</svg>${dots}</div>
    <div class="uc-tip" hidden=${!hover} style=${hover ? `left:${hover.left}px` : undefined}>${hover ? html`${fmtWhen(hover.p.t)} · avg <b>${fmt(hover.p[k])}</b> · peak <b>${fmt(hover.p[k + 'Max'])}</b>` : null}</div></div>`;
}

// HistoryChart shows CPU and memory charts for a node, pod or workload, with buttons for the time
// window. Options:
// hours: the window it opens with (24 by default);
// overPct: {cpu, mem}, a spike line at that share of the limit (or allocatable), what went above
// it in red;
// focus: {from, to} (unix seconds), offered as "Zoom to the spike";
// loading: what to show until the first answer arrives (nothing by default).
// An answer for another object, or one that arrives after the chart is gone, is dropped.
export function HistoryChart({ cluster, kind, namespace = '', name, allocatable = false, overPct = null, focus = null, hours: startHours = 24, loading = null }) {
  const id = [cluster, kind, namespace, name, startHours].join('\n');
  // What is drawn: the answer, the window it was asked for and the zoomed stretch ([from, to]).
  const [shown, setShown] = useState(null); // { id, r, hours, range } or { id, error }
  const seq = useRef(0);
  // The same array until the answer or the zoom changes, so a redraw of the page around the chart
  // (the drawer refreshes every few seconds) keeps an open tooltip.
  const pts = useMemo(() => {
    if (!shown?.r?.points) return [];
    const { r, range } = shown;
    return range ? r.points.filter((p) => p.t + (p.step || 60) > range[0] && p.t < range[1]) : r.points;
  }, [shown]);
  // load asks for `hours` of history and draws it with `range` once it arrives. Until then the
  // previous chart stays; a newer load, another object or unmounting drops this answer.
  const load = (hours, range) => {
    const my = ++seq.current;
    api('/api/usage/history?' + new URLSearchParams({ cluster, kind, namespace, name, hours })).then(
      (r) => { if (my === seq.current) setShown({ id, r, hours, range }); },
      (e) => { if (my === seq.current) setShown({ id, error: e.message.replace(/^\d+ /, '') }); });
  };
  useEffect(() => { load(startHours, null); return () => { seq.current++; }; }, [id]);

  if (!shown || shown.id !== id) return loading ? html`<p class="muted">${loading}</p>` : null;
  if (shown.error != null) return html`<p class="muted">${shown.error}</p>`;
  const { r, hours, range } = shown;
  if (!r.enabled) return html`<p class="muted">Usage history is off. Turn it on in Settings to graph usage over time.</p>`;
  const setRange = (rg) => setShown((s) => ({ ...s, range: rg }));
  const maxH = (r.retentionDays || 7) * 24;
  const wins = [...WINDOWS.filter(([h]) => h < maxH), [maxH, `all (${r.retentionDays}d)`]];
  const zoomToFocus = () => {
    const need = (Date.now() / 1000 - focus.from) / 3600;
    const rg = [focus.from, focus.to];
    if (need > hours) load(wins.map(([h]) => h).find((h) => h >= need) || maxH, rg); else setRange(rg);
  };
  const i = r.info || {};
  const line = (lim, pct) => (overPct && lim > 0 ? lim * pct / 100 : 0);
  const over = overPct && { cpu: line(i.cpuLim, overPct.cpu), mem: line(i.memLim, overPct.mem) };
  const limLabel = allocatable ? 'allocatable' : 'limit';
  const onZoom = (a, b) => setRange([a, b]);
  return html`<${Fragment}>
    <div class="uc-bar"><div class="seg uc-win">${wins.map(([h, l]) => html`<button key=${h} data-h=${h} class=${h === hours && !range ? 'on' : ''} onClick=${() => load(h, null)}>${l}</button>`)}</div>
      <div class="uc-zoom">${focus ? html`<button class="btn sm" data-zoom="focus" onClick=${zoomToFocus}>🔍 Zoom to the spike</button>` : null}${range ? html`<button class="btn sm" data-zoom="out" onClick=${() => setRange(null)}>Zoom out</button>` : null}<span class="muted">${range ? `${fmtRange(range)} · ` : ''}drag across a chart to zoom</span></div></div>
    ${pts.length ? html`
      <${Chart} key="cpu" points=${pts} k="cpu" lines=${{ req: i.cpuReq, lim: i.cpuLim, limLabel, over: over?.cpu, overLabel: overPct && `${overPct.cpu}% line` }} fmt=${fmtCPU} label="CPU" bucket=${r.bucketSeconds} onZoom=${onZoom} />
      <${Chart} key="mem" points=${pts} k="mem" lines=${{ req: i.memReq, lim: i.memLim, limLabel, over: over?.mem, overLabel: overPct && `${overPct.mem}% line` }} fmt=${fmtMem} label="Memory" bucket=${r.bucketSeconds} onZoom=${onZoom} />`
      : html`<p class="muted">${range ? 'No samples in this stretch.' : 'No samples yet for this window. History is recorded once a minute while the app runs; graphs fill in as it goes.'}</p>`}
    <p class="muted rv-small">Recorded locally every minute, kept ${r.retentionDays} days · 1-minute detail for 6 h, then 5-minute to 2 days, then 15-minute · line = median, band = min to max${over ? ' · red = above the spike line' : ''}${i.pods > 1 ? ` · summed over ${i.pods} pods` : ''}</p>
  <//>`;
}
