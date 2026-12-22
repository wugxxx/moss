/* =====================================================================
   SHELL: render loop, router, sidebar, window bar, skeletons, filter engine
   ===================================================================== */
import { $, $$, refreshToday, sanitizeHtml } from '../core/utils.js';
import { D, S, proj } from '../core/store.js';
import { applyPrefs } from '../core/theme.js';
import { workspace } from '../core/workspace-client.js';
import { enhanceSelects, selectMenu } from '../ui/select.js';
import { renderShell } from './layout.js';
import { projectTabs } from '../pages/project.js';
import { tlAfter } from '../views/timeline.js';
import { renderLayer } from '../overlays/drawer.js';
import { placePop } from '../overlays/popovers.js';
import { t } from '../i18n/index.js';

export const ROUTE_NAMES = {
  get home() {
    return t('nav.home');
  },
  get focus() {
    return t('nav.focus');
  },
  get favorites() {
    return t('nav.favorites');
  },
  get completed() {
    return t('nav.completed');
  },
  get search() {
    return t('nav.search');
  },
  get projects() {
    return t('nav.projects');
  },
  get tasks() {
    return t('nav.tasks');
  },
  get calendar() {
    return t('nav.calendar');
  },
  get timeline() {
    return t('nav.timeline');
  },
  get settings() {
    return t('nav.settings');
  },
};
export const PINNABLE_NAV = ['favorites', 'completed', 'calendar', 'timeline'];
export const ROUTE_ICONS = {
  home: 'house',
  focus: 'target',
  favorites: 'star',
  completed: 'circle-check',
  search: 'search',
  projects: 'folder-kanban',
  tasks: 'list-checks',
  calendar: 'calendar',
  timeline: 'chart-gantt',
  settings: 'settings',
};

function sameParams(a, b) {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every(key => Object.hasOwn(b, key) && a[key] === b[key]);
}
export function go(route, params = {}, opt = {}) {
  const next = { ...params };
  if (route === 'project' && !next.tab) next.tab = 'board';
  const same = S.ui.route === route && sameParams(S.ui.params || {}, next);
  if (!same && !opt.back && !opt.forward) {
    S.ui.history.push({ route: S.ui.route, params: { ...S.ui.params } });
    S.ui.forward = [];
  }
  S.ui.route = route;
  S.ui.params = next;
  S.ui.mnav = false;
  S.ui.sel.clear();
  S.ui.pop = null;
  S.ui.composer = null;
  S.ui.editCell = null;
  if (!opt.keepDrawer && S.ui.drawer && innerWidth < 900) S.ui.drawer = null;
  // Pages render instantly; motion (not a fake wait) carries the transition.
  clearTimeout(go._t);
  S.ui.loading = false;
  if (!same) fxSet(opt.tab ? { tab: true, tabs: true } : { route: true, tabs: true });
  render();
  const c = $('.content');
  if (c && !same) c.scrollTop = 0;
}

/* One-shot motion flags: read by templates during the next render, then cleared, so full re-renders never replay them. */
export const reduceMotion = () => S.prefs.motion === 'reduce' || (S.prefs.motion !== 'full' && matchMedia('(prefers-reduced-motion: reduce)').matches);
export function fxSet(o) {
  S.ui.fx = Object.assign(S.ui.fx || {}, o);
}
export const fxc = (kind, id) => (S.ui.fx && S.ui.fx[kind] === id ? ' fx-' + kind : '');
/* Focus survives full re-renders: every control is addressable by its data-* identity. */
export const FKEYS = ['a', 'id', 'r', 'tab', 'pop', 'ctx', 'k', 'v', 'sec', 'i', 'field', 'sid', 'key', 'e', 'f', 'dragCard', 'taskRow'];
export function focusKey(el) {
  if (!el || el === document.body || !el.tagName) return null;
  if (el.id) return '#' + CSS.escape(el.id);
  const d = el.dataset || {};
  const parts = FKEYS.filter(k => d[k] !== null && d[k] !== undefined).map(
    k => `[data-${k.replace(/[A-Z]/g, m => '-' + m.toLowerCase())}="${CSS.escape(d[k])}"]`,
  );
  return parts.length ? el.tagName.toLowerCase() + parts.join('') : null;
}
export function tryFocus(key) {
  if (!key) return false;
  let el;
  try {
    el = document.querySelector(key);
  } catch {
    return false;
  }
  if (el && el.offsetParent !== null) {
    el.focus({ preventScroll: true });
    return document.activeElement === el;
  }
  return false;
}
export function pageTitle() {
  const u = S.ui;
  let title = ROUTE_NAMES[u.route] || t('nav.notFound');
  const project = u.route === 'project' ? proj(u.params.id) : null;
  if (project) title = `${(projectTabs().find(x => x[0] === u.params.tab) || [0, t('common.savedView')])[1]} · ${project.name}`;
  return `${title} · ${D().ws.name}`;
}
/* Anything clickable is keyboard-reachable: non-native [data-a] controls get a role and a tab stop. */
export function makeFocusable() {
  for (const el of document.querySelectorAll('[data-a]:not(button):not(a):not(input):not(label):not(select):not(textarea):not([tabindex])')) {
    if (el.matches('.scrim,.modal-wrap,.drawer-scrim,.side-scrim')) continue;
    el.tabIndex = 0;
    if (!el.hasAttribute('role')) el.setAttribute('role', el.dataset.a === 'go' ? 'link' : 'button');
  }
}
function nodePath(root, node) {
  if (!root.contains(node)) return null;
  const path = [];
  let current = node;
  while (current && current !== root) {
    const parent = current.parentNode;
    if (!parent) return null;
    path.unshift(Array.prototype.indexOf.call(parent.childNodes, current));
    current = parent;
  }
  return current === root ? path : null;
}
function nodeAtPath(root, path) {
  let node = root;
  for (const index of path) {
    node = node?.childNodes?.[index];
    if (!node) return null;
  }
  return node;
}
function captureRichTextSelection(editor) {
  const selection = window.getSelection?.();
  if (!selection?.rangeCount) return null;
  const range = selection.getRangeAt(0);
  const startPath = nodePath(editor, range.startContainer);
  const endPath = nodePath(editor, range.endContainer);
  return startPath && endPath ? { startPath, startOffset: range.startOffset, endPath, endOffset: range.endOffset } : null;
}
function restoreRichTextSelection(editor, saved) {
  if (!saved) return;
  const start = nodeAtPath(editor, saved.startPath);
  const end = nodeAtPath(editor, saved.endPath);
  if (!start || !end) return;
  const maxOffset = node => (node.nodeType === 3 ? node.nodeValue.length : node.childNodes.length);
  const range = document.createRange();
  range.setStart(start, Math.min(saved.startOffset, maxOffset(start)));
  range.setEnd(end, Math.min(saved.endOffset, maxOffset(end)));
  const selection = window.getSelection?.();
  selection?.removeAllRanges();
  selection?.addRange(range);
}
export function render() {
  refreshToday();
  applyPrefs();
  const prevOv = render._ov || {};
  const ov = { pop: !!S.ui.pop, modals: S.ui.modals.length, drawer: S.ui.drawer, pal: !!S.ui.palette, sub: !!S.ui.subOpen };
  // Entrances animate only on the render where the surface first appears.
  const fx = S.ui.fx || (S.ui.fx = {});
  if (ov.drawer && prevOv.drawer !== ov.drawer) fx.drawer = true;
  if (ov.modals > (prevOv.modals || 0)) fx.modal = ov.modals;
  const popSig = S.ui.pop ? [S.ui.pop.type, S.ui.pop.id, S.ui.pop.i, S.ui.pop.field, S.ui.pop.ctx, S.ui.pop.key].join('|') : '';
  if (popSig && popSig !== render._popSig) fx.pop = true;
  render._popSig = popSig;
  if (S.ui.sel.size && !render._selN) fx.bulk = true;
  render._selN = S.ui.sel.size;
  const a = document.activeElement;
  const fid = a && a.id;
  const activeEditor = a?.closest?.('[data-rte]');
  if (activeEditor) S.ui.descDrafts.set(activeEditor.dataset.rte, sanitizeHtml(activeEditor.innerHTML));
  const editorSelection = activeEditor ? captureRichTextSelection(activeEditor) : null;
  const editorId = activeEditor?.id;
  let s0 = null,
    s1 = null;
  const fkey = focusKey(a);
  try {
    s0 = a.selectionStart;
    s1 = a.selectionEnd;
  } catch {
    /* not supported here; safe to skip */
  }
  const keep = $$('[data-keep]').map(el => [el.dataset.keep, el.scrollTop, el.scrollLeft]);
  $('#app').innerHTML = renderShell();
  $('#layer').innerHTML = renderLayer();
  makeFocusable();
  keep.forEach(([k, top, left]) => {
    const el = document.querySelector(`[data-keep="${CSS.escape(k)}"]`);
    if (el) {
      el.scrollTop = top;
      el.scrollLeft = left;
    }
  });
  if (fid) {
    const el = document.getElementById(fid);
    if (el && el !== document.activeElement) {
      el.focus({ preventScroll: true });
      if (fid === editorId) restoreRichTextSelection(el, editorSelection);
      else {
        try {
          if (s0 !== null && s0 !== undefined) el.setSelectionRange(s0, s1);
        } catch {
          /* not supported here; safe to skip */
        }
      }
    }
  }
  // Return focus to whatever opened a surface that just closed; otherwise keep the control that had it.
  const lost = () => !document.activeElement || document.activeElement === document.body;
  if (prevOv.modals > ov.modals) {
    const k = S.ui.modalOpeners.splice(ov.modals).shift();
    if (lost()) tryFocus(k);
  }
  if (prevOv.pop && !ov.pop && lost()) tryFocus(S.ui.popOpener);
  if (prevOv.drawer && !ov.drawer && lost()) tryFocus(S.ui.drawerOpener);
  if (prevOv.pal && !ov.pal && lost()) tryFocus(S.ui.palOpener);
  if (prevOv.sub && !ov.sub && lost()) tryFocus('.drawer .subt [data-sid="' + (S.ui.lastSub || '') + '"]');
  if (lost() && fkey) tryFocus(fkey);
  render._ov = ov;
  const played = S.ui.fx;
  S.ui.fx = {};
  if (played.route && !reduceMotion()) countUp();
  const title = pageTitle();
  if (document.title !== title) {
    document.title = title;
    const live = document.getElementById('sr-live');
    if (live && !S.ui.loading) live.textContent = title.split(' · ').slice(0, -1).join(', ');
  }
  afterRender();
}
export function afterRender() {
  selectMenu.close();
  enhanceSelects();
  ensureSyncStatus();
  placePop();
  $$('textarea[data-autosize]').forEach(autosize);
  const pal = $('#pal-in');
  if (pal && document.activeElement !== pal && !S.ui.pop) pal.focus();
  if ((S.ui.route === 'project' && S.ui.params.tab === 'timeline') || S.ui.route === 'timeline') tlAfter();
}
function ensureSyncStatus() {
  if (S.ui.route !== 'settings' || S.ui.params.sec !== 'data' || S.ui.sync || S.ui.syncLoading) return;
  S.ui.syncLoading = true;
  const requestId = (S.ui.syncRequestId || 0) + 1;
  S.ui.syncRequestId = requestId;
  void workspace
    .syncStatus()
    .then(sync => {
      if (S.ui.syncRequestId === requestId) S.ui.sync = sync;
    })
    .catch(error => {
      if (S.ui.syncRequestId === requestId) {
        S.ui.sync = {
          state: 'error',
          pending: 0,
          configured: false,
          lastError: error instanceof Error ? error.message : String(error),
        };
      }
    })
    .finally(() => {
      S.ui.syncLoading = false;
      if (S.ui.route === 'settings' && S.ui.params.sec === 'data') render();
    });
}
/* Headline numbers count up once when a dashboard is entered. */
export function countUp() {
  for (const el of document.querySelectorAll('.fx-route .stat .v')) {
    const m = el.textContent.match(/^(\d+)(%?)$/);
    if (!m) continue;
    const to = +m[1],
      suf = m[2];
    if (to < 2) continue;
    const t0 = performance.now(),
      dur = 520;
    const step = now => {
      const k = Math.min(1, (now - t0) / dur);
      const e = 1 - Math.pow(1 - k, 3);
      if (!el.isConnected) return;
      el.textContent = Math.round(to * e) + suf;
      if (k < 1) requestAnimationFrame(step);
    };
    el.textContent = '0' + suf;
    requestAnimationFrame(step);
  }
}
export function autosize(el) {
  el.style.height = 'auto';
  el.style.height = el.scrollHeight + 'px';
}
