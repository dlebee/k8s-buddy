// "Update now" in Settings and in the alert panel: starts the update and follows how far it is.
import { api, post } from '/static/common.js';
import { useState, useEffect, useRef } from '/static/ui.js';

// useUpdate keeps the update's status current. changed: anything that says to look again.
export function useUpdate(changed) {
  const [u, setU] = useState(null);
  const [error, setError] = useState('');
  const [gone, setGone] = useState(false); // it quit to restart: nothing answers here any more
  const load = useRef(null);
  useEffect(() => {
    let live = true, timer, seen = null, missed = 0;
    const later = (ms) => { clearTimeout(timer); timer = setTimeout(() => load.current(), ms); };
    load.current = async () => {
      let x;
      try { x = await api('/api/update'); } catch {
        // One lost answer isn't a restart; an update that was on its way and then silence is.
        if (live && seen?.install.state && ++missed > 2) setGone(true);
        else if (live && seen?.install.state) later(700);
        return;
      }
      if (!live) return;
      seen = x; missed = 0;
      setU(x);
      if (x.install.state) later(700);
      else if (x.checking) later(1500);
    };
    return () => { live = false; clearTimeout(timer); };
  }, []);
  useEffect(() => { load.current(); }, [changed]);
  const start = async () => {
    setError('');
    try { setU(await post('/api/update/install')); } catch (e) { setError(e.message.replace(/^\d+ /, '')); }
    load.current();
  };
  const check = async () => {
    setU((x) => ({ ...x, checking: true }));
    await post('/api/update/check').catch(() => {});
    setTimeout(() => load.current(), 1500);
  };
  return { u, start, check, busy: gone || !!u?.install.state, step: gone ? 'Restarting…' : u ? step(u.install) : '', failed: error || u?.install.error || '' };
}

const MB = (n) => Math.round(n / 1048576);
function step(i) {
  switch (i.state) {
    case 'downloading': return i.size ? `Downloading… ${Math.min(100, Math.floor(100 * (i.done || 0) / i.size))}% of ${MB(i.size)} MB` : 'Downloading…';
    case 'checking': return 'Checking the download…';
    case 'installing': return 'Installing…';
    case 'restarting': return 'Restarting…';
    default: return '';
  }
}

export const UPDATE_TIP = 'Downloads it from GitHub, checks it and installs it. k8s-buddy then restarts by itself.';
