import { focusCounts } from '../core/focus-stats.js';
import { priorityWeight } from '../core/constants.js';
import { parse } from '../core/utils.js';

const priorityOf = task => priorityWeight(task.priority);

function compareToday(a, b) {
  return priorityOf(b) - priorityOf(a) || (a.order ?? 0) - (b.order ?? 0) || a.title.localeCompare(b.title);
}

const dueTime = task => (task.due ? (parse(task.due)?.getTime() ?? 0) : Number.MAX_SAFE_INTEGER);

function compareOverdue(a, b) {
  return dueTime(a) - dueTime(b) || compareToday(a, b);
}

export function activeWorkspaceTasks(snapshot) {
  const archivedProjects = new Set(snapshot.projects.filter(project => project.archived).map(project => project.id));
  return snapshot.tasks.filter(task => !task.archived && !archivedProjects.has(task.project));
}

export function collectTrayTasks(snapshot, today) {
  const counts = focusCounts(activeWorkspaceTasks(snapshot), today);
  return {
    overdue: [...counts.overdue].sort(compareOverdue),
    today: [...counts.todayOpen].sort(compareToday),
  };
}
