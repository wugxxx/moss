import type {
  ChangeSet,
  CommandContext,
  CommandResult,
  EntityId,
  IsoTimestamp,
  WorkspaceCommand,
  WorkspaceQuery,
  WorkspaceQueryResult,
  WorkspaceSnapshot,
} from '@moss/contracts';

export interface SyncStatus {
  state: 'local' | 'syncing' | 'synced' | 'offline' | 'error';
  pending: number;
  configured?: boolean;
  lastSyncedAt?: string;
  conflictCount?: number;
  failedCount?: number;
  lastError?: string;
}

export interface WorkspaceClient {
  initialize(): Promise<WorkspaceSnapshot>;
  query(query: WorkspaceQuery): Promise<WorkspaceQueryResult>;
  execute(command: WorkspaceCommand): Promise<CommandResult>;
  executeBatch(commands: WorkspaceCommand[]): Promise<CommandResult[]>;
  subscribe(listener: (change: ChangeSet) => void): () => void;
  sync(): Promise<SyncStatus>;
  retryFailed?(): Promise<SyncStatus>;
  getSyncStatus(): SyncStatus | Promise<SyncStatus>;
  onSyncStatus?(listener: (status: SyncStatus) => void): () => void;
  onChangePending?(listener: () => void): () => void;
  snapshot(): WorkspaceSnapshot;
  replaceSnapshot(snapshot: WorkspaceSnapshot): Promise<void>;
}

const DEVICE_ID_KEY = 'moss.deviceId';
const fallbackDeviceId = globalThis.crypto?.randomUUID?.() ?? `device-${Date.now().toString(36)}`;

function resolveDeviceId(): string {
  try {
    const storage = globalThis.localStorage;
    const stored = storage?.getItem(DEVICE_ID_KEY);
    if (stored) return stored;
    storage?.setItem(DEVICE_ID_KEY, fallbackDeviceId);
  } catch {
    /* storage may be unavailable in the main process or private browsing */
  }
  return fallbackDeviceId;
}

const deviceId = resolveDeviceId();

export function commandContext(workspaceId = 'local', actorId = 'm1', deviceIdOverride?: string): CommandContext {
  return {
    workspaceId,
    actorId,
    deviceId: deviceIdOverride ?? deviceId,
    clientCommandId: crypto.randomUUID(),
    createdAt: new Date().toISOString() as IsoTimestamp,
  };
}

export function affectedIds(result: CommandResult): EntityId[] {
  return result.ok ? result.affected.ids : [];
}
