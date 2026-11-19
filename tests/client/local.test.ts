import { describe, expect, it } from 'vitest';
import type { WorkspaceSnapshot } from '@moss/contracts';
import type { WorkspaceRepository } from '@moss/application';
import { commandContext, LocalWorkspaceClient } from '@moss/client';
import { snapshotFixture } from '@moss/test-fixtures';

function repository(snapshot: WorkspaceSnapshot): WorkspaceRepository {
  let current = structuredClone(snapshot);
  return {
    snapshot: () => structuredClone(current),
    replaceSnapshot: next => {
      current = structuredClone(next);
    },
    findCommandResult: () => null,
    findCommandReceipt: () => null,
    commit: context => {
      current = structuredClone(context.snapshot);
    },
    atomic: run => run(),
    atomicBatch: run => run(),
  };
}

describe('LocalWorkspaceClient', () => {
  it('rejects instead of throwing synchronously when command preparation fails', async () => {
    const client = new LocalWorkspaceClient({
      repository: repository(snapshotFixture()),
      prepareCommand: () => {
        throw new Error('prepare failed');
      },
    });

    await expect(
      client.execute({
        ...commandContext('workspace-1'),
        type: 'task.patch',
        entityId: 'task-1',
        payload: { patch: { title: 'Changed' } },
      }),
    ).rejects.toThrow('prepare failed');
  });

  it('rejects task detail queries for missing tasks', async () => {
    const client = new LocalWorkspaceClient({ repository: repository(snapshotFixture()) });

    await expect(client.query({ type: 'task.detail', taskId: 'missing' })).rejects.toThrow('Task missing was not found');
  });
});
