// The galaxy: upgrades as something to look at, all clusters near each other in one sky. Every node
// is a box with its pods in it, by name: orange while they leave, yellow while they start. A moved pod flies from its old node to its new one, by way of the middle while no node takes it. A
// line between the two nodes says which workloads moved, until a while after they are ready.
// On the left are the ways in from outside, of two kinds: an ingress controller or gateway leads to its
// ingresses and through them to pods; a load balancer or node port leads straight to pods. Sparks show where a request could go; no traffic is measured.
import { cssZoom } from '/static/common.js';
import { html, useRef, useEffect, useState } from '/static/ui.js';

// Its own colors: the sky is dark in the light theme too.
const PHASE = {
  idle: ['#8b9bb8', ''], waiting: ['#8b9bb8', 'old version'], draining: ['#ffab4a', 'draining'], drained: ['#6f86b8', 'emptied'], replacing: ['#ffab4a', 'being replaced'],
  down: ['#ff6b6b', 'not ready'], joining: ['#5cc8ff', 'joining'], done: ['#4be39a', 'upgraded'],
};
const POD = { ready: '#dfe9ff', starting: '#ffd34d', pending: '#ff7d7d', leaving: '#ff9a3c', failing: '#ff4d4d' };
const FLY = 3200, FADE = 900, LEFT = 4000, GROW = 1200;
const LANE = { ready: '#4be39a', starting: '#ffd34d', pending: '#ff7d7d' }, RECENT = 60000, LINGER = 15 * 60000, MAX_LANES = 10;
const VIA = '#c3a6ff', LB = '#7fe3ff', BROKEN = '#ff6b6b', OFF = '#64708a';
const DOOR = { controller: 'Ingress controller', gateway: 'Gateway', lb: 'Load balancer', nodeport: 'Node port' };
const TAU = Math.PI * 2, MAX_ZOOM = 4, OUT_ZOOM = 0.25, HEAD = 40, TILE_W = 900, TILE_H = 560;
const HUES = ['#4b6bff', '#a04bff', '#1fb5a8', '#e0568f', '#d08a3a', '#4aa3ff'];
const ease = (t) => (t < 0.5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2);
// short cuts the middle out of a name: names in a cluster often start the same and differ at the end.
const short = (s, n) => (s.length <= n ? s : s.slice(0, Math.ceil((n - 1) * 0.4)) + '…' + s.slice(-Math.floor((n - 1) * 0.6)));
// tail keeps the end of a node's name: that is where nodes of a pool differ.
const tail = (name, n) => { if (name.length <= n) return name; const last = name.slice(name.lastIndexOf('-') + 1); return last.length <= n && last.length > 3 ? last : '…' + name.slice(1 - n); };
// address is what a load balancer is reached by: its DNS name if it has one, else its IP.
const address = (t) => (t.dns || [])[0] || t.addresses[0] || '';
// share is how many requests failed, as text.
const share = ({ requests: n, errors: e }) => (!n ? 'no requests' : !e ? 'no errors' : `${e / n < 0.001 ? '<0.1' : ((100 * e) / n).toFixed(e / n < 0.1 ? 1 : 0)}% errors`);
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));

const PITCH = 24, CHIP = 165, LABEL = 26; // a row of pods, the least width of a pod with its name, the room for a node's name

// layout stacks boxes from top to bottom, one per node, each as high as its number of pods asks. It
// looks for the columns of nodes and of pods in them that let the names be largest, and once they are
// large enough keeps the fewest columns, for the longest names. On the right is
// room for the lines of what moved.
export function layout(counts, w, h) {
  const n = counts.length, side = Math.min(170, w * 0.3);
  let best = null;
  for (let cols = 1; cols <= n; cols++) {
    const rows = Math.ceil(n / cols), bw = Math.min(620, (w - side) / cols - (cols > 1 ? 44 : 0));
    for (let pc = 1; pc <= 12; pc++) {
      const need = Array.from({ length: cols }, (_, c) => counts.slice(c * rows, (c + 1) * rows).reduce((t, v) => t + Math.max(1, Math.ceil(v / pc)) * PITCH + 12, 0));
      const k = Math.min(1.35, (h - rows * LABEL) / Math.max(...need), (bw - 12) / pc / CHIP);
      if (k > 0.3 && (!best || k > best.k + (best.k > 0.95 ? 0.3 : 0.02))) best = { k, cols, rows, pc, bw };
    }
  }
  if (!best) return null;
  const { k, cols, rows, pc, bw } = best, at = [], cell = (w - side) / cols;
  for (let c = 0; c < cols; c++) {
    const part = counts.slice(c * rows, (c + 1) * rows).map((v) => (Math.max(1, Math.ceil(v / pc)) * PITCH + 12) * k);
    const gap = Math.min(26, (h - part.reduce((t, v) => t + v + LABEL, 0)) / Math.max(1, part.length));
    let y = 0;
    for (const bh of part) { y += LABEL; at.push([cell * (c + 0.5), y + bh / 2, bh]); y += bh + Math.max(0, gap); }
  }
  return { k, pc, w: bw, at, cols };
}

// Sky is one cluster in the galaxy view, drawn in its own coordinates: from 0,0 to w,h, with its name above.
class Sky {
  constructor(space, name) {
    this.space = space; this.g = space.g; this.name = name; this.still = space.still;
    this.nodes = new Map(); this.dots = new Map(); this.w = 0; this.h = 0;
    this.mid = { x: 0, y: 0, w: 200, h: 40, k: 1, pc: 1, slots: [] };
    this.doors = []; this.pills = []; this.logs = new Map(); this.band = 0;
  }

  place(jump) {
    const live = [...this.nodes.values()].filter((n) => !n.dying).sort((a, b) => (a.d.pool + '/' + a.d.name).localeCompare(b.d.pool + '/' + b.d.name));
    if (!this.w || !live.length) return;
    // With a way in, the left is kept for it. Under the nodes is room for pods waiting for one.
    this.arrange(this.w);
    // A box that empties keeps its size for a while, so that the others don't shift under moving pods.
    const now = performance.now();
    for (const n of live) {
      const v = n.slots.length;
      if (v >= (n.cap || 0)) { n.cap = v; n.full = now; } else if (now - n.full > 60000) n.cap = v;
    }
    const l = layout(live.map((n) => n.cap), this.w - this.band - 40, this.h - 100);
    this.crowded = !l;
    if (!l) return;
    live.forEach((n, i) => {
      Object.assign(n, { tx: l.at[i][0] + this.band + 24, ty: l.at[i][1] + 2, tw: l.w, th: l.at[i][2], k: l.k, pc: l.pc });
      if (jump || n.x === undefined) Object.assign(n, { x: n.tx, y: n.ty, w: n.tw, h: n.th });
    });
    const m = this.mid, wide = l.cols > 1 ? this.w - this.band - 60 : l.w, v = Math.max(1, m.slots.length);
    m.k = 0;
    for (let pc = 1; pc <= 16; pc++) { const k = Math.min(1, 56 / (Math.ceil(v / pc) * PITCH + 12), (wide - 12) / pc / CHIP); if (k > m.k + 0.02) { m.k = k; m.pc = pc; } }
    m.w = wide; m.h = (Math.ceil(v / m.pc) * PITCH + 12) * m.k;
    m.x = l.cols > 1 ? this.band + 24 + wide / 2 : live[0].tx; m.y = this.h - 38;
  }

  home(d) { return (d.p.node && this.nodes.get(d.p.node)) || this.mid; }

  at(d) {
    const c = d.home, cw = (c.w - 12) / c.pc, high = PITCH * c.k;
    return [c.x - c.w / 2 + 6 + (d.slot % c.pc + 0.5) * cw, c.y - c.h / 2 + 6 * c.k + (Math.floor(d.slot / c.pc) + 0.5) * high, cw - 5, high - 4 * c.k];
  }

  update(d) {
    const now = performance.now(), first = !this.ready;
    this.ready = true;
    this.run = d.run;
    const names = new Set(d.nodeList.map((n) => n.name));
    for (const n of d.nodeList) {
      let c = this.nodes.get(n.name);
      if (!c || c.dying) { c = { slots: [], born: first ? 0 : now }; this.nodes.set(n.name, c); }
      c.d = n;
      // New since the upgrade started, not merely changed.
      c.fresh = !!d.run && new Date(n.created) > new Date(d.run.started);
    }
    for (const [name, c] of this.nodes) if (!names.has(name) && !c.dying) c.dying = now;
    this.traffic(d.traffic || []);
    this.routes(d.moves);

    if (this.crowded) { // what left goes when it is drawn, and now nothing is
      for (const [id, dot] of this.dots) if (dot.gone && now - dot.gone > LEFT) { this.free(dot); this.dots.delete(id); }
      for (const [name, c] of this.nodes) if (c.dying && now - c.dying > LEFT) this.nodes.delete(name);
    }
    const pods = new Map((d.pods || []).map((p) => [p.id, p]));
    const from = new Map(d.moves.filter((m) => m.newId).map((m) => [m.newId, m]));
    const free = (dot) => { const s = dot.home.slots; if (s[dot.slot] === dot) s[dot.slot] = undefined; while (s.length && !s[s.length - 1]) s.pop(); };
    const sit = (dot) => {
      const h = this.home(dot);
      let i = h.slots.findIndex((x) => !x);
      if (i < 0) i = h.slots.length;
      h.slots[i] = dot; dot.slot = i; dot.home = h;
    };
    let wave = 0;
    const fly = (dot, x, y) => { dot.fly = { x, y, at: now + Math.min(wave++ * 70, 1400), bend: (dot.slot % 2 ? 1 : -1) * (0.12 + (dot.slot % 5) * 0.03) }; };
    const fresh = [];
    for (const p of pods.values()) {
      const dot = this.dots.get(p.id);
      if (!dot) { fresh.push(p); continue; }
      const moved = dot.p.node !== p.node || (p.node && this.nodes.get(p.node) !== dot.home); // or its node came back as a new one
      const [x, y] = [dot.x, dot.y];
      if (moved) free(dot);
      dot.p = p; dot.gone = 0;
      if (moved) { sit(dot); if (x !== undefined) fly(dot, x, y); }
    }
    fresh.sort((a, b) => a.name.localeCompare(b.name));
    for (const p of fresh) {
      const dot = { p, born: first ? 0 : now };
      const m = from.get(p.id), old = m && this.dots.get(m.id), src = m && this.nodes.get(m.from);
      this.dots.set(p.id, dot);
      sit(dot);
      if (first || !m) continue;
      const [x, y] = old && old.x !== undefined ? [old.x, old.y] : src ? [src.x, src.y] : [this.mid.x, this.mid.y];
      dot.born = 0;
      fly(dot, x, y);
    }
    for (const [id, dot] of this.dots) {
      if (pods.has(id) || dot.gone) continue;
      dot.gone = now; // it stays a moment, to be seen leaving
    }
    this.free = free;
    this.place(first);
  }

  // routes gathers the moves of now and a moment ago into one line per pair of nodes.
  routes(moves) {
    const lanes = new Map(), now = Date.now();
    for (const m of moves) {
      const state = m.state === 'ready' ? 'ready' : m.to ? 'starting' : 'pending';
      if (m.state === 'covered' || m.from === m.to || (state === 'ready' && now - new Date(m.readyAt) > LINGER)) continue;
      const k = m.from + '>' + (m.to || '');
      let l = lanes.get(k);
      if (!l) { l = { from: m.from, to: m.to, what: new Map(), count: 0, open: 0, at: 0 }; lanes.set(k, l); }
      l.what.set(m.workload, (l.what.get(m.workload) || 0) + 1);
      l.count++; l.at = Math.max(l.at, +new Date(m.leftAt));
      if (state !== 'ready') l.open++;
      else if (now - new Date(m.readyAt) < RECENT) l.recent = true;
    }
    this.lanes = [...lanes.values()].sort((a, b) => (b.open > 0) - (a.open > 0) || b.at - a.at).slice(0, MAX_LANES);
    for (const l of this.lanes) {
      const list = [...l.what].sort((a, b) => b[1] - a[1]).map(([w, n]) => short(w, 30) + (n > 1 ? ` ×${n}` : ''));
      l.text = list.length > 5 ? [...list.slice(0, 4), `+${list.length - 4} more`] : list;
      l.color = !l.to ? LANE.pending : l.open ? LANE.starting : LANE.ready;
    }
  }

  // drawLanes draws the lines and returns where their texts go: those are drawn last, over everything.
  drawLanes(now) {
    const { g } = this, notes = [];
    for (const l of this.lanes || []) {
      const a = this.nodes.get(l.from), b = l.to ? this.nodes.get(l.to) : this.mid;
      if (!a || !b || a.x === undefined || b.x === undefined || (!l.to && !this.mid.slots.some(Boolean))) continue;
      const dx = b.x - a.x, dy = b.y - a.y, column = Math.abs(dx) < 20;
      // In one column: around the right side. Else from side to side, above or below what is between.
      const right = column || dx > 0 ? 1 : -1, x1 = a.x + (right * a.w) / 2 + 3, y1 = a.y + (dy > 0 ? 5 : -5), x2 = b.x + ((column ? 1 : -right) * b.w) / 2 + (column ? 9 : -9 * right), y2 = b.y + (dy > 0 ? -5 : 5);
      const cx = column ? Math.max(x1, x2) + 2 * clamp(16 + Math.abs(dy) * 0.07 + (dy > 0 ? 7 : 0), 22, 80) : (x1 + x2) / 2, cy = column ? (y1 + y2) / 2 : (y1 + y2) / 2 - 40;
      const nx = column ? 1 : 0, ny = column ? 0 : -1;
      g.strokeStyle = g.fillStyle = l.color; g.lineWidth = clamp(1.5 + Math.sqrt(l.count) * 0.6, 2, 5);
      g.globalAlpha = l.open ? 0.9 : l.recent ? 0.7 : 0.38;
      if (l.open) { g.setLineDash([10, 7]); g.lineDashOffset = this.still ? 0 : -now / 28; }
      g.beginPath(); g.moveTo(x1, y1); g.quadraticCurveTo(cx, cy, x2, y2); g.stroke(); g.setLineDash([]);
      const t = Math.atan2(y2 - cy, x2 - cx);
      g.beginPath(); g.moveTo(x2 + 6 * Math.cos(t), y2 + 6 * Math.sin(t));
      for (const side of [2.6, -2.6]) g.lineTo(x2 + 9 * Math.cos(t + side), y2 + 9 * Math.sin(t + side));
      g.fill(); g.globalAlpha = 1;
      notes.push({ text: l.text, x: (x1 + 2 * cx + x2) / 4, y: (y1 + 2 * cy + y2) / 4, nx, ny, color: l.color });
    }
    return notes;
  }

  traffic(list) {
    const by = (a, b) => (a.namespace + a.name).localeCompare(b.namespace + b.name);
    this.ways = [...list].sort(by).map((t) => ({ t, key: t.kind + '/' + t.namespace + '/' + t.name, via: t.kind === 'controller' || t.kind === 'gateway' }));
    this.front = new Set(this.ways.filter((o) => o.via).flatMap((o) => o.t.pods));
  }

  // arrange places the ways in. When there isn't room for all, the ones with a problem stay in sight.
  arrange(wide) {
    const ways = this.ways || [], bad = (t) => (t.problem || (t.services === undefined && t.total && !t.pods.length) ? 0 : 1);
    const some = (l, n, of) => { const keep = new Set([...l].sort((a, b) => bad(of(a)) - bad(of(b))).slice(0, n)); return l.filter((x) => keep.has(x)); };
    this.band = ways.length ? clamp(wide * 0.38, 210, 480) : 0;
    const via = ways.filter((o) => o.via), direct = ways.filter((o) => !o.via), W = this.band, top = 30, bottom = this.h - 12;
    // Load balancers take two lines each, with the address on top, as long as they all fit.
    const fit = (h) => Math.max(1, Math.floor(((bottom - top) * (via.length ? 0.5 : 1) - 44) / h)), two = W >= 260 ? 2 : 1;
    const high = direct.length <= fit(40) * two ? 40 : 27, tallest = fit(high);
    const cols = direct.length > tallest ? two : 1, all = Math.ceil(direct.length / cols);
    const rows = Math.min(all, tallest);
    this.chips = some(direct, rows * cols, (o) => o.t);
    this.chipsMore = direct.length - this.chips.length;
    const lbTop = direct.length ? bottom - rows * high - 22 : bottom, cw = (W - 24 - (cols - 1) * 8) / cols;
    this.chips.forEach((o, i) => Object.assign(o, { x: 14 + (i % cols) * (cw + 8) + cw / 2, y: (via.length ? lbTop : top) + 22 + Math.floor(i / cols) * high + (high - 5) / 2, w: cw, h: high - 5 }));
    this.lbTop = via.length ? lbTop : top;
    // Each controller gets its share of the rows, and stands in the middle of its ingresses.
    const room = Math.max(1, Math.floor((lbTop - top - 34) / 40));
    this.ctrls = some(via, room, (o) => o.t); this.pills = []; this.pillsMore = 0;
    const want = this.ctrls.map((o) => Math.max(1, o.t.services.length)), give = want.map(() => 1);
    for (let left = room - give.length; left > 0; left--) {
      let k = -1;
      want.forEach((w, i) => { if (give[i] < w && (k < 0 || give[i] / w < give[k] / want[k])) k = i; });
      if (k < 0) break;
      give[k]++;
    }
    const used = give.reduce((a, b) => a + b, 0), step = Math.min(58, (lbTop - top - 34) / Math.max(1, used)), x1 = 14 + W * 0.14, x2 = W * 0.69;
    let y = top + 22;
    this.ctrls.forEach((o, i) => {
      Object.assign(o, { x: x1, y: y + (give[i] * step) / 2, w: W * 0.28, h: give[i] * step >= 72 ? 64 : 48 });
      some(o.t.services, give[i], (s) => s).forEach((s, k) => this.pills.push({ s, door: o, key: o.key + '>' + s.namespace + '/' + s.name, x: x2, y: y + (k + 0.5) * step, w: W * 0.6, h: 34 }));
      this.pillsMore += Math.max(0, o.t.services.length - give[i]);
      y += give[i] * step;
    });
    this.doors = [...this.ctrls, ...this.chips];
  }

  box(o, color, fill, round) {
    const { g } = this;
    g.fillStyle = fill; g.strokeStyle = color; g.lineWidth = o === this.over ? 2.5 : 1.3;
    g.beginPath(); g.roundRect(o.x - o.w / 2, o.y - o.h / 2, o.w, o.h, round); g.fill(); g.stroke();
  }
  // host writes a DNS name or IP. Names differ at the start, so a long one loses its end.
  host(s, x, y, color, size, room) {
    const { g } = this;
    g.font = `600 ${size}px system-ui, sans-serif`;
    let n = s.length;
    while (n > 3 && g.measureText(n < s.length ? s.slice(0, n) + '…' : s).width > room) n--;
    this.text(n < s.length ? s.slice(0, n) + '…' : s, x, y, color, size, room + 1);
  }
  text(s, x, y, color, size, room, align = 'left') { // cut to the room there is
    const { g } = this;
    g.font = `600 ${size}px system-ui, sans-serif`; g.textAlign = align; g.textBaseline = 'middle'; g.fillStyle = color;
    for (let n = Math.min(s.length, Math.ceil(room / 4)); n > 3 && g.measureText(short(s, n)).width > room; n--) s = short(s, n - 1);
    g.fillText(s, x, y);
  }
  // toNodes draws one line to each node with a ready pod behind o. Pointing at o lights its lines.
  toNodes(o, pods, color) {
    const { g } = this, lit = o === this.over, seen = new Set();
    for (const id of pods) {
      const p = this.dots.get(id), c = p && this.nodes.get(p.p.node);
      if (!c || (!lit && seen.has(c)) || c.x === undefined || p.x === undefined) continue; // lit: to each pod, else once per node
      seen.add(c);
      const x = o.x + o.w / 2, ex = lit ? p.x - p.w / 2 : c.x - c.w / 2, ey = lit ? p.y : clamp(o.y, c.y - c.h / 2 + 6, c.y + c.h / 2 - 6), m = (x + c.x - c.w / 2) / 2;
      g.strokeStyle = color; g.lineWidth = lit ? 2.2 : 1; g.globalAlpha = lit ? 0.95 : 0.2;
      g.beginPath(); g.moveTo(x, o.y); g.bezierCurveTo(m, o.y, m, ey, c.x - c.w / 2, ey); g.lineTo(ex, ey); g.stroke();
    }
    g.globalAlpha = 1;
  }

  // hits is what the access log says about a controller, or about a service behind it.
  hits(o) {
    if (!o.door) return this.logs.get(o.t.namespace + '/' + o.t.name);
    const log = this.logs.get(o.door.t.namespace + '/' + o.door.t.name);
    return log && log.services[o.s.namespace + '/' + o.s.name];
  }
  outside() {
    const { g, band: W } = this;
    if (!this.doors.length) return;
    for (const o of this.chips) this.toNodes(o, o.t.pods, LB);
    for (const o of this.pills) if (!o.door.t.problem) this.toNodes(o, o.s.pods, VIA);
    const more = (n) => (n ? ` · +${n} more` : '');
    if (this.ctrls.length) {
      this.text('Ingress controllers', 14, 20, VIA, 13, W * 0.37);
      this.text(`Ingresses${more(this.pillsMore)}`, W * 0.4, 20, VIA, 13, W * 0.58);
    }
    if (this.chips.length) this.text(`Load balancers, straight to pods${more(this.chipsMore)}`, 14, this.lbTop + 6, LB, 13, W - 20);
    for (const o of this.pills) {
      const { s, door: c } = o, off = !s.total, fail = c.t.problem || (!off && !s.pods.length), color = fail ? BROKEN : off ? OFF : VIA;
      const lit = this.over === o || this.over === c, x1 = c.x + c.w / 2, x2 = o.x - o.w / 2, m = (x1 + x2) / 2;
      g.strokeStyle = color; g.lineWidth = lit ? 2.2 : 1.3; g.globalAlpha = lit ? 1 : 0.6;
      if (fail) g.setLineDash([4, 4]);
      g.beginPath(); g.moveTo(x1, c.y); g.bezierCurveTo(m, c.y, m, o.y, x2, o.y); g.stroke(); g.setLineDash([]); g.globalAlpha = 1;
    }
    for (const o of this.pills) {
      const { s } = o, off = !s.total, fail = !off && !s.pods.length, left = o.x - o.w / 2 + 9, hits = this.hits(o), errs = !!hits && hits.errors > 0;
      this.box(o, fail || errs ? BROKEN : off ? OFF : VIA, fail || errs ? '#331522' : '#1a1838', 17);
      // The URL is what people know it by; its ingress's name goes behind the state.
      const [url] = s.urls, name = (s.ingresses[0] || s.name) + (s.ingresses.length > 1 ? ` +${s.ingresses.length - 1}` : ''), also = s.urls.length > 1 ? ` +${s.urls.length - 1}` : '';
      g.font = '600 12.5px system-ui, sans-serif';
      const aw = also ? g.measureText(also).width : 0;
      this.text(url ? url.replace(/^https?:\/\//, '') : name, left, o.y - 7, '#f1f5ff', 12.5, o.w - 18 - aw);
      if (aw) this.text(also, o.x + o.w / 2 - 9, o.y - 7, '#b9b3e0', 12.5, aw + 4, 'right');
      this.text(s.missing ? 'its service is missing' : off ? 'no pods' : fail ? 'no ready pod' : `${s.pods.length}/${s.total} ready${errs ? ` · ${share(hits)}` : ''}${url ? ` · ${name}` : ''}`, left, o.y + 8, fail || errs ? '#ffb3b3' : '#b9b3e0', 11, o.w - 18);
    }
    for (const o of this.ctrls) {
      const { t } = o, left = o.x - o.w / 2 + 9, log = this.hits(o), errs = !!log && log.recent.errors > 0;
      this.way(o, t.problem ? BROKEN : VIA);
      this.box(o, t.problem || errs ? BROKEN : VIA, t.problem ? '#331522' : '#33275f', 9);
      // With room for it, a third line has its error rate, or where it answers when there is no rate.
      const rate = log && !t.problem ? (log.readable ? share(log.recent) : log.problem ? "can't read logs" : 'no access log') : '', at = address(t), low = o.h > 50 && (rate || at) ? 7 : 0;
      if (low && rate) this.text(rate, left, o.y + 19, errs ? '#ff8f8f' : log.readable ? '#8fe3bb' : '#b9b3e0', 11.5, o.w - 16);
      else if (low) this.host(at, left, o.y + 19, '#b9b3e0', 11, o.w - 16);
      this.text(t.name, left, o.y - 9 - low, '#fff', 13.5, o.w - 16);
      this.text(t.problem ? 'nothing gets in' : t.total ? (rate && !low && errs ? `${t.ready}/${t.total} · ${rate}` : `${t.ready}/${t.total} ready`) : DOOR[t.kind], left, o.y + 10 - low, t.problem || (errs && !low) ? '#ffb3b3' : '#d8c9ff', 12, o.w - 16);
    }
    for (const o of this.chips) {
      const { t } = o, left = o.x - o.w / 2, n = t.problem ? '×' : `${t.ready}/${t.total}`;
      if (left < 20) this.way(o, t.problem ? BROKEN : LB);
      this.box(o, t.problem ? BROKEN : '#4f86a8', t.problem ? '#331522' : '#0f2136', 5);
      const at = address(t), bright = t.problem ? '#ffd0d0' : '#e6f6ff', dim = t.problem ? '#d99a9a' : '#8fb4cc', room = o.w - 50;
      if (!at) this.text(t.name, left + 7, o.y + 0.5, bright, 12, room);
      else if (o.h > 30) { this.host(at, left + 8, o.y - 7.5, bright, 12.5, room); this.text(t.name, left + 8, o.y + 8, dim, 11, room); }
      else { // one line: the name gets what the address leaves
        g.font = '600 12px system-ui, sans-serif';
        const aw = Math.min(g.measureText(at).width, room * 0.62);
        this.host(at, left + 7, o.y + 0.5, bright, 12, aw + 1);
        if (room - aw > 40) this.text(t.name, left + 15 + aw, o.y + 0.5, dim, 11, room - aw - 10);
      }
      this.text(n, left + o.w - 7, o.y + 0.5, t.problem ? BROKEN : LB, 12, 34, 'right');
    }
  }
  way(o, color) {
    const { g } = this;
    g.strokeStyle = color; g.lineWidth = 1.6; g.beginPath(); g.moveTo(0, o.y); g.lineTo(o.x - o.w / 2, o.y); g.stroke();
  }

  // paint draws the cluster and returns the texts to put on top of everything.
  paint(now, hue) {
    const { g, w, h } = this;
    g.save(); g.translate(w / 2, h / 2); g.scale(w * 0.6, h * 0.62); // its nebula
    const glow = g.createRadialGradient(0, 0, 0.05, 0, 0, 1);
    glow.addColorStop(0, hue + '38'); glow.addColorStop(0.6, hue + '1a'); glow.addColorStop(1, hue + '00');
    g.fillStyle = glow; g.fillRect(-1, -1, 2, 2); g.restore();
    const big = clamp(15 / this.space.z, 17, 34);
    this.text(this.name, 14, 10 - HEAD / 2, '#fff', big, w * 0.5);
    this.headW = Math.min(w * 0.5, g.measureText(this.name).width) + 14;
    this.text(this.say || 'Loading…', this.headW + 16, 11 - HEAD / 2, '#b9c6ea', big * 0.78, w - this.headW - 30);
    if (!this.ready) return [];
    if (this.crowded) { this.label('Too many nodes for this window: the panels list them all', w / 2, h / 2, '#eef3ff', 14); return []; }
    this.outside();
    this.middle(now);
    for (const [name, c] of this.nodes) this.node(name, c, now);
    const list = this.drawLanes(now);
    for (const [id, d] of this.dots) if (!d.fly) this.dot(id, d, now); // the ones on their way go over the others
    for (const d of this.dots.values()) if (d.fly) this.dot(d.p.id, d, now, true);
    return list;
  }

  middle(now) {
    const n = this.mid.slots.filter(Boolean).length;
    if (!n) return;
    const { g, mid: m } = this, left = m.x - m.w / 2, top = m.y - m.h / 2;
    g.fillStyle = 'rgba(255,125,125,.13)'; g.strokeStyle = 'rgba(255,125,125,.8)'; g.lineWidth = 1.3;
    g.setLineDash([4, 5]); g.lineDashOffset = this.still ? 0 : -now / 90;
    g.beginPath(); g.roundRect(left, top, m.w, m.h, 8); g.fill(); g.stroke(); g.setLineDash([]);
    this.text(`${n} waiting for a node`, left + 2, top - 11, '#ffc2c2', 13, m.w);
  }

  // node draws the box of a node, with its name above. Its pods are drawn over it.
  node(name, c, now) {
    if (c.x === undefined) return;
    const { g } = this, slow = this.still ? 1 : 0.07;
    for (const k of ['x', 'y', 'w', 'h']) c[k] += (c['t' + k] - c[k]) * slow;
    let size = 1, alpha = 1;
    if (c.born && now - c.born < GROW) size = ease((now - c.born) / GROW);
    if (c.dying) {
      const t = (now - c.dying) / GROW;
      if (t >= 1) { this.nodes.delete(name); return; }
      size = 1 - 0.7 * t; alpha = 1 - t;
    }
    const [color, word] = PHASE[c.d.phase] || PHASE.idle, w = c.w * size, h = c.h * size, left = c.x - w / 2, top = c.y - h / 2, busy = c.d.phase === 'draining';
    const path = (more) => { g.beginPath(); g.roundRect(left - more, top - more, w + 2 * more, h + 2 * more, 9 + more); };
    g.globalAlpha = alpha; g.fillStyle = color + '1c'; path(0); g.fill();
    g.strokeStyle = color; g.lineWidth = c === this.over ? 3 : 1.8;
    if (busy || c.d.phase === 'joining') { g.setLineDash([7, 6]); g.lineDashOffset = this.still ? 0 : now / (busy ? -40 : 40); }
    g.globalAlpha = alpha * (c.d.phase === 'drained' || c.d.phase === 'replacing' ? 0.55 : 1);
    path(0); g.stroke(); g.setLineDash([]);
    if (busy || c.fresh) { // draining nodes and new ones stand out
      const beat = this.still ? 0.5 : 0.5 + 0.5 * Math.sin(now / 420);
      g.globalAlpha = alpha * (busy ? 0.2 + 0.4 * beat : 0.35);
      g.lineWidth = 1; path(3 + (busy ? 3 * beat : 0)); g.stroke();
    }
    g.globalAlpha = alpha;
    const count = (st) => c.slots.filter((o) => o && (o.gone ? st === 'leaving' : o.p.state === st)).length, going = count('leaving'), coming = count('starting'), bad = count('failing');
    const tag = [c.d.surge ? 'surge node' : c.fresh && 'new', word, bad && `${bad} failing`, going && `${going} leaving`, coming && `${coming} starting`].filter(Boolean).join(' · ');
    g.font = '600 13px system-ui, sans-serif';
    const tw = tag ? g.measureText(tag).width + 10 : 0;
    let text = name;
    for (let n = name.length; n > 6 && g.measureText(text).width + tw > c.w; n--) text = tail(name, n - 1);
    const nw = g.measureText(text).width;
    this.text(text, left + 2, top - 11, '#eef3ff', 13, c.w);
    if (tw) this.text(tag, left + 12 + nw, top - 11, color, 13, tw);
    if (!c.slots.some(Boolean) && size === 1) this.label('empty', c.x, c.y, color + 'aa', 12 * c.k);
    g.globalAlpha = 1;
  }

  label(text, x, y, color, size) {
    const { g } = this;
    g.font = `600 ${size}px system-ui, sans-serif`; g.textAlign = 'center'; g.textBaseline = 'middle'; g.fillStyle = color;
    g.fillText(text, x, y);
  }

  // dot draws a pod: its name on a plate, with its state as a color.
  dot(id, d, now, flying) {
    const { g } = this;
    if (d.gone && now - d.gone > LEFT) { this.free(d); this.dots.delete(id); return; }
    const [hx, hy, w, h] = this.at(d), state = d.gone ? 'leaving' : d.p.state, color = POD[state] || POD.ready, k = d.home.k;
    let x = hx, y = hy, alpha = 1;
    if (d.gone) alpha *= 1 - (now - d.gone) / LEFT;
    else if (d.born && now - d.born < FADE) alpha *= (now - d.born) / FADE;
    if (d.fly) {
      const t = this.still ? 1 : (now - d.fly.at) / FLY;
      if (t >= 1) d.fly = null;
      else {
        const f = d.fly, cx = (f.x + hx) / 2 - (hy - f.y) * f.bend, cy = (f.y + hy) / 2 + (hx - f.x) * f.bend;
        const on = (v) => { const e = ease(clamp(v, 0, 1)), i = 1 - e; return [i * i * f.x + 2 * i * e * cx + e * e * hx, i * i * f.y + 2 * i * e * cy + e * e * hy]; };
        [x, y] = on(t);
        alpha *= clamp((t - 0.12) / 0.2, 0, 1); // not over the one that leaves
        if (!alpha) { Object.assign(d, { x, y, w, h }); return; }
        g.strokeStyle = color; g.lineCap = 'round';
        for (let i = 1; i <= 9 && t > 0; i++) { // its tail
          const a = on(t - i * 0.02), b = on(t - (i - 1) * 0.02);
          g.globalAlpha = 0.4 * alpha * (1 - i / 10); g.lineWidth = h * (0.8 - i * 0.06);
          g.beginPath(); g.moveTo(...a); g.lineTo(...b); g.stroke();
        }
        g.lineCap = 'butt';
      }
    }
    Object.assign(d, { x, y, w, h });
    const left = x - w / 2, over = d === this.over, front = this.front && this.front.has(id), size = 12 * k;
    // On a node being drained, the ready pods still have to go: an orange edge.
    const due = state === 'ready' && d.home.d && d.home.d.phase === 'draining', pulse = this.still || state === 'ready' || state === 'failing' ? 1 : 0.65 + 0.35 * Math.sin(now / 320);
    g.globalAlpha = alpha; g.fillStyle = { starting: '#40360f', leaving: '#47280c', pending: '#4a1a22', failing: '#5c1220' }[state] || (front ? '#2c2354' : flying ? '#2a3052' : '#141b38'); // purple: it lets traffic in
    g.strokeStyle = over ? '#fff' : state !== 'ready' ? color : due ? '#b8752f' : front ? VIA : '#46558a'; g.lineWidth = over || flying ? 2 : state === 'ready' ? 1 : 1.6;
    if (state === 'leaving') g.setLineDash([5, 4]);
    g.beginPath(); g.roundRect(left, y - h / 2, w, h, 5 * k); g.fill(); g.stroke(); g.setLineDash([]);
    g.globalAlpha = alpha * pulse; g.fillStyle = state === 'ready' ? LANE.ready : color; g.beginPath(); g.arc(left + 9 * k, y, 3.2 * k, 0, TAU); g.fill();
    g.globalAlpha = alpha;
    if (size * this.space.z > 4) {
      const all = w - 21 * k, key = [d.p.name, state, d.p.reason, Math.round(all), k.toFixed(2)].join('|');
      g.font = `600 ${size}px system-ui, sans-serif`; g.textAlign = 'left'; g.textBaseline = 'middle';
      if (d.key !== key) { // measured once, not on every frame
        const { name, workload } = d.p, wide = (t) => g.measureText(t).width;
        const what = !workload || !name.startsWith(workload + '-') || /^\d+$/.test(name.slice(workload.length + 1)) ? name : workload; // db-0 keeps its number
        const word = state === 'leaving' || state === 'starting' ? state : state === 'failing' ? (d.p.reason === 'CrashLoopBackOff' ? 'crash loop' : 'failing') : '', ww = word && wide(word) + 8 * k;
        d.word = ww && (wide(what) + ww <= all || (state === 'failing' && ww < all * 0.6)) ? word : ''; // the color says it too: the name goes first
        d.key = key; d.text = what;
        const room = all - (d.word ? ww : 0);
        for (let n = what.length; n > 4 && wide(d.text) > room; n--) d.text = short(what, n - 1);
        const end = what === name ? '' : ' ' + name.slice(name.lastIndexOf('-') + 1);
        d.end = d.text === what && end && wide(what + end) <= room ? end : ''; d.endAt = wide(d.text);
      }
      g.fillStyle = state === 'ready' ? '#eaf0ff' : '#fff'; g.fillText(d.text, left + 17 * k, y + 0.5);
      if (d.end) { g.fillStyle = '#8391bb'; g.fillText(d.end, left + 17 * k + d.endAt, y + 0.5); }
      if (d.word) { g.textAlign = 'right'; g.fillStyle = color; g.fillText(d.word, left + w - 6 * k, y + 0.5); }
    }
    g.globalAlpha = 1;
  }

  // hit is the pod or node under a point.
  hit(x, y) {
    if (y < 0 && y > -HEAD && x > 0 && x < this.headW) return { head: this.name };
    if (this.crowded) return null; // nothing else is drawn
    for (const o of [...this.doors, ...(this.pills || [])]) if (Math.abs(o.x - x) <= o.w / 2 && Math.abs(o.y - y) <= o.h / 2) return o;
    const on = (o) => o.x !== undefined && Math.abs(o.x - x) <= o.w / 2 && Math.abs(o.y - y) <= o.h / 2;
    for (const d of this.dots.values()) if (on(d)) return d;
    for (const c of this.nodes.values()) if (!c.dying && on(c)) return c;
    return null;
  }
}

// tiles divides w by h among n clusters so that each is drawn as large as possible.
export function tiles(n, w, h, need = TILE_H) {
  let best = null;
  for (let cols = 1; cols <= n; cols++) {
    const rows = Math.ceil(n / cols), k = Math.min(1, w / cols / TILE_W, h / rows / need);
    if (!best || k > best.k) best = { k, cols, rows };
  }
  return { ...best, w: w / best.cols / best.k, h: h / best.rows / best.k };
}

// tall is the height a cluster would like, for readable names. In steps, or it would change all the time.
function tall(d) {
  const on = {};
  for (const p of (d && d.pods) || []) if (p.node) on[p.node] = (on[p.node] || 0) + 1;
  const want = ((d && d.nodeList) || []).reduce((t, n) => t + Math.max(1, Math.ceil((on[n.name] || 0) / 2)) * PITCH + 12 + LABEL + 14, 150);
  return clamp(Math.ceil(want / 120) * 120, TILE_H, 1080);
}

// Space is the canvas with all the clusters in it, and the view on them.
class Space {
  constructor(canvas) {
    this.c = canvas; this.g = canvas.getContext('2d');
    this.skies = new Map(); this.w = 0; this.h = 0; this.side = 0; this.base = 1;
    this.still = matchMedia('(prefers-reduced-motion: reduce)').matches;
    // A point p of the drawing is on screen at p * z + v. tz and tv are where the view is heading.
    this.z = this.tz = 1; this.vx = this.vy = this.tvx = this.tvy = 0; this.pinned = false;
    this.stars = Array.from({ length: 190 }, (_, i) => { const f = (k) => { const v = Math.sin((i + 1) * k) * 43758.5453; return v - Math.floor(v); }; return [f(12.9898), f(78.233), 0.3 + f(37.719) * 0.9, f(4.581) * TAU]; });
    this.frame = requestAnimationFrame((t) => this.draw(t));
    this.watch = new ResizeObserver(() => this.size());
    this.watch.observe(canvas);
  }
  stop() { cancelAnimationFrame(this.frame); this.watch.disconnect(); }

  size() {
    const w = this.c.clientWidth, h = this.c.clientHeight, k = devicePixelRatio || 1;
    if (!w || !h || (w === this.w && h === this.h && k === this.k)) return;
    Object.assign(this, { w, h, k });
    this.c.width = Math.round(w * k); this.c.height = Math.round(h * k);
    this.onSize(w);
    this.arrange(true);
  }

  // show sets which clusters there are; update gives one its news.
  show(names) {
    if (names.length === this.skies.size && names.every((n) => this.skies.has(n))) return;
    this.skies = new Map(names.map((n) => [n, this.skies.get(n) || new Sky(this, n)]));
    this.arrange();
  }
  update(name, d, say, failed) {
    const sky = this.skies.get(name);
    if (!sky) return;
    sky.say = say;
    sky.known = sky.known || !!d || failed;
    if (!d || d.status !== 'ok') { if (this.restore) this.arrange(); return; }
    const before = sky.need, first = !sky.ready;
    sky.need = Math.max(before || 0, tall(d)); // never less: boxes would jump
    this.steady(() => sky.update(d));
    if (sky.need !== before || this.restore) this.arrange(first);
  }

  // steady keeps the node nearest to the middle of a pinned view in its place when the others make room.
  steady(change) {
    const mx = (this.w / 2 - this.tvx) / this.tz, my = (this.h / 2 - this.tvy) / this.tz;
    let near = null, best = Infinity;
    if (this.pinned) for (const s of this.skies.values()) for (const n of s.nodes.values()) {
      if (n.tx === undefined || n.dying) continue;
      const l = Math.hypot(s.tox + n.tx - mx, s.toy + n.ty - my);
      if (l < best) { best = l; near = { s, n, x: s.tox + n.tx, y: s.toy + n.ty }; }
    }
    change();
    if (near) { this.tvx += (near.x - near.s.tox - near.n.tx) * this.tz; this.tvy += (near.y - near.s.toy - near.n.ty) * this.tz; }
  }

  arrange(jump) {
    const n = this.skies.size;
    if (!this.w || !n) return;
    const t = tiles(n, this.w - this.side, this.h, Math.max(TILE_H, ...[...this.skies.values()].map((s) => s.need || 0)));
    this.steady(() => [...this.skies.values()].forEach((s, i) => {
      const fresh = jump || s.ox === undefined;
      s.tox = (i % t.cols) * t.w; s.toy = Math.floor(i / t.cols) * t.h + HEAD;
      s.w = t.w; s.h = t.h - HEAD;
      if (fresh) { s.ox = s.tox; s.oy = s.toy; }
      s.place(fresh);
    }));
    this.base = t.k;
    if (!this.pinned) { this.tz = t.k; this.tvx = this.tvy = 0; }
    this.tz = clamp(this.tz, t.k * OUT_ZOOM, MAX_ZOOM);
    if (this.restore && [...this.skies.values()].every((s) => s.known)) { // their sizes decide what 100% is
      const v = this.restore;
      this.restore = null; this.pinned = jump = true; this.tz = clamp(v.z * t.k, t.k * OUT_ZOOM, MAX_ZOOM);
      this.tvx = this.w / 2 - (v.cx * this.w * this.tz) / t.k; this.tvy = this.h / 2 - (v.cy * this.h * this.tz) / t.k;
    }
    if (jump) { this.z = this.tz; this.vx = this.tvx; this.vy = this.tvy; }
  }

  view() { const z = this.tz / this.base; return { z, max: this.tz >= MAX_ZOOM, min: z <= OUT_ZOOM * 1.001, pinned: this.pinned, cx: (this.w / 2 - this.tvx) / z / this.w, cy: (this.h / 2 - this.tvy) / z / this.h }; }
  hold() { // never lose sight of it all
    const { w, h } = this, z = this.tz / this.base;
    const q = 0.7 * Math.min(1, z); // so much of it stays in sight
    this.tvx = clamp(this.tvx, w * (q - z), w * (1 - q)); this.tvy = clamp(this.tvy, h * (q - z), h * (1 - q));
    this.pinned = true; this.restore = null; this.onView();
  }
  zoom(f, x = (this.w - this.side) / 2, y = this.h / 2) {
    const z = clamp(this.tz * f, this.base * OUT_ZOOM, MAX_ZOOM);
    f = z / this.tz;
    this.tvx = x - (x - this.tvx) * f; this.tvy = y - (y - this.tvy) * f; this.tz = z;
    this.hold();
  }
  pan(dx, dy) {
    this.tvx += dx; this.tvy += dy;
    this.hold();
    this.vx = this.tvx; this.vy = this.tvy; this.z = this.tz;
  }
  // focus fills the view with one cluster.
  focus(name) {
    const s = this.skies.get(name), w = this.w - this.side;
    if (!s || !this.w || this.skies.size < 2) return;
    this.tz = clamp(Math.min(w / s.w, this.h / (s.h + HEAD)), this.base, MAX_ZOOM);
    this.tvx = w / 2 - (s.tox + s.w / 2) * this.tz; this.tvy = this.h / 2 - (s.toy - HEAD / 2 + s.h / 2) * this.tz;
    this.pinned = true; this.restore = null; this.onView();
  }
  pin() { this.pinned = true; this.restore = null; this.onView(); }
  reset() { this.tz = this.base; this.tvx = this.tvy = 0; this.pinned = false; this.restore = null; this.onView(); }
  keepFree(side) { if (side !== this.side) { this.side = side; this.arrange(); } }

  draw(now) {
    this.frame = requestAnimationFrame((t) => this.draw(t));
    const { g, w, h, k } = this;
    if (!w) return;
    g.setTransform(k, 0, 0, k, 0, 0);
    const sky = g.createRadialGradient(w / 2, h / 2, 10, w / 2, h / 2, Math.max(w, h) * 0.62);
    sky.addColorStop(0, '#141a3c'); sky.addColorStop(0.5, '#0e1329'); sky.addColorStop(1, '#090c1b');
    g.fillStyle = sky; g.fillRect(0, 0, w, h);
    for (const [x, y, s, t] of this.stars) {
      g.globalAlpha = this.still ? 0.45 : 0.3 + 0.25 * Math.sin(now / 1400 + t);
      g.fillStyle = '#fff'; g.beginPath(); g.arc(x * w, y * h, s, 0, TAU); g.fill();
    }
    g.globalAlpha = 1;
    const slow = this.still ? 1 : 0.16;
    this.z += (this.tz - this.z) * slow; this.vx += (this.tvx - this.vx) * slow; this.vy += (this.tvy - this.vy) * slow;
    const { z, vx, vy } = this, notes = [];
    let i = 0;
    for (const s of this.skies.values()) {
      if (s.ox === undefined) continue;
      s.ox += (s.tox - s.ox) * slow; s.oy += (s.toy - s.oy) * slow;
      g.setTransform(k * z, 0, 0, k * z, k * (vx + s.ox * z), k * (vy + s.oy * z));
      for (const n of s.paint(now, HUES[i++ % HUES.length])) notes.push({ ...n, x: (n.x + s.ox) * z + vx, y: (n.y + s.oy) * z + vy });
    }
    g.setTransform(k, 0, 0, k, 0, 0); // texts on lines keep their size and stay in sight
    this.drawNotes(notes.filter((n) => n.x > 0 && n.y > 0 && n.x < w - this.side && n.y < h));
  }

  // drawNotes writes texts on a dark plate: beside its line, and lower when it would cover another.
  drawNotes(notes) {
    const { g } = this, put = [];
    g.font = '600 13px system-ui, sans-serif'; g.textAlign = 'center'; g.textBaseline = 'middle';
    for (const n of notes) {
      const lines = [].concat(n.text), w = Math.max(...lines.map((l) => g.measureText(l).width)) + 16, h = lines.length * 17 + 6;
      const x = clamp(n.x + (n.nx || 0) * (w / 2 + 6), w / 2 + 4, this.w - this.side - w / 2 - 4);
      let y = clamp(n.y + (n.ny || 0) * (h / 2 + 6), h / 2 + 4, this.h - h / 2 - 4);
      for (let i = 0; i < 12; i++) {
        const p = put.find((o) => Math.abs(o.x - x) < (o.w + w) / 2 + 3 && Math.abs(o.y - y) < (o.h + h) / 2 + 3);
        if (!p) break;
        y = p.y + (p.h + h) / 2 + 4;
      }
      put.push({ x, y, w, h });
      g.fillStyle = 'rgba(8,11,26,.88)'; g.strokeStyle = n.color; g.lineWidth = 1;
      g.beginPath(); g.roundRect(x - w / 2, y - h / 2, w, h, 6); g.fill(); g.stroke();
      g.fillStyle = '#f1f5ff'; lines.forEach((l, i) => g.fillText(l, x, y - h / 2 + 12 + i * 17));
    }
  }

  // hit is what is under a point of the screen, and in which cluster.
  hit(x, y) {
    let got = [null, ''];
    for (const s of this.skies.values()) {
      if (s.ox === undefined) continue;
      const lx = (x - this.vx) / this.z - s.ox, ly = (y - this.vy) / this.z - s.oy;
      s.over = lx >= 0 && lx <= s.w && ly >= -HEAD && ly <= s.h ? s.hit(lx, ly) : null;
      if (s.over) got = [s.over, s.name];
    }
    return got;
  }
  leave() { for (const s of this.skies.values()) s.over = null; }
}

const KEY = [['#8b9bb8', 'Old version'], ['#ffab4a', 'Draining'], ['#4be39a', 'Upgraded'], ['#5cc8ff', 'Joining'], ['#ff6b6b', 'Not ready']];
const PODS = [[LANE.ready, 'Ready pod'], [POD.starting, 'Starting on its node'], [POD.pending, 'Waiting for a node'], [POD.leaving, 'Leaving its node'], [POD.failing, 'Failing or in a crash loop']];
const WAYS = [[LANE.starting, 'Moving'], [LANE.ready, 'Moved'], [LANE.pending, 'No node yet']];
const OUT = [[VIA, 'Through an ingress controller'], [LB, 'Load balancer'], [BROKEN, "Can't reach a pod"]];

// Steps is the progress in nodes: a block for each one that is upgraded, busy or still to go.
const ORDER = ['done', 'joining', 'away', 'draining', 'down', 'waiting'];
function Steps({ name, d, state, moves, percent, error, focus, go, unmet, mark }) {
  const title = focus ? html`<button class="up-name" title="Zoom to this cluster" onClick=${focus}>${name}</button>` : html`<b>${name}</b>`;
  if (!d || d.status !== 'ok') return html`<div class="up-steps" data-cluster=${name}><div class="up-row-top">${title}<span class="small muted">${error || (d && d.error) || 'Loading…'}</span></div></div>`;
  const kind = (n) => (n.surge ? '' : n.phase === 'done' ? 'done' : ['draining', 'drained', 'replacing'].includes(n.phase) ? 'draining' : n.phase === 'joining' || n.phase === 'down' ? n.phase : n.phase === 'waiting' || d.state === 'draining' ? 'waiting' : '');
  const all = ['done', 'joining', 'draining', 'down', 'waiting'].flatMap((k) => d.nodeList.filter((n) => kind(n) === k).map((n) => [k, n]));
  for (const name of d.away || []) all.push(['away', { name, phase: 'replacing' }]); // gone for now: only counted
  all.sort((a, b) => ORDER.indexOf(a[0]) - ORDER.indexOf(b[0]));
  const n = (k) => all.filter(([x]) => x === k).length;
  const rest = [[n('draining'), 'being upgraded'], [n('away'), 'being replaced'], [n('joining'), 'joining'], [n('down'), 'not ready'], [n('waiting'), 'to go'], [d.surge, d.surge === 1 ? 'surge node' : 'surge nodes']].filter(([v]) => v);
  return html`<div class="up-steps" data-cluster=${name}>
    <div class="up-row-top">${title}<span class="small">${state}</span><span class="spacer"></span><span class="small">${moves}</span><button type="button" class="btn small" data-mark=${name} title="Take this cluster out of the view. Nothing changes in the cluster, and it comes back when something new happens." onClick=${mark}>Mark completed</button></div>
    <div class="up-row-top"><b>${n('done')} of ${all.length} worker nodes upgraded</b><span class="small muted">${rest.map(([v, l]) => `${v} ${l}`).join(' · ') || (all.length ? 'none left' : '')}</span></div>${error || d.error ? html`<div class="small muted">Couldn't refresh just now: showing what was last known.</div>` : null}
    <div class="up-blocks" role="progressbar" aria-label="Worker nodes upgraded" aria-valuemin="0" aria-valuemax=${all.length} aria-valuenow=${n('done')}>${all.map(([k, x]) => html`<i key=${x.name} class=${k === 'draining' || k === 'away' ? 'busy' : ''} style=${`background:${k === 'waiting' ? 'var(--border)' : PHASE[x.phase][0]}`} title=${`${x.name}: ${k === 'waiting' ? 'still to go' : PHASE[x.phase][1]}`}></i>`)}</div>
    <div class="up-pods" title="Pod moves done"><i style=${`width:${percent}%`}></i></div>
    <div class="up-row-top small up-short">${d.unmet.length ? html`<span class="muted">Not at the desired state:</span>${d.unmet.slice(0, 4).map((w) => html`<button type="button" key=${w.kind + w.namespace + '/' + w.name} class=${`pill ${w.ready ? 'warn' : 'bad'}`} title=${`${w.kind.slice(0, -1)} in ${w.namespace}: ${w.ready} of ${w.desired} pods ready${w.old ? `, ${w.old} still to be replaced by its rollout` : ''}`} onClick=${() => go(name, w.kind, w.namespace, w.name)}>${w.name} ${w.ready}/${w.desired}</button>`)}${d.unmet.length > 4 ? html`<button type="button" class="pill" onClick=${unmet}>+${d.unmet.length - 4} more</button>` : null}`
      : html`<span class="muted">${d.unread.length ? `Can't read ${d.unread.join(', ')}` : `All ${d.workloads} workloads are at their desired state`}</span>`}</div>
  </div>`;
}

// said is what the access log adds to the tooltip of a controller, or of a service behind it.
function said(s, o) {
  const log = s && s.hits(o);
  if (!log) return [];
  if (o.door) return [`Last 5 minutes: ${share(log)}, ${log.errors} of ${log.requests} requests`, log.errors ? 'Click for the failing requests' : ''].filter(Boolean);
  if (!log.readable) return [log.problem || 'No access log lines k8s-buddy can read, so no error rate'];
  return [`Last 5 minutes: ${share(log.recent)}, ${log.recent.errors} of ${log.recent.requests} requests`, `Since ${new Date(log.since).toLocaleTimeString()}: ${log.total.errors} of ${log.total.requests}`, log.problem, 'Click for the failing requests'].filter(Boolean);
}

let view = { z: 1 }; // kept here, so that leaving the page or the Galaxy doesn't undo it

// Galaxy draws all the clusters of list, near each other. Zooming or dragging pins the view: it stays
// there while the upgrades go on, until it is unpinned. Each entry has name, d (the last answer),
// error, state and moves (texts), percent. events is what happened in all of them.
// Galaxy fills the window. Closing it goes back to the panels.
export function Galaxy({ list, go, requests, unmet, mark, events, close }) {
  const canvas = useRef(null), sky = useRef(null), drag = useRef(null);
  const [tip, setTip] = useState(null);
  const [see, setSee] = useState(view);
  const { log } = see; // what happened is only there when asked for
  const [wide, setWide] = useState(true);
  const keep = (v) => setSee((old) => { const next = { ...old, ...v }; view = next; return next; });
  useEffect(() => {
    const s = new Space(canvas.current), old = view;
    sky.current = s;
    if (old.pinned) s.restore = old;
    s.onSize = (w) => setWide(w >= 900);
    s.onView = () => keep(s.view());
    s.side = log && s.c.clientWidth >= 900 ? 320 : 0;
    s.show(list.map((c) => c.name));
    s.size();
    const wheel = (e) => {
      e.preventDefault();
      const b = s.c.getBoundingClientRect(), q = cssZoom();
      s.zoom(Math.exp(-clamp(e.deltaY * (e.deltaMode ? 16 : 1), -60, 60) * (e.ctrlKey ? 0.012 : 0.004)), (e.clientX - b.left) / q, (e.clientY - b.top) / q);
      setTip(null);
    };
    s.c.addEventListener('wheel', wheel, { passive: false });
    return () => { s.stop(); s.c.removeEventListener('wheel', wheel); };
  }, []);
  useEffect(() => { sky.current.keepFree(log && wide ? 320 : 0); }, [log, wide]);
  const names = list.map((c) => c.name).join(',');
  useEffect(() => { sky.current.show(list.map((c) => c.name)); }, [names]);
  const seen = useRef(new Map());
  useEffect(() => { // only what is new: each cluster answers in its own time
    for (const c of list) {
      const say = c.d && c.d.status === 'ok' ? `${c.state} · ${c.moves || `${c.percent}%`}` : c.error || (c.d && c.d.error) || 'Loading…';
      const s = sky.current.skies.get(c.name), old = seen.current.get(c.name);
      if (s) s.logs = new Map((c.errors || []).map((e) => [e.namespace + '/' + e.name, e]));
      if (old && old.s === s && old.d === c.d && old.say === say) continue;
      seen.current.set(c.name, { s, d: c.d, say });
      sky.current.update(c.name, c.d, say, !!c.error);
    }
  });
  useEffect(() => {
    const key = (e) => { // details opened on top close first
      const over = document.querySelector('#drawer');
      if (e.key === 'Escape' && !(over && !over.hidden) && !document.querySelector('.ask-modal, .ms-pop')) close();
    };
    window.addEventListener('keydown', key, true);
    return () => window.removeEventListener('keydown', key, true);
  }, []);
  const find = (e) => { const b = canvas.current.getBoundingClientRect(), q = cssZoom(), x = (e.clientX - b.left) / q, y = (e.clientY - b.top) / q; return [...sky.current.hit(x, y), x, y, b.width / q, b.height / q]; };
  const down = (e) => { if (e.button) return; drag.current = { x: e.clientX, y: e.clientY, far: false }; canvas.current.setPointerCapture(e.pointerId); };
  const up = () => { const m = drag.current; drag.current = null; if (m && m.far) { canvas.current.dataset.dragged = '1'; setTimeout(() => { if (canvas.current) delete canvas.current.dataset.dragged; }); } };
  const move = (e) => {
    const m = drag.current;
    if (m) {
      if (!m.far && Math.hypot(e.clientX - m.x, e.clientY - m.y) < 5) return;
      m.far = true; setTip(null);
      sky.current.pan((e.clientX - m.x) / cssZoom(), (e.clientY - m.y) / cssZoom());
      m.x = e.clientX; m.y = e.clientY;
      return;
    }
    const [o, cluster, x, y, w, h] = find(e);
    if (!o) { setTip(null); return; }
    const lines = o.head ? [o.head, list.length > 1 ? 'Click to zoom to this cluster' : ''].filter(Boolean) : o.t ? [o.t.name, `${DOOR[o.t.kind]} in ${o.t.namespace}${o.t.internal ? ' · internal' : ''}`, ...(o.t.dns || []).slice(0, 4), o.t.addresses.length ? `${/[a-z]/i.test(o.t.addresses[0]) && !o.t.addresses[0].includes(':') ? 'Address' : 'IP'} ${o.t.addresses.join(', ')}` : '', o.t.problem || (o.t.total ? `${o.t.ready} of ${o.t.total} pods ready` : ''), o.t.services.length ? `${o.t.services.length} services behind it, ${o.t.services.filter((s) => s.pods.length).length} with a ready pod` : ''].filter(Boolean)
      : o.door ? [o.s.urls[0] || o.s.name, ...o.s.urls.slice(1, 6), o.s.urls.length > 6 ? `and ${o.s.urls.length - 6} more` : '', `Service ${o.s.name} in ${o.s.namespace}`, o.s.missing ? 'This service doesn\'t exist' : !o.s.total ? 'It has no pods' : o.s.pods.length ? `${o.s.pods.length} of ${o.s.total} pods ready` : `None of its ${o.s.total} pods is ready: requests from outside fail`, o.s.ingresses.length ? `Ingress ${o.s.ingresses.join(', ')}` : ''].filter(Boolean)
      : o.p ? [o.p.name, o.p.namespace, `${{ ready: 'Ready', starting: 'Starting', pending: 'Waiting for a node', leaving: 'Leaving, being shut down', failing: o.p.reason }[o.gone ? 'leaving' : o.p.state]}${o.p.node ? ` on ${o.p.node}` : ''}`, o.p.restarts && !o.gone ? `Restarted ${o.p.restarts} time${o.p.restarts === 1 ? '' : 's'}` : ''].filter(Boolean)
      : [o.d.name, `Pool ${o.d.pool}${o.d.zone ? ` · zone ${o.d.zone}` : ''}`, `${o.d.kubelet}${o.d.image ? ` · ${o.d.image}` : ''}`, `${o.d.pods} pods${PHASE[o.d.phase][1] ? ` · ${PHASE[o.d.phase][1]}` : ''}${o.d.surge ? '' : o.fresh ? ' · joined during this upgrade' : ''}`, o.d.surge ? 'Surge node: an extra one that holds pods during the upgrade, normally removed at the end' : ''].filter(Boolean);
    if (o.t || o.door) lines.push(...said(sky.current.skies.get(cluster), o));
    if (list.length > 1 && !o.head) lines.push(`Cluster ${cluster}`);
    setTip({ x, y, right: x > w * 0.6, low: y > h * 0.55, lines });
  };
  const click = (e) => {
    if (canvas.current.dataset.dragged) return;
    const [o, cluster] = find(e);
    if (!o) return;
    if (o.head) { sky.current.focus(o.head); return; }
    const to = (kind, ns, name) => go(cluster, kind, ns, name);
    const log = (o.t || o.door) && sky.current.skies.get(cluster).hits(o);
    if (log && (o.t || log.errors)) { const at = (o.t ? o : o.door).t; requests(cluster, at.namespace, at.name, o.door ? o.s.namespace + '/' + o.s.name : ''); }
    else if (o.t) { if (o.t.kind !== 'gateway') to('services', o.t.namespace, o.t.name); }
    else if (o.door) to('services', o.s.namespace, o.s.name);
    else if (o.p) to('pods', o.p.namespace, o.p.name);
    else to('nodes', '', o.d.name);
  };
  const all = list.flatMap((c) => (c.d && c.d.pods) || []), count = (s) => all.filter((p) => p.state === s).length;
  const nodes = list.reduce((t, c) => t + ((c.d && c.d.nodeList) || []).length, 0), traffic = list.some((c) => c.d && (c.d.traffic || []).length);
  const btn = (id, text, title, on, act, off) => html`<button class=${`btn small ${on ? 'on' : ''}`} data-sky=${id} title=${title} aria-pressed=${on === undefined ? undefined : !!on} disabled=${!!off} onClick=${act}>${text}</button>`;
  return html`<section class="card up-panel full up-galaxy big" data-panel="galaxy">
    <div class="up-bar">
      <b>${list.length > 1 ? `${list.length} clusters upgrading` : 'Galaxy'}</b><span class="spacer"></span>
      ${btn('out', '−', 'Zoom out', undefined, () => sky.current.zoom(1 / 1.35), see.min)}
      <span class="small up-zoom">${Math.round(see.z * 100)}%</span>
      ${btn('in', '+', `Zoom in. Pinching or scrolling works too, and dragging moves the view.`, undefined, () => sky.current.zoom(1.35), see.max)}
      ${btn('pin', see.pinned ? 'Pinned' : 'Pin', see.pinned ? 'The view stays where you put it. Click to show everything again.' : 'Keep the view as it is while nodes come and go', !!see.pinned, () => (see.pinned ? sky.current.reset() : sky.current.pin()))}
      ${btn('log', 'What happened', log ? 'Hide what happened' : 'Show what happened', log, () => keep({ log: !log }))}
      ${btn('close', 'Close', 'Back to the panels (Esc)', undefined, close)}
    </div>
    <div class="up-steps-all">${list.map((c) => html`<${Steps} key=${c.name} ...${c} go=${go} unmet=${() => unmet(c.name)} mark=${() => mark(c.name)} focus=${list.length > 1 ? () => sky.current.focus(c.name) : null} />`)}</div>
    <div class="up-sky">
      <canvas ref=${canvas} role="img" class=${tip ? 'hit' : ''} aria-label=${`${nodes} nodes, ${count('ready')} pods ready, ${count('starting')} starting, ${count('pending')} waiting for a node, ${count('failing')} failing. The panels show the same as text.`}
        onPointerDown=${down} onPointerMove=${move} onPointerUp=${up} onPointerCancel=${up} onPointerLeave=${() => { sky.current.leave(); setTip(null); }} onClick=${click}></canvas>
      ${log ? html`<aside class="up-log" aria-label="What happened"><b>What happened</b><div>${events}</div></aside>` : null}
      ${tip ? html`<div class=${`up-tip ${tip.right ? 'left' : ''} ${tip.low ? 'up' : ''}`} style=${`left:${tip.x}px;top:${tip.y}px`}>${tip.lines.map((l, i) => html`<div key=${i}>${i ? l : html`<b>${l}</b>`}</div>`)}</div>` : null}
    </div>
    <div class="up-key small muted">${KEY.map(([c, l]) => html`<span key=${l}><i class="ring" style=${`border-color:${c}`}></i>${l}</span>`)}${WAYS.map(([c, l]) => html`<span key=${l}><i class="way" style=${`background:${c}`}></i>${l}</span>`)}<span class="spacer"></span>${PODS.map(([c, l]) => html`<span key=${l}><i style=${`background:${c}`}></i>${l}</span>`)}${traffic ? html`<span class="up-out" title="From addresses and pod readiness. Error rates come from the access logs of nginx ingress controllers. k8s-buddy sends no traffic.">From outside: ${OUT.map(([c, l]) => html`<span key=${l}><i style=${`background:${c}`}></i>${l}</span>`)}</span>` : null}</div>
  </section>`;
}
