# Moss on MyGo

The MyGo desktop app is the only desktop host. It uses the Vite renderer and
shared TypeScript workspace packages. A private Goja runtime owns the SQLite
workspace for both the main window and the tray. The Go host manages
attachments and native window and tray behavior.

## Build and test

From the repository root, with Node 24 or later and Go 1.27.3:

```sh
npm ci
npm run test:mygo
npm run build:mygo -- -platform darwin/arm64
npm run smoke:mygo
```

The build pins MyGo 0.7.4 through Go's tool directive. The macOS build writes
the app bundle and DMG under `apps/mygo/build/darwin-arm64/`. Development uses
`npm run dev:mygo`. The app uses `MOSS_SYNC_URL` to enable the existing HTTP
sync protocol.

## Profile and desktop smoke checks

Set `MOSS_MYGO_DATA_DIR` and `MOSS_LEGACY_USER_DATA` to absolute paths when
testing with disposable profiles. To exercise the packaged WebViews, use two
new temporary directories, clear `MOSS_SYNC_URL`, and set `MOSS_MYGO_SMOKE=1`
when invoking the executable inside the app bundle. The check creates a
project and task, round-trips attachment bytes, closes the main window,
completes the task from the tray, and verifies the main window sees the
commit.

MyGo stores its data under `Moss MyGo` in the OS user configuration directory.
On first launch it can import an existing legacy Moss profile from the
standard user configuration directory. Import verifies SQLite and attachment
contents, retains backups under `profile-backups`, and is one-way only.
`MOSS_LEGACY_USER_DATA` overrides the legacy location for isolated testing.

The macOS package uses ad-hoc signing for local and internal distribution.
Other Macs require approval in System Settings > Privacy & Security before
the first launch.
