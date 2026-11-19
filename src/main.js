/* =====================================================================
   ENTRY: styles, then every module in dependency order (several register
   global listeners or add handlers to the action table when they load), then boot.
   ===================================================================== */
import './styles/index.css';
import './core/utils.js';
import './core/icons.js';
import './core/constants.js';
import './data/seed.js';
import './core/store.js';
import './ui/helpers.js';
import './core/theme.js';
import './ui/toast.js';
import './ui/select.js';
import './shell/render.js';
import './shell/layout.js';
import './shell/skeletons.js';
import './shell/view-engine.js';
import './components/task-list.js';
import './pages/home.js';
import './pages/tasks.js';
import './pages/favorites.js';
import './pages/projects.js';
import './pages/search.js';
import './pages/errors.js';
import './pages/project.js';
import './views/project-overview.js';
import './views/board.js';
import './views/table.js';
import './views/calendar.js';
import './views/timeline.js';
import './views/files.js';
import './overlays/drawer.js';
import './overlays/modals.js';
import './overlays/popovers.js';
import './overlays/context-menu.js';
import './overlays/palette.js';
import './pages/settings.js';
import './actions/actions.js';
import './actions/events.js';
import './shell/tooltip.js';
import './actions/keyboard.js';
import './actions/drag-drop.js';
import './features/subtasks.js';
import './features/archive.js';
import './actions/subtasks.js';
import './actions/archive.js';
import { D, S, initWorkspaceClient } from './core/store.js';
import { A } from './actions/actions.js';
import { ROUTE_NAMES, render, go } from './shell/render.js';
import { toast } from './ui/toast.js';
import { workspace } from './core/workspace-client.js';
import { setLocale, t } from './i18n/index.js';
import { refreshToday } from './core/utils.js';

document.documentElement.dataset.platform = window.mossDesktop?.platform ?? 'web';

let appBooted = false;
let pendingTaskId = null;
let pendingIntent = null;
let dayRolloverTimer = null;

function scheduleDayRollover() {
  clearTimeout(dayRolloverTimer);
  const now = new Date();
  const nextDay = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
  dayRolloverTimer = setTimeout(
    () => {
      if (appBooted && refreshToday()) render();
      scheduleDayRollover();
    },
    nextDay.getTime() - now.getTime() + 1000,
  );
}

function refreshOnResume() {
  if (appBooted && refreshToday()) render();
  scheduleDayRollover();
}

window.addEventListener('focus', refreshOnResume);
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') refreshOnResume();
});
scheduleDayRollover();

function openTaskFromDesktop(taskId) {
  if (!taskId) return;
  if (!appBooted) {
    pendingTaskId = taskId;
    return;
  }
  if (S.ui.route !== 'focus') go('focus');
  A.openTask({ dataset: { id: taskId } });
}

function runDesktopIntent(intent) {
  if (!intent) return;
  if (!appBooted) {
    pendingIntent = intent;
    return;
  }
  if (intent.type === 'navigate') {
    if (Object.hasOwn(ROUTE_NAMES, intent.route)) go(intent.route);
    return;
  }
  if (intent.type === 'new-task') {
    A.newTask(document.body);
    return;
  }
  if (intent.type === 'quick-search') A.openPalette();
}

window.mossDesktop?.onOpenTask?.(openTaskFromDesktop);
window.mossDesktop?.onNavigate?.(route => runDesktopIntent({ type: 'navigate', route }));
window.mossDesktop?.onNewTask?.(() => runDesktopIntent({ type: 'new-task' }));
window.mossDesktop?.onQuickSearch?.(() => runDesktopIntent({ type: 'quick-search' }));

async function boot() {
  try {
    await initWorkspaceClient();
    workspace.onSyncStatus(sync => {
      const previous = S.ui.sync;
      S.ui.sync = sync;
      if (S.ui.route === 'settings' && S.ui.params.sec === 'data') {
        S.data = workspace.snapshot();
        render();
      }
      if (previous?.state === 'syncing' && sync.state === 'synced' && S.ui.route !== 'settings') render();
    });
    workspace.onChangePending(() => {
      S.data = workspace.snapshot();
      if (S.ui.route !== 'settings') render();
    });
    setLocale(S.prefs.language);
    if (!document.getElementById('sr-live')) {
      const l = document.createElement('div');
      l.id = 'sr-live';
      l.className = 'sr';
      l.setAttribute('aria-live', 'polite');
      document.body.appendChild(l);
    }
    const h = (location.hash || '').slice(1);
    S.ui.route = h && Object.hasOwn(ROUTE_NAMES, h) ? h : S.prefs.home || 'home';
    render();
    appBooted = true;
    if (pendingTaskId) {
      const taskId = pendingTaskId;
      pendingTaskId = null;
      openTaskFromDesktop(taskId);
    }
    if (pendingIntent) {
      const intent = pendingIntent;
      pendingIntent = null;
      runDesktopIntent(intent);
    }
  } catch (error) {
    console.error('Failed to initialize the workspace', error);
    toast(error instanceof Error ? error.message : t('errors.failedBody'), { kind: 'err', ms: 10000 });
  }
}

void boot();

// Local diagnostics for development only; packaged builds must not expose workspace internals.
if (import.meta.env.DEV) {
  window.__moss = { S, D, A, go, render, workspace };
}
