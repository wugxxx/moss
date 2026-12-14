import type { WorkspaceCommand, WorkspaceQuery, WorkspaceSnapshot } from '@moss/contracts';
import type { WorkspaceServiceMethod, WorkspaceServiceParams } from '@moss/client';

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}

function assertString(value: unknown, field: string): asserts value is string {
  if (typeof value !== 'string' || !value) throw new Error(`${field} must be a non-empty string`);
}

function assertOptionalString(value: unknown, field: string): asserts value is string | undefined {
  if (value !== undefined && typeof value !== 'string') throw new Error(`${field} must be a string`);
}

export function assertWorkspaceCommand(value: unknown): asserts value is WorkspaceCommand {
  if (!isRecord(value)) throw new Error('Workspace command must be an object');
  for (const field of ['workspaceId', 'deviceId', 'actorId', 'clientCommandId', 'createdAt', 'type']) {
    assertString(value[field], `command.${field}`);
  }
  if (!isRecord(value.payload)) throw new Error('command.payload must be an object');
  assertOptionalString(value.entityId, 'command.entityId');
  if (value.baseRevision !== undefined && value.baseRevision !== null && (typeof value.baseRevision !== 'number' || !Number.isFinite(value.baseRevision))) {
    throw new Error('command.baseRevision must be a finite number');
  }
}

export function assertWorkspaceQuery(value: unknown): asserts value is WorkspaceQuery {
  if (!isRecord(value)) throw new Error('Workspace query must be an object');
  const allowed = new Set(['bootstrap', 'tasks.list', 'task.detail', 'projects.list', 'workspace.snapshot']);
  if (typeof value.type !== 'string' || !allowed.has(value.type)) throw new Error('Unknown workspace query');
  if (value.type === 'task.detail') assertString(value.taskId, 'query.taskId');
  if (value.type === 'tasks.list' && value.options !== undefined) {
    if (!isRecord(value.options)) throw new Error('query.options must be an object');
    assertOptionalString(value.options.projectId, 'query.options.projectId');
    if (value.options.includeArchived !== undefined && typeof value.options.includeArchived !== 'boolean') {
      throw new Error('query.options.includeArchived must be a boolean');
    }
  }
  if (value.type === 'projects.list' && value.includeArchived !== undefined && typeof value.includeArchived !== 'boolean') {
    throw new Error('query.includeArchived must be a boolean');
  }
}

export function assertWorkspaceSnapshot(value: unknown): asserts value is WorkspaceSnapshot {
  if (!isRecord(value) || !isRecord(value.ws) || typeof value.ws.name !== 'string') throw new Error('Invalid workspace snapshot');
  assertString(value.me, 'snapshot.me');
  for (const field of ['members', 'projects', 'tasks', 'comments', 'activity', 'notifs', 'files', 'events', 'projOrder', 'savedViews']) {
    if (!Array.isArray(value[field])) throw new Error(`snapshot.${field} must be an array`);
  }
}

export function validateWorkspaceServiceParams(method: WorkspaceServiceMethod, params: unknown): void {
  switch (method) {
    case 'query':
      assertWorkspaceQuery(params);
      return;
    case 'execute':
      assertWorkspaceCommand(params);
      return;
    case 'executeBatch':
      if (!Array.isArray(params)) throw new Error('Workspace batch must be an array');
      for (const command of params) assertWorkspaceCommand(command);
      return;
    case 'replaceSnapshot':
      assertWorkspaceSnapshot(params);
      return;
    default:
      if (params !== undefined && params !== null) throw new Error(`Workspace method ${method} does not accept parameters`);
  }
}

export function workspaceServiceParams<Method extends WorkspaceServiceMethod>(method: Method, params: unknown): WorkspaceServiceParams<Method> {
  validateWorkspaceServiceParams(method, params);
  return params as WorkspaceServiceParams<Method>;
}
