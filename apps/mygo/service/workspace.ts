import { HttpSyncTransport } from '@moss/client';
import { handleWorkspaceServiceWireRequest, startSqliteWorkspaceService } from '@moss/local-db/service';
import { seed } from '../../../src/data/seed.js';

interface HostStatement {
  get(...params: unknown[]): unknown;
  all(...params: unknown[]): unknown[];
  run(...params: unknown[]): { changes: number | bigint; lastInsertRowid: number | bigint };
}

interface HostDatabase {
  readonly isTransaction: boolean;
  exec(sql: string): void;
  prepare(sql: string): HostStatement;
  close(): void;
}

interface WorkspaceHost {
  sqlite: HostDatabase;
  syncBaseUrl?: string;
  autoSyncDelayMs?: number;
  emit(eventJson: string): void;
  log(level: 'info' | 'warn' | 'error', message: string): void;
  fetch(url: string, initJson: string, done: (error: string | null, responseJson: string | null) => void): void;
  randomUUID(): string;
  randomHex(length: number): string;
}

declare global {
  var __mossWorkspaceHost: WorkspaceHost;
  var __mossWorkspaceBundle: {
    request(method: string, paramsJson: string): Promise<string>;
    close(): Promise<void>;
  };
  var __mossWorkspaceRequest: (method: string, paramsJson: string, done: (ok: boolean, payload: string) => void) => void;
  var __mossWorkspaceClose: (done: (ok: boolean, message: string) => void) => void;
}

const host = globalThis.__mossWorkspaceHost;
const syncBaseUrl = typeof host.syncBaseUrl === 'string' ? host.syncBaseUrl.trim() : '';

const service = startSqliteWorkspaceService(host.sqlite, {
  initialSnapshot: seed(),
  closeDatabase: false,
  ...(syncBaseUrl
    ? {
        syncRunner: {
          transport: {
            connect: () => Promise.resolve(new HttpSyncTransport({ baseUrl: syncBaseUrl, request: globalThis.fetch, timeoutMs: 20_000 })),
          },
          autoSyncDelayMs: typeof host.autoSyncDelayMs === 'number' ? host.autoSyncDelayMs : 1_000,
        },
      }
    : {}),
});

const unsubscribe = service.subscribe(event => {
  try {
    host.emit(JSON.stringify(event));
  } catch (error) {
    host.log('warn', `Workspace event delivery failed: ${error instanceof Error ? error.message : String(error)}`);
  }
});

globalThis.__mossWorkspaceBundle = {
  request(method, paramsJson) {
    return handleWorkspaceServiceWireRequest(service, { method, params: JSON.parse(paramsJson) }).then(response => JSON.stringify(response));
  },
  async close() {
    unsubscribe();
    await service.close();
  },
};

globalThis.__mossWorkspaceRequest = (method, paramsJson, done) => {
  try {
    globalThis.__mossWorkspaceBundle.request(method, paramsJson).then(
      response => done(true, response),
      error => done(false, error instanceof Error ? error.message : String(error)),
    );
  } catch (error) {
    done(false, error instanceof Error ? error.message : String(error));
  }
};

globalThis.__mossWorkspaceClose = done => {
  try {
    globalThis.__mossWorkspaceBundle.close().then(
      () => done(true, ''),
      error => done(false, error instanceof Error ? error.message : String(error)),
    );
  } catch (error) {
    done(false, error instanceof Error ? error.message : String(error));
  }
};
