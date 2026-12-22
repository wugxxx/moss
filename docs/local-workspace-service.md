# Local workspace service boundary

The desktop host must own one long-lived local workspace service. The renderer
and tray use narrow business calls; neither receives SQL, filesystem, process,
or arbitrary shell access.

## Layers

1. `SqlDatabase` is a synchronous SQLite port with `exec`, `prepare`, transaction
   state, and `close`. `NodeSqliteDatabase` is the Node.js adapter used by
   tests and local tooling. The only `node:sqlite` import in
   `packages/local-db` is `node-sqlite.ts`.
2. `SqliteWorkspaceRepository`, schema migrations, outbox rules, sync, and
   `WorkspaceApplication` remain the same TypeScript implementation.
3. `SqliteWorkspaceService` serializes host requests and exposes only:
   `initialize`, `snapshot`, `query`, `execute`, `executeBatch`,
   `replaceSnapshot`, `sync`, `retryFailed`, and `getSyncStatus`.
4. `WorkspaceServiceTransport` is the asynchronous host boundary. Every state
   response and change event carries a service-local `sequence`; clients ignore
   older responses. Events include a full snapshot so a hidden, reloaded, or
   reconnecting view cannot miss a committed write.

## MyGo runtime path

The service must run in a JavaScript runtime that can supply a synchronous
SQLite implementation of `SqlDatabase`. Keep the connection and service alive
for the whole app session, including while the main window is hidden.

```ts
import { handleWorkspaceServiceWireRequest, startSqliteWorkspaceService } from '@moss/local-db/service';
import { createWireWorkspaceServiceTransport, ServiceWorkspaceClient } from '@moss/client';

const service = startSqliteWorkspaceService(runtimeSqlite.open(databasePath), {
  initialSnapshot,
});

service.subscribe(event => bridge.emit('workspace:changed', event));
bridge.handle('Workspace.Request', (method, params) => handleWorkspaceServiceWireRequest(service, { method, params }));
```

The renderer can consume the same bridge:

```ts
const transport = createWireWorkspaceServiceTransport(
  (method, params) => bridge.call('Workspace.Request', method, params),
  listener => bridge.on('workspace:changed', listener),
);
const client = new ServiceWorkspaceClient(transport);
```

`Workspace.Request` must return the JSON-safe `{ ok, result }` or
`{ ok, error }` response unchanged. `workspace:changed` must forward the
serialized event unchanged. The host owns startup, single-instance lifetime,
shutdown after `window-all-closed`/app quit, and forwarding events to both
windows.

## Runtime choice

Do not bundle Node for the desktop product. Use a portable embedded JavaScript
runtime with a native synchronous SQLite binding, or a WebView-hosted private
service only if its SQLite binding preserves synchronous repository and
transaction semantics. If neither is available, the documented fallback is to
prove a host-owned asynchronous SQLite implementation before changing the
repository boundary; do not move Moss business rules into Go.
