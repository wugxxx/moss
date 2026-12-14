import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import type { WorkspaceServiceChangeEvent, WorkspaceServiceTransport } from '@moss/client';
import { commandContext, ServiceWorkspaceClient } from '@moss/client';
import {
  createLoopbackWorkspaceTransport,
  createSqliteWorkspace,
  createWireWorkspaceServiceTransport,
  handleWorkspaceServiceWireRequest,
  listOutbox,
  openDatabase,
  SqliteWorkspaceService,
  startSqliteWorkspaceService,
} from '@moss/local-db';
import { MemorySyncTransport } from '@moss/sync-core';
import { snapshotFixture } from '@moss/test-fixtures';

const directories: string[] = [];

function databasePath(): string {
  const directory = mkdtempSync(join(tmpdir(), 'moss-service-'));
  directories.push(directory);
  return join(directory, 'workspace.sqlite');
}

afterEach(() => {
  for (const directory of directories.splice(0)) rmSync(directory, { recursive: true, force: true });
});

function createService(syncTransport?: MemorySyncTransport) {
  const db = openDatabase({ path: databasePath() });
  const workspace = createSqliteWorkspace(db, {
    initialSnapshot: snapshotFixture(),
    ...(syncTransport ? { syncRunner: { transport: syncTransport } } : {}),
  });
  return { db, workspace, service: new SqliteWorkspaceService(workspace) };
}

describe('SqliteWorkspaceService', () => {
  it('starts from an unprepared SQLite port and owns migrations', async () => {
    const db = openDatabase({ path: databasePath(), migrate: false, wal: false });
    const service = startSqliteWorkspaceService(db, { initialSnapshot: snapshotFixture() });
    const client = new ServiceWorkspaceClient(createLoopbackWorkspaceTransport(service));

    await client.initialize();
    expect(client.snapshot().tasks[0]?.title).toBe('Test task');
    expect(db.prepare('SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1').get()).toMatchObject({ version: 3 });

    await client.close();
  });

  it('runs commands through an async transport and recovers current state on reconnect', async () => {
    const { service } = createService();
    const first = new ServiceWorkspaceClient(createLoopbackWorkspaceTransport(service));
    const changes: number[] = [];
    first.subscribe(change => changes.push(change.revision));

    await first.initialize();
    const result = await first.execute({
      ...commandContext('local'),
      type: 'task.patch',
      entityId: 'task-1',
      payload: { patch: { title: 'Async service title' } },
    });

    expect(result.ok).toBe(true);
    expect(first.snapshot().tasks[0]?.title).toBe('Async service title');
    expect(await first.getSyncStatus()).toMatchObject({ state: 'local', pending: 1 });
    expect(changes).toHaveLength(1);

    const reconnected = new ServiceWorkspaceClient(createLoopbackWorkspaceTransport(service));
    await reconnected.initialize();
    expect(reconnected.snapshot().tasks[0]?.title).toBe('Async service title');
    expect((await reconnected.query({ type: 'tasks.list', options: {} })) as unknown[]).toHaveLength(1);

    await reconnected.close();
    await first.close();
  });

  it('exposes a JSON-safe request path and rolls back failed batches', async () => {
    const { service, workspace } = createService();
    const subscribers = new Set<(event: WorkspaceServiceChangeEvent) => void>();
    const unsubscribeService = service.subscribe(event => {
      const wireEvent = JSON.parse(JSON.stringify(event)) as WorkspaceServiceChangeEvent;
      for (const subscriber of subscribers) subscriber(wireEvent);
    });
    const transport: WorkspaceServiceTransport = createWireWorkspaceServiceTransport(
      async (method, params) => {
        await Promise.resolve();
        return handleWorkspaceServiceWireRequest(service, JSON.parse(JSON.stringify({ method, params })));
      },
      listener => {
        subscribers.add(listener);
        return () => subscribers.delete(listener);
      },
    );
    const client = new ServiceWorkspaceClient(transport);
    await client.initialize();

    const [first, second] = await Promise.all([
      client.execute({
        ...commandContext('local'),
        type: 'task.patch',
        entityId: 'task-1',
        payload: { patch: { title: 'First queued title' } },
      }),
      client.execute({
        ...commandContext('local'),
        type: 'task.patch',
        entityId: 'task-1',
        payload: { patch: { title: 'Second queued title' } },
      }),
    ]);
    expect(first.ok).toBe(true);
    expect(second.ok).toBe(true);
    expect(client.snapshot().tasks[0]?.title).toBe('Second queued title');
    expect(listOutbox(workspace.db, workspace.repository.workspaceId)).toHaveLength(2);

    const context = commandContext('local');
    const results = await client.executeBatch([
      { ...context, clientCommandId: crypto.randomUUID(), type: 'task.patch', entityId: 'task-1', payload: { patch: { title: 'Rolled back' } } },
      {
        ...context,
        clientCommandId: crypto.randomUUID(),
        type: 'task.patch',
        entityId: 'missing-task',
        payload: { patch: { title: 'Missing' } },
      },
    ]);
    expect(results.at(-1)?.ok).toBe(false);
    expect(client.snapshot().tasks[0]?.title).toBe('Second queued title');
    expect(listOutbox(workspace.db, workspace.repository.workspaceId)).toHaveLength(2);

    const invalid = await handleWorkspaceServiceWireRequest(service, { method: 'raw.sql', params: { sql: 'SELECT 1' } });
    expect(invalid).toMatchObject({ ok: false, error: { code: 'INVALID_REQUEST' } });
    const invalidCommand = await handleWorkspaceServiceWireRequest(service, {
      method: 'execute',
      params: { type: 'task.patch', payload: {} },
    });
    expect(invalidCommand).toMatchObject({ ok: false, error: { code: 'INVALID_REQUEST' } });

    unsubscribeService();
    await client.close();
  });

  it('publishes sync state changes through the same service transport', async () => {
    const syncTransport = new MemorySyncTransport();
    const { service } = createService(syncTransport);
    const client = new ServiceWorkspaceClient(createLoopbackWorkspaceTransport(service));
    const states: string[] = [];
    client.onSyncStatus(status => states.push(status.state));
    await client.initialize();

    await client.execute({
      ...commandContext('local'),
      type: 'task.patch',
      entityId: 'task-1',
      payload: { patch: { title: 'Queued for sync' } },
    });
    expect(await client.sync()).toMatchObject({ state: 'synced', pending: 0, configured: true });
    expect(states).toContain('synced');

    await client.close();
  });
});
