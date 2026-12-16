// Tag editor: your own labels per cluster, stored only in k8s-buddy's settings (never in the
// kubeconfig). Opened from the Tags filter, the Overview cards and Settings.
import { api } from '/static/common.js';
import { html, mount, unmount, useState, useRef, useLayoutEffect } from '/static/ui.js';

const clean = (t) => t.toLowerCase().trim().replace(/[^a-z0-9._:-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40);
const parse = (s) => [...new Set(s.split(/[,\s]+/).map(clean).filter(Boolean))];

// openTagEditor shows every cluster with a tag field. `focus` scrolls to and focuses one cluster.
export async function openTagEditor({ clusters, focus } = {}) {
  const settings = await api('/api/settings');
  const current = settings.clusterTags || {};
  const names = clusters.map((c) => c.name).sort();
  const old = document.querySelector('.tag-modal');
  if (old) { unmount(old); old.remove(); }
  const m = document.createElement('div');
  m.className = 'tag-modal';
  document.body.appendChild(m);
  const close = () => { unmount(m); m.remove(); document.removeEventListener('keydown', onKey); };
  const onKey = (e) => { if (e.key === 'Escape') close(); };
  document.addEventListener('keydown', onKey);
  mount(m, html`<${TagEditor} names=${names} current=${current} focus=${focus} close=${close} />`);
}

function TagEditor({ names, current, focus, close }) {
  const [draft, setDraft] = useState(() => Object.fromEntries(names.map((n) => [n, [...(current[n] || [])]])));
  const [q, setQ] = useState('');
  const [typed, setTyped] = useState({}); // text still in each cluster's field
  const [refocus, setRefocus] = useState(focus ? { name: focus } : null);
  const box = useRef(null), find = useRef(null);
  // After adding or removing a tag, the cursor goes back to that cluster's field.
  useLayoutEffect(() => {
    if (!refocus) { if (!focus) find.current?.focus(); return; }
    const row = box.current.querySelector(`.tag-row[data-c="${CSS.escape(refocus.name)}"]`);
    if (refocus === refocusFirst.current) { row?.scrollIntoView({ block: 'center' }); }
    row?.querySelector('.tag-in2')?.focus();
  }, [refocus]);
  const refocusFirst = useRef(refocus);
  const allTags = [...new Set(Object.values(draft).flat())].sort();
  const add = (n, vals) => {
    setDraft((d) => ({ ...d, [n]: [...new Set([...d[n], ...vals])].sort() }));
    setTyped((t) => ({ ...t, [n]: '' }));
    setRefocus({ name: n });
  };
  const remove = (n, t, refocusIt) => { setDraft((d) => ({ ...d, [n]: d[n].filter((x) => x !== t) })); if (refocusIt) setRefocus({ name: n }); };
  const save = async () => {
    // Commit anything still typed in a field.
    const final = { ...draft };
    for (const [n, v] of Object.entries(typed)) if (v.trim()) final[n] = [...final[n], ...parse(v)];
    const latest = await api('/api/settings');
    const clusterTags = { ...(latest.clusterTags || {}) };
    for (const n of names) { if (final[n].length) clusterTags[n] = [...new Set(final[n])]; else delete clusterTags[n]; }
    await api('/api/settings', { method: 'PUT', body: JSON.stringify({ ...latest, clusterTags }) });
    close();
    document.dispatchEvent(new CustomEvent('buddy:tags'));
  };
  const ql = q.toLowerCase().trim();
  const shown = names.filter((n) => !ql || n.toLowerCase().includes(ql) || draft[n].some((t) => t.includes(ql)));
  return html`<div class="tag-scrim" data-x onClick=${close}></div>
    <div class="tag-box" role="dialog" aria-label="Cluster tags" ref=${box}>
      <div class="tag-head"><b>Cluster tags</b><span class="muted">Your own labels, kept only in k8s-buddy on this computer (never in your kubeconfig). Use them to filter every screen and to group clusters in Cost.</span><button class="btn sm" data-x aria-label="Close" onClick=${close}>✕</button></div>
      <input class="input tag-find" placeholder="Find a cluster…" spellcheck=${false} ref=${find} value=${q} onInput=${(e) => setQ(e.target.value)} />
      <div class="tag-rows">${shown.length ? shown.map((n) => html`
        <div class=${`tag-row ${n === focus ? 'focus' : ''}`} data-c=${n} key=${n}>
          <div class="tag-name" title=${n}>${n}</div>
          <div class="tag-edit">
            ${draft[n].map((t) => html`<span class="tag-chip" key=${t}>#${t}<button data-rm=${t} title="Remove" onClick=${() => remove(n, t)}>×</button></span>`)}
            <input class="tag-in2" placeholder=${draft[n].length ? '' : 'add tag…'} spellcheck=${false} autocomplete="off" value=${typed[n] || ''}
              onInput=${(e) => setTyped((t) => ({ ...t, [n]: e.target.value }))}
              onKeyDown=${(e) => {
                const v = e.target.value;
                if ((e.key === 'Enter' || e.key === ',') && v.trim()) { e.preventDefault(); add(n, parse(v)); }
                if (e.key === 'Backspace' && !v && draft[n].length) remove(n, draft[n][draft[n].length - 1], true);
              }}
              onBlur=${(e) => { if (e.target.value.trim()) add(n, parse(e.target.value)); }} />
            ${allTags.filter((t) => !draft[n].includes(t)).slice(0, 6).map((t) => html`<button class="tag-sug" data-add=${t} onClick=${() => add(n, [t])}>+${t}</button>`)}
          </div>
        </div>`) : html`<div class="muted" style="padding:10px">No clusters match.</div>`}</div>
      <div class="tag-foot"><span class="muted tag-hint">Type a tag and press Enter or comma. Click a suggestion to add it.</span><span class="spacer"></span><button class="btn sm" data-x onClick=${close}>Cancel</button><button class="btn sm primary" data-save onClick=${save}>Save tags</button></div>
    </div>`;
}
