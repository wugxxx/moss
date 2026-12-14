# MyGo Migration Plan

Status: In progress
Date: 2026-12-11
Branch: `feat/mygo-migration`

## Goal

Replace Electron as the desktop host with MyGo while retaining the Vite renderer,
TypeScript contracts, domain rules, application logic, sync protocol, and web
build. Keep offline-first behavior, tray workflows, local SQLite data, and
attachments. Electron remains available during the migration and rollback
window.

The initial rollout targets macOS arm64. Add Windows and Linux as release
targets only after their native WebView and tray requirements have been tested.
The existing evaluation measured a 13.4 MB DMG with the Moss renderer, before
the full SQLite and attachment implementation. Treat 20 MB as a provisional
full-DMG target and record comparable measurements for each release build.

## Architecture direction

Use MyGo as a thin host. Keep TypeScript domain and application behavior in the
existing workspace packages. Replace the Electron preload adapter with a
typed MyGo host adapter implementing the existing client/platform boundaries.
Move SQLite access behind an asynchronous adapter suitable for MyGo's runtime.
The database service must have a clear lifetime shared by the main window and
tray surface. Do not move business rules to Go as part of the first migration.

The renderer must not gain direct access to SQLite, filesystem, process, or
arbitrary shell APIs. Host calls remain narrow, validated business operations.

## Phases and exit gates

### 0. Baseline and MyGo spike — 3–5 person-days

- Pin mutually compatible MyGo CLI, Go module, plugins, and Go toolchain.
- Build the current Vite renderer and tray surface in a MyGo macOS arm64 app.
- Verify window sizing/restoration, single-instance activation, tray menu and
  flyout, close/reopen behavior, app lifecycle, external URL handling, and
  renderer event delivery.
- Prove SQLite transaction rollback, connection ownership, and concurrent
  main-window/tray access using disposable fixture data.
- Record clean-build instructions, runtime versions, bundle size, and startup
  time. Keep Electron and web scripts usable.

Exit gate: a clean checkout can reproduce the app. With the main window closed
and networking disabled, the tray can read and complete a task, and the main
window can reopen showing that change. SQLite rollback and concurrent access
checks pass. Any unresolved host-lifecycle or SQLite-plugin limitation is
documented with a viable adapter decision before phase 1.

### 1. Host adapter and asynchronous local workspace — 8–12 person-days

- Implement a MyGo adapter for workspace commands/queries, subscriptions, sync
  status, tray commands, and attachment operations.
- Replace `node:sqlite` synchronous calls with an asynchronous SQLite boundary.
  Retain the existing schema, repositories, command handlers, outbox rules,
  and TypeScript conformance fixtures wherever possible.
- Give the workspace/database service a single owner and explicit startup and
  shutdown lifecycle. Define snapshot bootstrap and change-notification
  recovery so hidden or reloaded WebViews cannot miss committed updates.
- Run existing local database tests against the new adapter and add contract
  tests for host calls and event delivery where existing tests do not cover it.

Exit gate: old database fixtures and command sequences produce equivalent
results under Electron and MyGo. Entity writes and outbox inserts are atomic.
Remote changes and sync cursors remain atomic. Reopen, reload, and concurrent
window/tray operations preserve committed results.

### 2. Files, sync, and user-data migration — 7–10 person-days

- Implement attachment save/copy/read/open/reveal/remove/cleanup in the host.
  Preserve generated storage keys, path validation, atomic writes, SHA-256,
  250 MB file limits, and 25 MB image preview behavior.
- Implement sync HTTP transport with the existing request/response validation,
  retry, and offline semantics.
- On first MyGo launch, locate the actual Electron user-data directory, verify
  Electron is not concurrently writing, take a consistent SQLite backup, and
  migrate or reuse the database and attachment layout. Preserve IDs, revisions,
  outbox, cursor, tombstones, device identity, and settings.
- Make migration idempotent and recoverable after interruption. Keep a verified
  backup and expose actionable recovery errors.
- Define rollback behavior for data created after migration. Use a compatible
  shared data layout during the rollback window or provide and test a reverse
  migration before enabling writes in the new format.

Exit gate: upgrade a copy of a real-version database, work offline, create and
edit tasks, add and open attachments, queue sync, force quit at migration and
write boundaries, restart, and exercise rollback to Electron. Compare logical
workspace exports, attachment hashes, and sync state. Original user data must
remain recoverable throughout.

### 3. Packaging, release, and staged rollout — 6–9 person-days

- Add reproducible MyGo build jobs and artifact retention. Keep web and
  Electron build paths available through the rollback window.
- Configure macOS signing/notarization and verify install, launch, upgrade,
  uninstall, and reinstall on a clean machine.
- Run internal dogfood with representative workspace sizes, then staged
  distribution with crash and migration feedback collection.
- Publish the rollback artifact and operator steps alongside each rollout.
- Validate Windows WebView2, installer behavior, tray behavior, and Linux
  WebKitGTK/tray/dependency behavior before declaring those platforms
  supported.

Exit gate: clean-machine install and upgrade pass, signing is valid, rollback is
rehearsed, data-loss defects are zero, all supported platform gates pass, and
full-package size/startup measurements meet the agreed release targets.

## Cross-cutting acceptance

- Run `npm run lint`, `npm run format:check`, `npm run typecheck`, `npm test`,
  and `npm run build` throughout. Add Go formatting, vet, tests, and a
  reproducible MyGo package build to CI.
- Exercise offline CRUD, task completion/undo from tray, synchronization
  retries, duplicate commands, conflict states, restart recovery, attachments,
  import/export, localization, keyboard shortcuts, drag and drop, dark/light
  theme, and multi-display window placement.
- Validate every host method input and caller origin. Restrict navigation and
  external links. Do not expose generic SQL, filesystem, process, or shell
  methods.
- Test large attachments and event bursts for memory growth and UI
  responsiveness. Avoid moving large byte arrays through a bridge without
  measurement.
- Preserve the web renderer and Electron rollback path until the release
  rollback window closes.

## Risks and decision gates

- **MyGo maturity and API drift:** pin CLI/module/plugin/toolchain versions and
  test upgrades separately.
- **Database lifetime and SQLite semantics:** the MyGo WebView may not be a
  suitable long-lived service. Prove ownership, locking, transactions, and
  concurrency in phase 0. If the SQLite plugin cannot provide the required
  semantics, use a host-owned connection behind the same async interface.
- **Rollback data compatibility:** migration backups alone do not include
  writes made after cutover. Validate reverse compatibility before rollout.
- **Host behavior differences:** tray flyout dismissal, focus, window state,
  keyboard handling, CJK input, drag/drop, and WebView rendering need platform
  testing.
- **Distribution credentials:** signing/notarization identities and update
  signing keys must be provisioned and backed up before release automation.
- **Runtime dependencies:** validate WebView2 and WebKitGTK availability and
  user-facing failure behavior on supported systems.

## Current status

The default desktop scripts now build and run MyGo. One Goja runtime runs the
TypeScript workspace service on a host-owned SQLite connection. The runtime
shares the desktop database and outbox between both WebViews.

Profile publication is now recoverable and repeatable. Backups are copied and
verified before the destination is cleared, recovery decides from recorded
snapshot fingerprints, and every database restore places the WAL and SHM
sidecars before the main database file. A publication with an incomplete or
changed backup never overwrites an intact destination; it stops and preserves
the journal, backup, stage, and destination for an operator.

Every bound host method now validates its calling page. Attachment and window
methods reject calls without an application page, and tray resize and hide
accept only the tray flyout page. The renderer can call `attachments.cleanup`
through the same narrow bridge as Electron.

The local macOS arm64 package passed the packaged WebView smoke test and an
Electron-compatible SQLite upgrade and rollback with temporary data. The
test verifies task completion from the tray with the main window closed,
attachment bytes and cleanup, caller guards, device ID, preferences and
pending sync commands. It also covers opening a task from the tray, the
renderer's export download and import file primitives, a forced quit followed
by a restart on the same profile, attachment path validation, theme and
language switching, keyboard shortcuts, and file and card drag and drop. The
check passes on a fresh profile and against a copy of the app extracted from
the DMG.

The workspace service has Go coverage for batch atomicity and retry, event
bursts against a blocked subscriber, sync failure, retry, and offline writes,
bulk writes across a reopen, and rejection of unknown methods.

The attachment store has Go coverage for the chunk limit, the cumulative
250 MB upload limit, the 25 MB preview limit, oversized copy sources, empty
uploads, and invalid file names.

Measured on this machine: `Moss.app` 39.8 MB, DMG 16.4 MB, and 1.3–1.6 s from
launch to the end of the full desktop smoke on a migrated profile.

The Electron rollback path was rehearsed end to end: `npm run pack:electron`
builds the compatibility app, `--rollback-to-electron` publishes the MyGo data
back, and the packaged Electron app then opens that profile with no errors,
the same device ID, all tasks, and a `device-state.restore.json` carrying the
device preferences.

Windows amd64 and Linux amd64 compile. Linux packaging produced a Debian
package and compressed archive. Windows and Linux acceptance is deferred.
The macOS package is ad hoc signed. Developer ID signing, notarization and
rollout remain open.
