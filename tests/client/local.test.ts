import { describe, expect, it } from 'vitest';
import type { WorkspaceSnapshot } from '@moss/contracts';
import type { WorkspaceRepository } from '@moss/application';
import { commandContext, LocalWorkspaceClient, ServiceWorkspaceClient, type WorkspaceServiceChangeEvent, type WorkspaceServiceTransport } from '@moss/client';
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

describe('ServiceWorkspaceClient', () => {
  it('ignores an initialize response that arrived after a newer change event', async () => {
    const older = snapshotFixture();
    older.tasks[0]!.title = 'Older snapshot';
    const newer = structuredClone(older);
    newer.tasks[0]!.title = 'Newer event snapshot';
    let listener: ((event: WorkspaceServiceChangeEvent) => void) | undefined;
    const transport: WorkspaceServiceTransport = {
      subscribe: next => {
        listener = next;
        return () => {
          listener = undefined;
        };
      },
      request: async (method, _params) => {
        if (method === 'initialize') {
          listener?.({ type: 'changed', state: { snapshot: newer, syncStatus: { state: 'local', pending: 1 }, sequence: 2 } });
          return { snapshot: older, syncStatus: { state: 'local', pending: 0 }, sequence: 1 };
        }
        throw new Error(`Unexpected method ${method}`);
      },
    };
    const client = new ServiceWorkspaceClient(transport);

    expect((await client.initialize()).tasks[0]?.title).toBe('Newer event snapshot');
    await expect(client.getSyncStatus()).rejects.toThrow('Unexpected method getSyncStatus');
    await client.close();
  });

  it('emits committed changes from the response when the transport has no event stream', async () => {
    const snapshot = snapshotFixture();
    const change = { revision: 2, affected: { type: 'task' as const, ids: ['task-1'] } };
    const transport: WorkspaceServiceTransport = {
      request: async (method, _params) => {
        if (method === 'initialize') return { snapshot, syncStatus: { state: 'local', pending: 0 }, sequence: 0 };
        if (method === 'execute') {
          return {
            snapshot,
            syncStatus: { state: 'local', pending: 1 },
            sequence: 1,
            result: { ok: true, commandId: 'command-1', affected: change.affected, revision: change.revision },
            change,
          };
        }
        throw new Error(`Unexpected method ${method}`);
      },
    };
    const client = new ServiceWorkspaceClient(transport);
    await client.initialize();
    const changes: unknown[] = [];
    client.subscribe(next => changes.push(next));

    const result = await client.execute({
      ...commandContext('local'),
      type: 'task.patch',
      entityId: 'task-1',
      payload: { patch: { title: 'Changed' } },
    });
    expect(result.ok).toBe(true);
    expect(changes).toEqual([change]);
    await client.close();
  });
});
