import { describe, expect, it, vi } from 'vitest';
import { snapshotFixture, taskFixture } from '@moss/test-fixtures';
import { priorityMeta, priorityWeight, projectStatusMeta, statusMeta } from '../src/core/constants.js';
import { S, labelColor } from '../src/core/store.js';
import { taskRow } from '../src/components/task-list.js';
import { fileInfo } from '../src/ui/helpers.js';
import { kcard } from '../src/views/board.js';
import { filesHtml } from '../src/views/files.js';
import { tableHtml } from '../src/views/table.js';
import { timelineHtml } from '../src/views/timeline.js';
import { viewOf } from '../src/shell/view-engine.js';
import { pageTasks } from '../src/pages/tasks.js';

vi.mock('../src/shell/render.js', () => ({ fxc: () => '' }));

describe('render fallbacks for stale workspace references', () => {
  it('falls back to safe metadata for unknown enum and file values', () => {
    expect(statusMeta('removed-status')).toBe(statusMeta('todo'));
    expect(priorityMeta('removed-priority')).toBe(priorityMeta('none'));
    expect(priorityMeta('toString')).toBe(priorityMeta('none'));
    expect(priorityWeight('toString')).toBe(priorityWeight('none'));
    expect(projectStatusMeta('removed-status')).toBe(projectStatusMeta('planning'));
    expect(labelColor({ color: 'removed-color' })).toBe(labelColor({ color: 'gray' }));
    expect(fileInfo('removed-type')).toBe(fileInfo('other'));
  });

  it('renders a task card whose project or priority no longer exists', () => {
    const task = taskFixture({ project: 'removed-project', priority: 'removed-priority' });
    const html = kcard(task, { showProj: true });

    expect(html).toContain(task.title);
    expect(html).toContain('data-tip=""');
    expect(html).toContain(priorityMeta('none').name);
  });

  it('renders timeline and file views without resolving missing references', () => {
    S.data = snapshotFixture();
    S.data.tasks = [taskFixture({ project: 'removed-project', deps: ['removed-dependency'] })];
    S.data.files = [
      {
        id: 'file-1',
        project: 'project-1',
        task: 'removed-task',
        name: 'unknown.bin',
        type: 'removed-type',
        size: '1 KB',
        at: Date.now(),
        by: 'member-1',
      },
    ];

    expect(() => timelineHtml(S.data.tasks, 'timeline-test', null)).not.toThrow();
    expect(filesHtml('project-1')).toContain('unknown.bin');
  });

  it('keeps saved views unchanged while rendering tables and the tasks page', () => {
    S.data = snapshotFixture();
    S.views = {};
    S.ui.route = 'tasks';
    S.ui.params = {};
    const hidden = [...viewOf('purity').hidden];

    tableHtml([], 'purity', { id: 'project-1' });
    pageTasks();

    expect(viewOf('purity').hidden).toEqual(hidden);
    expect(viewOf('purity')).not.toHaveProperty('_projHidden');
    expect(viewOf('tasks').mode).toBeUndefined();
  });

  it('renders the subtask disclosure as a real button', () => {
    S.ui.sel = new Set();
    S.ui.openTasks = {};
    const html = taskRow(taskFixture({ subtasks: [{ id: 'subtask-1', title: 'Child', done: false }] }), [], '18px 30px minmax(220px,1fr) 40px');

    expect(html).toContain('<button type="button" class="ibtn ibtn-xs" data-a="expandRow"');
  });
});
