/* ---------- WORKSPACE TASKS ---------- */
import { ic } from '../core/icons.js';
import { allTasks, visibleProjects } from '../core/store.js';
import { applyView, groupTasks, viewOf, viewToolbar } from '../shell/view-engine.js';
import { listHtml } from '../components/task-list.js';
import { boardHtml } from '../views/board.js';
import { tableHtml } from '../views/table.js';
import { t } from '../i18n/index.js';

export function pageTasks() {
  const key = 'tasks';
  const v = viewOf(key);
  const mode = ['list', 'board', 'table'].includes(v.mode) ? v.mode : 'list';
  const ts = applyView(allTasks(), v);
  const right = `<div class="seg">${[
    ['list', t('project.list'), 'list'],
    ['board', t('project.board'), 'square-kanban'],
    ['table', t('project.table'), 'table-2'],
  ]
    .map(
      ([k, n, i]) =>
        `<button class="${mode === k ? 'on' : ''}" data-a="setViewMode" data-key="${key}" data-v="${k}">${ic(i, 13)}<span class="hide-m">${n}</span></button>`,
    )
    .join('')}</div>`;
  let body;
  if (mode === 'board') body = boardHtml(ts, key, {});
  else if (mode === 'table') body = tableHtml(ts, key);
  else body = `<div class="list-wrap">${listHtml(groupTasks(ts, v.group), key, { cols: ['status', 'priority', 'due', 'project'] })}</div>`;
  return `<div class="page flush">
    <div class="ph"><div><p>${t('tasks.acrossProjects', { count: visibleProjects().length })}</p></div></div>
    ${viewToolbar(key, { right, cols: mode === 'table', group: mode !== 'board' })}
    ${body}
  </div>`;
}
