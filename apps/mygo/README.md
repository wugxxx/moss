# Moss on MyGo

The MyGo desktop app uses the same Vite renderer and TypeScript workspace
rules as Electron. A private Goja runtime owns the SQLite workspace for both
the main window and the tray. The Go host manages attachments and native
window and tray behavior.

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

Set `MOSS_MYGO_DATA_DIR` and `MOSS_ELECTRON_USER_DATA` to absolute paths
when testing with disposable profiles. To exercise the packaged WebViews,
use two new temporary directories, clear `MOSS_SYNC_URL`, and set
`MOSS_MYGO_SMOKE=1` when invoking the executable inside the app bundle.
The check creates a project and task, round-trips attachment bytes, closes
the main window, completes the task from the tray, and verifies the main
window sees the commit.

Quit Electron before opening the MyGo release for the first time. It checks
the standard Moss profile location. Set `MOSS_ELECTRON_USER_DATA` explicitly
for a custom profile. MyGo stores its own copy under `Moss MyGo` in the OS
user configuration directory. Migration verifies SQLite and attachment
contents and retains backups under `profile-backups`.

For rollback, fully quit both apps, then run the MyGo executable with
`--rollback-to-electron` and reopen Electron. The rollback copies the latest
workspace and attachments back and stops if Electron data has changed since
the handoff. Device preferences travel through a file exported by the
Electron compatibility build. Open that build once before migrating
preferences stored by an older Electron release.

Build the Electron compatibility package with `npm run dist:electron`.
The macOS package uses ad hoc signing for local and CI validation.

For external macOS distribution, pass `-sign "$MOSS_SIGNING_IDENTITY"` to
`npm run build:mygo --` using a Developer ID Application identity from the
local keychain. Configure `macos.notarize.keychainProfile` in `mygo.json`
with the name of the notarytool keychain profile to submit and staple the DMG
during the build. Verify the signed and notarized package on a separate Mac
before distribution.
