import type { ChangeSet } from '@moss/contracts';
import type {
  WorkspaceServiceChangeEvent,
  WorkspaceServiceMethod,
  WorkspaceServiceParams,
  WorkspaceServiceResult,
  WorkspaceServiceState,
  WorkspaceServiceTransport,
} from '@moss/client';
import type { SqlDatabase } from './sql.js';
import { validateWorkspaceServiceParams, workspaceServiceParams } from './service-validation.js';
import { createSqliteWorkspace, type SqliteWorkspace, type SqliteWorkspaceOptions } from './workspace.js';
import { prepareWorkspaceDatabase } from './workspace-database.js';

export interface SqliteWorkspaceServiceOptions {
  closeDatabase?: boolean;
}

export interface StartSqliteWorkspaceServiceOptions extends SqliteWorkspaceOptions {
  closeDatabase?: boolean;
  prepare?: boolean;
  wal?: boolean;
}

export const WORKSPACE_SERVICE_METHODS = [
  'initialize',
  'snapshot',
  'getSyncStatus',
  'query',
  'execute',
  'executeBatch',
  'replaceSnapshot',
  'sync',
  'retryFailed',
] as const satisfies readonly WorkspaceServiceMethod[];

export interface WorkspaceServiceWireRequest {
  method: string;
  params?: unknown;
}

export type WorkspaceServiceWireResponse =
  { ok: true; result: unknown } | { ok: false; error: { code: 'INVALID_REQUEST' | 'WORKSPACE_ERROR'; message: string } };

/**
 * Async, narrow business-method boundary for a long-lived workspace runtime.
 * The service owns the synchronous repository and exposes only validated
 * workspace operations; callers never receive SQL or database handles.
 */
export class SqliteWorkspaceService {
  private readonly listeners = new Set<(event: WorkspaceServiceChangeEvent) => void>();
  private readonly unsubscribeChange: () => void;
  private readonly unsubscribeStatus: () => void;
  private tail: Promise<void> = Promise.resolve();
  private sequence = 0;
  private closed = false;
  private closing: Promise<void> | null = null;

  constructor(
    private readonly workspace: SqliteWorkspace,
    private readonly options: SqliteWorkspaceServiceOptions = {},
  ) {
    this.unsubscribeChange = workspace.client.subscribe(change => this.publish(change));
    this.unsubscribeStatus = workspace.client.onSyncStatus(() => this.publish());
  }

  request<Method extends WorkspaceServiceMethod>(method: Method, params: WorkspaceServiceParams<Method>): Promise<WorkspaceServiceResult<Method>> {
    if (this.closed) return Promise.reject(new Error('Workspace service is closed'));
    validateWorkspaceServiceParams(method, params);
    const operation = this.tail.then(() => this.dispatch(method, params));
    this.tail = operation.then(
      () => undefined,
      () => undefined,
    );
    return operation;
  }

  subscribe(listener: (event: WorkspaceServiceChangeEvent) => void): () => void {
    if (this.closed) throw new Error('Workspace service is closed');
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  close(): Promise<void> {
    this.closing ??= this.closeOnce();
    return this.closing;
  }

  private async dispatch<Method extends WorkspaceServiceMethod>(
    method: Method,
    params: WorkspaceServiceParams<Method>,
  ): Promise<WorkspaceServiceResult<Method>> {
    switch (method) {
      case 'initialize':
        await this.workspace.client.initialize();
        return this.state() as WorkspaceServiceResult<Method>;
      case 'snapshot':
        return this.state() as WorkspaceServiceResult<Method>;
      case 'getSyncStatus':
        return this.workspace.client.getSyncStatus() as WorkspaceServiceResult<Method>;
      case 'query':
        return (await this.workspace.client.query(params as WorkspaceServiceParams<'query'>)) as WorkspaceServiceResult<Method>;
      case 'execute': {
        const { value, changes } = await this.capture(() => this.workspace.client.execute(params as WorkspaceServiceParams<'execute'>));
        return {
          ...this.state(),
          result: value,
          change: changes.at(-1) ?? null,
        } as WorkspaceServiceResult<Method>;
      }
      case 'executeBatch': {
        const { value, changes } = await this.capture(() => this.workspace.client.executeBatch(params as WorkspaceServiceParams<'executeBatch'>));
        return {
          ...this.state(),
          results: value,
          changes,
        } as WorkspaceServiceResult<Method>;
      }
      case 'replaceSnapshot':
        await this.workspace.client.replaceSnapshot(params as WorkspaceServiceParams<'replaceSnapshot'>);
        return this.publish() as WorkspaceServiceResult<Method>;
      case 'sync':
        await this.workspace.client.sync();
        return this.state() as WorkspaceServiceResult<Method>;
      case 'retryFailed':
        await this.workspace.client.retryFailed();
        return this.state() as WorkspaceServiceResult<Method>;
      default:
        throw new Error(`Unknown workspace service method: ${String(method)}`);
    }
  }

  private async capture<Value>(run: () => Promise<Value>): Promise<{ value: Value; changes: ChangeSet[] }> {
    const changes: ChangeSet[] = [];
    const unsubscribe = this.workspace.client.subscribe(change => changes.push(change));
    try {
      return { value: await run(), changes };
    } finally {
      unsubscribe();
    }
  }

  private state(): WorkspaceServiceState {
    return {
      snapshot: this.workspace.client.snapshot(),
      syncStatus: this.workspace.client.getSyncStatus(),
      sequence: (this.sequence += 1),
    };
  }

  private publish(change?: ChangeSet): WorkspaceServiceState {
    const state = this.state();
    const event: WorkspaceServiceChangeEvent = {
      type: 'changed',
      state,
      ...(change ? { change } : {}),
    };
    for (const listener of this.listeners) {
      try {
        listener(event);
      } catch (error) {
        console.warn('Workspace service event listener failed', error);
      }
    }
    return state;
  }

  private async closeOnce(): Promise<void> {
    this.closed = true;
    await this.tail;
    this.unsubscribeChange();
    this.unsubscribeStatus();
    this.listeners.clear();
    this.workspace.syncRunner.dispose();
    if (this.options.closeDatabase !== false) this.workspace.db.close();
  }
}

/**
 * Starts the complete long-lived workspace service around a synchronous
 * SQLite connection supplied by the host runtime.
 */
export function startSqliteWorkspaceService(
  db: SqlDatabase,
  { closeDatabase, prepare = true, wal = true, ...workspaceOptions }: StartSqliteWorkspaceServiceOptions = {},
): SqliteWorkspaceService {
  if (prepare) prepareWorkspaceDatabase(db, { wal });
  return new SqliteWorkspaceService(createSqliteWorkspace(db, workspaceOptions), { closeDatabase });
}

/**
 * In-process async transport. Useful for tests and for hosts that initially
 * run the service in the same JavaScript runtime while keeping the eventual
 * transport boundary explicit.
 */
export function createLoopbackWorkspaceTransport(service: Pick<SqliteWorkspaceService, 'request' | 'subscribe' | 'close'>): WorkspaceServiceTransport {
  return {
    async request(method, params) {
      return structuredClone(await service.request(method, params));
    },
    subscribe: listener => service.subscribe(listener),
    close: () => service.close(),
  };
}

/**
 * JSON-safe request handler for a MyGo host binding. The host forwards
 * `WorkspaceRequest(method, params)` here and forwards emitted events without
 * interpreting workspace payloads.
 */
export async function handleWorkspaceServiceWireRequest(
  service: Pick<SqliteWorkspaceService, 'request'>,
  request: WorkspaceServiceWireRequest,
): Promise<WorkspaceServiceWireResponse> {
  const method = request?.method;
  if (typeof method !== 'string' || !WORKSPACE_SERVICE_METHODS.includes(method as WorkspaceServiceMethod)) {
    return { ok: false, error: { code: 'INVALID_REQUEST', message: `Unknown workspace service method: ${String(method)}` } };
  }
  let params: unknown;
  try {
    params = workspaceServiceParams(method as WorkspaceServiceMethod, request.params);
  } catch (error) {
    return {
      ok: false,
      error: { code: 'INVALID_REQUEST', message: error instanceof Error ? error.message : 'Invalid workspace service request' },
    };
  }
  try {
    const result = await service.request(method as WorkspaceServiceMethod, params as never);
    return { ok: true, result: structuredClone(result) };
  } catch (error) {
    return {
      ok: false,
      error: {
        code: 'WORKSPACE_ERROR',
        message: error instanceof Error ? error.message : 'Workspace service request failed',
      },
    };
  }
}

/**
 * Adapt a MyGo-style call/event bridge to the typed workspace protocol. The
 * host must provide a request method and should forward `workspace:changed`
 * events using the same serialized event shape.
 */
export function createWireWorkspaceServiceTransport(
  call: (method: WorkspaceServiceMethod, params: unknown) => Promise<WorkspaceServiceWireResponse>,
  subscribe?: (listener: (event: WorkspaceServiceChangeEvent) => void) => () => void,
  close?: () => Promise<void> | void,
): WorkspaceServiceTransport {
  return {
    async request(method, params) {
      const response = await call(method, params);
      if (!response.ok) {
        const error = new Error(response.error.message) as Error & { code: string };
        error.code = response.error.code;
        throw error;
      }
      return response.result as WorkspaceServiceResult<typeof method>;
    },
    ...(subscribe ? { subscribe } : {}),
    ...(close ? { close } : {}),
  };
}
