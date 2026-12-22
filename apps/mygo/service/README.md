# Embedded workspace service

`workspace.ts` is bundled with the root esbuild install:

```sh
cd apps/mygo
node service/build.mjs
```

The output, `service/dist/workspace.js`, is embedded by `workspace_bundle.go`.
The bundle expects `globalThis.__mossWorkspaceHost` to exist before evaluation.
It exposes `__mossWorkspaceRequest`, `__mossWorkspaceClose`, and
`__mossWorkspaceBundle` for the Go runtime.

The Go adapter in `workspace.go` provides:

```go
workspace, err := NewWorkspace(path, WorkspaceOptions{SyncBaseURL: "https://sync.example"})
response, err := workspace.Request("initialize", nil)
unsubscribe := workspace.Subscribe(func(event WorkspaceEvent) {
  // event.Name == "workspace:changed"; event.JSON is the serialized state event.
})
err = workspace.Close(ctx)
```

`Request` returns the TS service's JSON-safe `{ok,result}` or `{ok,error}`
response unchanged. Callers should not expose raw SQL or filesystem access.
