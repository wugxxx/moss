import type { ChangeSet, CommandResult, WorkspaceCommand, WorkspaceQuery, WorkspaceQueryResult, WorkspaceSnapshot } from '@moss/contracts';
import type { AttachmentStorage } from './attachments.js';
import type { SyncStatus, WorkspaceClient } from './contracts.js';

export interface DesktopWorkspaceBridge {
  snapshot(): Promise<WorkspaceSnapshot>;
  replaceSnapshot(snapshot: WorkspaceSnapshot): Promise<WorkspaceSnapshot>;
  query(query: WorkspaceQuery): Promise<WorkspaceQueryResult>;
  execute(command: WorkspaceCommand): Promise<CommandResult>;
  executeBatch(commands: WorkspaceCommand[]): Promise<CommandResult[]>;
  sync(): Promise<SyncStatus>;
  retryFailed(): Promise<SyncStatus>;
  getSyncStatus(): Promise<SyncStatus>;
  onChanged(callback: (status: SyncStatus) => void): () => void;
}

export interface DesktopAppBridge extends DesktopWorkspaceBridge {
  runtime?: 'mygo';
  saveDeviceState?(json: string): void;
  platform: string;
  attachments: AttachmentStorage;
  openTask(taskId: string): Promise<void>;
  openApp(): Promise<void>;
  completeTask(taskId: string): Promise<boolean>;
  undoCompleteTask(taskId: string): Promise<boolean>;
  resizeTray(height: number): void;
  hideTray(): void;
  onOpenTask(callback: (taskId: string) => void): () => void;
  onNavigate(callback: (route: string) => void): () => void;
  onNewTask(callback: () => void): () => void;
  onQuickSearch(callback: () => void): () => void;
  onTrayRefresh(callback: () => void): () => void;
}

export class DesktopWorkspaceClient implements WorkspaceClient {
  private snapshotCache: WorkspaceSnapshot | null = null;
  private syncStatus: SyncStatus = { state: 'offline', pending: 0 };
  private refreshToken = 0;
  private disposed = false;
  private readonly listeners = new Set<(change: ChangeSet) => void>();
  private readonly statusListeners = new Set<(status: SyncStatus) => void>();
  private readonly changePendingListeners = new Set<() => void>();
  private unsubscribe?: () => void;

  constructor(private readonly bridge: DesktopWorkspaceBridge) {}

  async initialize(): Promise<WorkspaceSnapshot> {
    if (this.disposed) throw new Error('Desktop workspace client has been disposed');
    if (this.snapshotCache) return this.snapshotCache;
    const snapshot = await this.bridge.snapshot();
    const syncStatus = await this.bridge.getSyncStatus();
    if (this.disposed) throw new Error('Desktop workspace client has been disposed');
    this.snapshotCache = snapshot;
    this.syncStatus = syncStatus;
    this.unsubscribe?.();
    this.unsubscribe = this.bridge.onChanged(status => {
      if (this.disposed) return;
      this.syncStatus = status;
      this.notifyStatus(status);
      if (status.state === 'syncing') {
        this.notifyChangePending();
        return;
      }
      void this.refreshSnapshot()
        .catch(error => console.warn('Failed to refresh workspace snapshot', error))
        .finally(() => this.notifyChangePending());
    });
    return snapshot;
  }

  async query(query: WorkspaceQuery): Promise<WorkspaceQueryResult> {
    return this.bridge.query(query);
  }

  async execute(command: WorkspaceCommand): Promise<CommandResult> {
    const result = await this.bridge.execute(command);
    if (result.ok) await this.refresh(result.affected, result.revision);
    return result;
  }

  async executeBatch(commands: WorkspaceCommand[]): Promise<CommandResult[]> {
    const results = await this.bridge.executeBatch(commands);
    if (results.some(result => result.ok)) await this.refresh();
    return results;
  }

  subscribe(listener: (change: ChangeSet) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  async sync(): Promise<SyncStatus> {
    this.syncStatus = await this.bridge.sync();
    this.notifyStatus(this.syncStatus);
    await this.refreshSnapshot();
    return this.syncStatus;
  }

  async retryFailed(): Promise<SyncStatus> {
    this.syncStatus = await this.bridge.retryFailed();
    this.notifyStatus(this.syncStatus);
    await this.refreshSnapshot();
    return this.syncStatus;
  }

  async getSyncStatus(): Promise<SyncStatus> {
    this.syncStatus = await this.bridge.getSyncStatus();
    return this.syncStatus;
  }

  onSyncStatus(listener: (status: SyncStatus) => void): () => void {
    this.statusListeners.add(listener);
    return () => this.statusListeners.delete(listener);
  }

  onChangePending(listener: () => void): () => void {
    this.changePendingListeners.add(listener);
    return () => this.changePendingListeners.delete(listener);
  }

  snapshot(): WorkspaceSnapshot {
    if (!this.snapshotCache) throw new Error('Desktop workspace client has not been initialized');
    return this.snapshotCache;
  }

  async replaceSnapshot(snapshot: WorkspaceSnapshot): Promise<void> {
    this.snapshotCache = await this.bridge.replaceSnapshot(snapshot);
  }

  private async refresh(affected?: ChangeSet['affected'], revision = 0): Promise<void> {
    const token = ++this.refreshToken;
    const [snapshot, syncStatus] = await Promise.all([this.bridge.snapshot(), this.bridge.getSyncStatus()]);
    if (this.disposed || token !== this.refreshToken) return;
    this.syncStatus = syncStatus;
    this.notifyStatus(syncStatus);
    this.commitSnapshot(snapshot, affected, revision);
  }

  private async refreshSnapshot(affected?: ChangeSet['affected'], revision = 0): Promise<void> {
    const token = ++this.refreshToken;
    const snapshot = await this.bridge.snapshot();
    if (this.disposed || token !== this.refreshToken) return;
    this.commitSnapshot(snapshot, affected, revision);
  }

  private commitSnapshot(snapshot: WorkspaceSnapshot, affected?: ChangeSet['affected'], revision = 0): void {
    this.snapshotCache = snapshot;
    if (affected) {
      const change: ChangeSet = { affected, revision };
      this.listeners.forEach(listener => listener(change));
    }
  }

  dispose(): void {
    this.disposed = true;
    this.refreshToken += 1;
    this.unsubscribe?.();
    this.unsubscribe = undefined;
    this.listeners.clear();
    this.statusListeners.clear();
    this.changePendingListeners.clear();
  }

  private notifyStatus(status: SyncStatus): void {
    this.statusListeners.forEach(listener => listener(status));
  }

  private notifyChangePending(): void {
    this.changePendingListeners.forEach(listener => listener());
  }
}
