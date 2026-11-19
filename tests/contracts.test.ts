import { describe, expect, it } from 'vitest';
import { normalizeTaskRecurrence, normalizeWorkspaceSnapshot } from '@moss/contracts';
import { snapshotFixture, taskFixture } from '@moss/test-fixtures';

describe('contract normalization', () => {
  it('maps legacy recurrence labels to stable ids', () => {
    expect(normalizeTaskRecurrence('Daily')).toBe('daily');
    expect(normalizeTaskRecurrence('Weekly')).toBe('weekly');
    expect(normalizeTaskRecurrence('Every 2 weeks')).toBe('biweekly');
    expect(normalizeTaskRecurrence('Monthly')).toBe('monthly');
    expect(normalizeTaskRecurrence('Does not repeat')).toBeNull();
    expect(normalizeTaskRecurrence('weekly')).toBe('weekly');
  });

  it('normalizes stored snapshots before commands read recurrence values', () => {
    const snapshot = snapshotFixture();
    snapshot.tasks[0] = taskFixture({ recur: 'Weekly' as never });

    expect(normalizeWorkspaceSnapshot(snapshot).tasks[0]?.recur).toBe('weekly');
  });
});
