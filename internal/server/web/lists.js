// How each resource list is set up (columns, order, widths, sort, hidden statuses). Kept by the app
// per kind (/api/lists), because the web view's own storage doesn't survive a restart.
import { api } from '/static/common.js';

let views = null;
let saving = Promise.resolve();

export async function loadListViews() { views ||= await api('/api/lists').catch(() => null); }

export const listView = (kind) => views?.[kind] || {};

// setListView changes part of a list's setup; undefined puts that part back to its default.
// Only the change is sent, so another window's changes to the same list are kept. Saves go out one
// after the other, so an older one can't land last. Resolves when stored.
export function setListView(kind, patch) {
  views ||= {};
  views[kind] = JSON.parse(JSON.stringify({ ...listView(kind), ...patch }));
  const body = JSON.stringify({ kind, patch }, (_, v) => (v === undefined ? null : v));
  const sent = saving.then(() => api('/api/lists', { method: 'PUT', body }));
  saving = sent.catch(() => {});
  return sent.catch(() => window.buddyToast?.("Couldn't save this list's layout"));
}

// columnOrder puts ids in the saved order. A column the saved order doesn't know goes after the one
// it follows by default; saved ids that aren't here now (CPU while there is no usage) keep their place.
export function columnOrder(saved, ids) {
  const out = [...(saved || [])];
  ids.forEach((id, i) => { if (!out.includes(id)) out.splice(i ? out.indexOf(ids[i - 1]) + 1 : 0, 0, id); });
  return out;
}

// moveColumn puts id where target is: before it when moving left, after it when moving right.
export function moveColumn(order, id, target) {
  const to = order.indexOf(target);
  const out = order.filter((x) => x !== id);
  out.splice(to, 0, id);
  return out;
}
