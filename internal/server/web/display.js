// Display size: how big the whole UI is drawn, saved in Settings. In the Mac app the web view zooms
// the page itself (crisp text, real reflow), so the page leaves it alone; in a browser the page
// scales itself with CSS zoom. ⌘− / ⌘= / ⌘0 (Ctrl elsewhere) step it.
import { api } from '/static/common.js';

// SIZES matches config.DisplaySizes on the server.
export const SIZES = [67, 75, 85, 100, 110, 125];
let current = 100;

export function applyDisplaySize(pct) {
  current = SIZES.includes(+pct) ? +pct : 100;
  if (!window.buddyNativeZoom) document.documentElement.style.zoom = current === 100 ? '' : String(current / 100);
  document.dispatchEvent(new CustomEvent('buddy:display', { detail: current }));
}

export async function loadDisplaySize() {
  try { applyDisplaySize((await api('/api/settings')).displaySize); } catch { /* keep 100% */ }
}

// stepDisplaySize goes one size bigger (1) or smaller (-1), or back to 100% (0), and saves it.
async function stepDisplaySize(dir, say) {
  const i = SIZES.indexOf(current);
  const next = dir === 0 ? 100 : SIZES[Math.min(SIZES.length - 1, Math.max(0, i + dir))];
  say(`Display size ${next}%`);
  if (next === current) return;
  applyDisplaySize(next);
  // Saves run one after another and each writes the size shown by then, so quick presses can't
  // leave an older size saved.
  saving = saving.then(async () => {
    try {
      const s = await api('/api/settings');
      if (s.displaySize !== current) await api('/api/settings', { method: 'PUT', body: JSON.stringify({ ...s, displaySize: current }) });
    } catch (e) { say(e.message.replace(/^\d+ /, '')); }
  });
}
let saving = Promise.resolve();

// displayKeys listens for the size shortcuts; say shows the new size (a toast).
export function displayKeys(say = () => {}) {
  const mac = /Mac/.test(navigator.platform);
  document.addEventListener('keydown', (e) => {
    if (!(mac ? e.metaKey : e.ctrlKey) || e.altKey) return;
    const dir = e.key === '-' || e.key === '_' ? -1 : e.key === '=' || e.key === '+' ? 1 : e.key === '0' ? 0 : null;
    if (dir === null) return;
    e.preventDefault(); // instead of the browser's own zoom
    stepDisplaySize(dir, say);
  });
}
