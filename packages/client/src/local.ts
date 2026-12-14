import type { ChangeSet, CommandResult, WorkspaceCommand, WorkspaceQuery, WorkspaceQueryResult, WorkspaceSnapshot } from '@moss/contracts';
import type { WorkspaceRepository } from '@moss/application';
import { WorkspaceApplication } from '@moss/application';
import type { SyncStatus, WorkspaceClient } from './contracts.js';
import { listTasks } from './task-query.js';

export interface LocalWorkspaceClientOptions {
  repository: WorkspaceRepository;
  syncStatus?: () => SyncStatus;
  sync?: () => Promise<SyncStatus>;
  retryFailed?: () => Promise<SyncStatus>;
  prepareCommand?: (command: WorkspaceCommand) => WorkspaceCommand;
  onCommitted?: (commands: readonly WorkspaceCommand[]) => void;
}

export interface WorkspaceServiceState {
  snapshot: WorkspaceSnapshot;
  syncStatus: SyncStatus;
  sequence: number;
}

export interface WorkspaceServiceChangeEvent {
  type: 'changed';
  state: WorkspaceServiceState;
  change?: ChangeSet;
}

export interface WorkspaceServiceMethods {
  initialize: { params: void; result: WorkspaceServiceState };
  snapshot: { params: void; result: WorkspaceServiceState };
  getSyncStatus: { params: void; result: SyncStatus };
  query: { params: WorkspaceQuery; result: WorkspaceQueryResult };
  execute: { params: WorkspaceCommand; result: WorkspaceServiceState & { result: CommandResult; change: ChangeSet | null } };
  executeBatch: { params: WorkspaceCommand[]; result: WorkspaceServiceState & { results: CommandResult[]; changes: ChangeSet[] } };
  replaceSnapshot: { params: WorkspaceSnapshot; result: WorkspaceServiceState };
  sync: { params: void; result: WorkspaceServiceState };
  retryFailed: { params: void; result: WorkspaceServiceState };
}

export type WorkspaceServiceMethod = keyof WorkspaceServiceMethods;
export type WorkspaceServiceParams<Method extends WorkspaceServiceMethod> = WorkspaceServiceMethods[Method]['params'];
export type WorkspaceServiceResult<Method extends WorkspaceServiceMethod> = WorkspaceServiceMethods[Method]['result'];

/**
 * Narrow host boundary for a long-lived workspace service. Implementations
 * carry typed business calls and changed-state events only; SQL, filesystem,
 * and process APIs must never cross this interface.
 */
export interface WorkspaceServiceTransport {
  request<Method extends WorkspaceServiceMethod>(method: Method, params: WorkspaceServiceParams<Method>): Promise<WorkspaceServiceResult<Method>>;
  subscribe?(listener: (event: WorkspaceServiceChangeEvent) => void): () => void;
  close?(): Promise<void> | void;
}

/**
 * Host-neutral local client. The desktop preload can instantiate this against a
 * SQLite repository without exposing database access to the renderer.
 */
export class LocalWorkspaceClient implements WorkspaceClient {
  private readonly application: WorkspaceApplication;
  private readonly listeners = new Set<(change: ChangeSet) => void>();
  private readonly statusListeners = new Set<(status: SyncStatus) => void>();
  private readonly status: () => SyncStatus;
  private readonly syncImpl?: () => Promise<SyncStatus>;
  private readonly retryFailedImpl?: () => Promise<SyncStatus>;
  private readonly prepareCommand: (command: WorkspaceCommand) => WorkspaceCommand;
  private readonly onCommitted?: (commands: readonly WorkspaceCommand[]) => void;

  constructor({
    repository,
    syncStatus = () => ({ state: 'local', pending: 0 }),
    sync,
    retryFailed,
    prepareCommand = command => command,
    onCommitted,
  }: LocalWorkspaceClientOptions) {
    this.application = new WorkspaceApplication(repository);
    this.status = syncStatus;
    this.syncImpl = sync;
    this.retryFailedImpl = retryFailed;
    this.prepareCommand = prepareCommand;
    this.onCommitted = onCommitted;
  }

  async initialize(): Promise<WorkspaceSnapshot> {
    return this.snapshot();
  }

  async query(query: WorkspaceQuery): Promise<WorkspaceQueryResult> {
    const snapshot = this.snapshot();
    switch (query.type) {
      case 'bootstrap':
      case 'workspace.snapshot':
        return snapshot;
      case 'tasks.list':
        return listTasks(snapshot, query.options);
      case 'task.detail': {
        const task = snapshot.tasks.find(item => item.id === query.taskId);
        if (!task) throw new Error(`Task ${query.taskId} was not found`);
        return {
          task,
          project: snapshot.projects.find(project => project.id === task.project) ?? null,
        };
      }
      case 'projects.list':
        return snapshot.projects.filter(project => query.includeArchived || !project.archived);
    }
  }

  async execute(command: WorkspaceCommand): Promise<CommandResult> {
    const prepared = this.prepareCommand(command);
    const duplicate = this.application.hasCommandResult(prepared.clientCommandId);
    const receipt = this.application.commandReceipt(prepared);
    if (receipt.result.ok && !duplicate) {
      this.emit(receipt.revision, receipt.result.affected);
      this.onCommitted?.([prepared]);
    }
    return receipt.result;
  }

  async executeBatch(commands: WorkspaceCommand[]): Promise<CommandResult[]> {
    const prepared = commands.map(command => this.prepareCommand(command));
    const results = this.application.executeBatch(prepared);
    if (results.length > 0 && results.every(result => result.ok)) {
      for (const result of results) {
        if (result.ok) this.emit(result.revision, result.affected);
      }
      this.onCommitted?.(prepared);
    }
    return results;
  }

  subscribe(listener: (change: ChangeSet) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  sync(): Promise<SyncStatus> {
    return this.syncImpl ? this.syncImpl() : Promise.resolve(this.getSyncStatus());
  }

  retryFailed(): Promise<SyncStatus> {
    return this.retryFailedImpl ? this.retryFailedImpl() : this.sync();
  }

  getSyncStatus(): SyncStatus {
    return this.status();
  }

  onSyncStatus(listener: (status: SyncStatus) => void): () => void {
    this.statusListeners.add(listener);
    return () => this.statusListeners.delete(listener);
  }

  notifySyncStatus(status: SyncStatus): void {
    this.statusListeners.forEach(listener => listener(status));
  }

  snapshot(): WorkspaceSnapshot {
    return this.application.snapshot();
  }

  async replaceSnapshot(snapshot: WorkspaceSnapshot): Promise<void> {
    this.application.replaceSnapshot(snapshot);
  }

  private emit(revision: number, affected: ChangeSet['affected']): void {
    const change: ChangeSet = { revision, affected };
    this.listeners.forEach(listener => listener(change));
  }
}

/**
 * Workspace client for an asynchronously hosted local workspace service.
 * State carries a service-local sequence so a delayed initialize or snapshot
 * response cannot overwrite a newer event delivered by the transport.
 */
export class ServiceWorkspaceClient implements WorkspaceClient {
  private state: WorkspaceServiceState | null = null;
  private syncStatus: SyncStatus = { state: 'local', pending: 0 };
  private readonly listeners = new Set<(change: ChangeSet) => void>();
  private readonly statusListeners = new Set<(status: SyncStatus) => void>();
  private unsubscribeTransport?: () => void;
  private initialized = false;
  private disposed = false;

  constructor(private readonly transport: WorkspaceServiceTransport) {}

  async initialize(): Promise<WorkspaceSnapshot> {
    this.assertOpen();
    if (!this.initialized) {
      this.unsubscribeTransport = this.transport.subscribe?.(event => this.applyEvent(event));
      this.initialized = true;
    }
    const state = await this.transport.request('initialize', undefined);
    this.applyState(state);
    return this.state!.snapshot;
  }

  async query(query: WorkspaceQuery): Promise<WorkspaceQueryResult> {
    this.assertOpen();
    return this.transport.request('query', query);
  }

  async execute(command: WorkspaceCommand): Promise<CommandResult> {
    this.assertOpen();
    const response = await this.transport.request('execute', command);
    this.applyState(response);
    if (!this.transport.subscribe && response.change) this.emit(response.change);
    return response.result;
  }

  async executeBatch(commands: WorkspaceCommand[]): Promise<CommandResult[]> {
    this.assertOpen();
    const response = await this.transport.request('executeBatch', commands);
    this.applyState(response);
    if (!this.transport.subscribe) {
      for (const change of response.changes) this.emit(change);
    }
    return response.results;
  }

  subscribe(listener: (change: ChangeSet) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  async sync(): Promise<SyncStatus> {
    this.assertOpen();
    const state = await this.transport.request('sync', undefined);
    this.applyState(state);
    return state.syncStatus;
  }

  async retryFailed(): Promise<SyncStatus> {
    this.assertOpen();
    const state = await this.transport.request('retryFailed', undefined);
    this.applyState(state);
    return state.syncStatus;
  }

  async getSyncStatus(): Promise<SyncStatus> {
    this.assertOpen();
    const status = await this.transport.request('getSyncStatus', undefined);
    this.setStatus(status);
    return status;
  }

  onSyncStatus(listener: (status: SyncStatus) => void): () => void {
    this.statusListeners.add(listener);
    return () => this.statusListeners.delete(listener);
  }

  snapshot(): WorkspaceSnapshot {
    if (!this.state) throw new Error('Service workspace client has not been initialized');
    return this.state.snapshot;
  }

  async replaceSnapshot(snapshot: WorkspaceSnapshot): Promise<void> {
    this.assertOpen();
    const state = await this.transport.request('replaceSnapshot', snapshot);
    this.applyState(state);
  }

  async close(): Promise<void> {
    if (this.disposed) return;
    this.disposed = true;
    this.unsubscribeTransport?.();
    this.unsubscribeTransport = undefined;
    this.listeners.clear();
    this.statusListeners.clear();
    await this.transport.close?.();
  }

  private applyEvent(event: WorkspaceServiceChangeEvent): void {
    if (this.disposed) return;
    this.applyState(event.state);
    if (event.change) this.emit(event.change);
  }

  private applyState(state: WorkspaceServiceState): void {
    if (this.state && state.sequence < this.state.sequence) return;
    this.state = state;
    this.setStatus(state.syncStatus);
  }

  private setStatus(status: SyncStatus): void {
    if (JSON.stringify(this.syncStatus) === JSON.stringify(status)) return;
    this.syncStatus = status;
    if (this.state) this.state = { ...this.state, syncStatus: status };
    this.notifyStatus(status);
  }

  private emit(change: ChangeSet): void {
    this.listeners.forEach(listener => listener(change));
  }

  private notifyStatus(status: SyncStatus): void {
    this.statusListeners.forEach(listener => listener(status));
  }

  private assertOpen(): void {
    if (this.disposed) throw new Error('Service workspace client has been disposed');
  }
}
