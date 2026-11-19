import { describe, expect, it } from 'vitest';
import { commandContext, MemoryWorkspaceClient } from '@moss/client';
import { snapshotFixture, taskFixture } from '@moss/test-fixtures';
import { sanitizeHtml } from '../src/core/utils.js';

describe('html sanitization', () => {
  it('removes executable markup and event handlers', () => {
    const cleaned = sanitizeHtml('<p onclick="alert(1)">Hello<img src=x onerror=alert(2)></p><script>alert(3)</script>');
    expect(cleaned).toBe('<p>Hello</p>alert(3)');
  });

  it('keeps safe rich text and http links only', () => {
    const cleaned = sanitizeHtml('<p><b>Bold</b><a href="https://example.com">safe</a><a href="javascript:alert(1)">bad</a></p>');
    expect(cleaned).toContain('<b>Bold</b>');
    expect(cleaned).toContain('<a href="https://example.com">safe</a>');
    expect(cleaned).not.toContain('javascript:');
  });
});

describe('subtask promotion', () => {
  it('escapes subtask notes before storing them as rich text', async () => {
    const snapshot = snapshotFixture();
    snapshot.tasks = [
      taskFixture({
        subtasks: [{ id: 'sub-1', title: 'Child task', done: false, note: '<img src=x onerror=alert(1)>' }],
      }),
    ];
    const client = new MemoryWorkspaceClient(snapshot);
    const result = await client.execute({
      ...commandContext('workspace-1'),
      type: 'subtask.promote',
      entityId: 'task-1',
      payload: { subtaskId: 'sub-1' },
    });

    expect(result.ok).toBe(true);
    if (!result.ok) return;
    const promoted = client.snapshot().tasks.find(task => task.id === result.affected.ids[0]);
    expect(promoted?.desc).toContain('&lt;img');
    expect(promoted?.desc).not.toContain('<img');
  });
});
