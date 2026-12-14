package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type wireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type wireResponse[T any] struct {
	OK     bool       `json:"ok"`
	Result T          `json:"result"`
	Error  *wireError `json:"error"`
}

type workspaceSnapshot struct {
	Ws struct {
		Name string `json:"name"`
	} `json:"ws"`
	Members []struct {
		ID string `json:"id"`
	} `json:"members"`
	Projects []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"projects"`
	Tasks []struct {
		ID       string `json:"id"`
		Project  string `json:"project"`
		Title    string `json:"title"`
		Status   string `json:"status"`
		Revision int    `json:"revision"`
	} `json:"tasks"`
	Labels []struct {
		ID string `json:"id"`
	} `json:"labels"`
	Events []struct {
		ID string `json:"id"`
	} `json:"events"`
}

type commandResult struct {
	OK       bool   `json:"ok"`
	Command  string `json:"commandId"`
	Revision int    `json:"revision"`
	Affected struct {
		Type string   `json:"type"`
		IDs  []string `json:"ids"`
	} `json:"affected"`
	Error *wireError `json:"error"`
}

type syncStatus struct {
	State      string `json:"state"`
	Pending    int    `json:"pending"`
	Configured bool   `json:"configured"`
}

type serviceState struct {
	Snapshot   workspaceSnapshot `json:"snapshot"`
	SyncStatus syncStatus        `json:"syncStatus"`
	Sequence   int               `json:"sequence"`
}

type executeState struct {
	serviceState
	Result commandResult   `json:"result"`
	Change json.RawMessage `json:"change"`
}

type batchState struct {
	serviceState
	Results []commandResult `json:"results"`
}

var testCommandSequence atomic.Uint64

func workspaceCommand(kind, entityID string, payload map[string]any) map[string]any {
	command := map[string]any{
		"workspaceId":     "local",
		"deviceId":        "workspace-test",
		"actorId":         "m1",
		"clientCommandId": fmt.Sprintf("workspace-test-%d", testCommandSequence.Add(1)),
		"createdAt":       time.Now().UTC().Format(time.RFC3339Nano),
		"type":            kind,
		"payload":         payload,
	}
	if entityID != "" {
		command["entityId"] = entityID
	}
	return command
}

func requestWire[T any](t *testing.T, workspace *Workspace, method string, params any) T {
	t.Helper()
	response, err := workspace.Request(method, params)
	if err != nil {
		t.Fatalf("request %s: %v", method, err)
	}
	var wire wireResponse[T]
	if err := json.Unmarshal(response, &wire); err != nil {
		t.Fatalf("decode %s response: %v\n%s", method, err, response)
	}
	if !wire.OK {
		t.Fatalf("request %s failed: %#v", method, wire.Error)
	}
	return wire.Result
}

func newTestWorkspace(t *testing.T, path string, options ...WorkspaceOptions) *Workspace {
	t.Helper()
	workspace, err := NewWorkspace(path, options...)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := workspace.Close(ctx); err != nil {
			t.Errorf("close workspace: %v", err)
		}
	})
	return workspace
}

func executeCommand(t *testing.T, workspace *Workspace, command map[string]any) commandResult {
	t.Helper()
	state := requestWire[executeState](t, workspace, "execute", command)
	if !state.Result.OK {
		t.Fatalf("command failed: %#v", state.Result.Error)
	}
	return state.Result
}

func TestWorkspaceSeedCRUDAndEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace with spaces.sqlite3")
	workspace := newTestWorkspace(t, path)
	events := make(chan WorkspaceEvent, 8)
	unsubscribe := workspace.Subscribe(func(event WorkspaceEvent) { events <- event })
	defer unsubscribe()

	state := requestWire[serviceState](t, workspace, "initialize", nil)
	if state.Snapshot.Ws.Name != "Moss" || len(state.Snapshot.Members) != 1 {
		t.Fatalf("unexpected seed: %#v", state.Snapshot)
	}
	if len(state.Snapshot.Projects) != 0 || len(state.Snapshot.Tasks) != 0 {
		t.Fatalf("new workspace is not empty: projects=%d tasks=%d", len(state.Snapshot.Projects), len(state.Snapshot.Tasks))
	}

	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Production adapter",
	}))
	if project.Affected.Type != "project" || len(project.Affected.IDs) != 1 {
		t.Fatalf("unexpected project result: %#v", project)
	}
	projectID := project.Affected.IDs[0]

	task := executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Verify Goja workspace",
	}))
	if task.Affected.Type != "task" || len(task.Affected.IDs) != 1 {
		t.Fatalf("unexpected task result: %#v", task)
	}
	taskID := task.Affected.IDs[0]

	patched := executeCommand(t, workspace, workspaceCommand("task.patch", taskID, map[string]any{
		"patch": map[string]any{"title": "Verify durable Goja workspace", "status": "done"},
	}))
	if !patched.OK {
		t.Fatalf("patch failed: %#v", patched.Error)
	}

	state = requestWire[serviceState](t, workspace, "snapshot", nil)
	if len(state.Snapshot.Tasks) != 1 {
		t.Fatalf("task count = %d, want 1", len(state.Snapshot.Tasks))
	}
	if task := state.Snapshot.Tasks[0]; task.Title != "Verify durable Goja workspace" || task.Status != "done" || task.Revision != 1 {
		t.Fatalf("unexpected task after patch: %#v", task)
	}
	if state.SyncStatus.Pending != 3 {
		t.Fatalf("pending outbox = %d, want 3", state.SyncStatus.Pending)
	}

	batch := requestWire[batchState](t, workspace, "executeBatch", []map[string]any{
		workspaceCommand("task.patch", taskID, map[string]any{"patch": map[string]any{"title": "Must roll back"}}),
		workspaceCommand("task.patch", "missing-task", map[string]any{"patch": map[string]any{"title": "Missing"}}),
	})
	if len(batch.Results) != 2 || !batch.Results[0].OK || batch.Results[1].OK {
		t.Fatalf("unexpected failed batch: %#v", batch.Results)
	}
	state = requestWire[serviceState](t, workspace, "snapshot", nil)
	if state.Snapshot.Tasks[0].Title != "Verify durable Goja workspace" {
		t.Fatalf("failed batch was not rolled back: %q", state.Snapshot.Tasks[0].Title)
	}
	if state.SyncStatus.Pending != 3 {
		t.Fatalf("failed batch changed outbox: pending=%d", state.SyncStatus.Pending)
	}

	invalid, err := workspace.Request("raw.sql", map[string]any{"sql": "SELECT 1"})
	if err != nil {
		t.Fatalf("invalid method should return a wire error, got transport error: %v", err)
	}
	var invalidWire wireResponse[json.RawMessage]
	if err := json.Unmarshal(invalid, &invalidWire); err != nil {
		t.Fatalf("decode invalid response: %v", err)
	}
	if invalidWire.OK || invalidWire.Error == nil || invalidWire.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("unexpected invalid response: %s", invalid)
	}

	select {
	case event := <-events:
		if event.Name != workspaceEventName {
			t.Fatalf("event name = %q, want %q", event.Name, workspaceEventName)
		}
		var changed struct {
			Type  string `json:"type"`
			State struct {
				Sequence int `json:"sequence"`
			} `json:"state"`
		}
		if err := json.Unmarshal(event.JSON, &changed); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if changed.Type != "changed" || changed.State.Sequence < 1 {
			t.Fatalf("unexpected event payload: %s", event.JSON)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for workspace event")
	}

	removed := executeCommand(t, workspace, workspaceCommand("task.delete", taskID, map[string]any{}))
	if removed.Affected.IDs[0] != taskID {
		t.Fatalf("unexpected delete result: %#v", removed)
	}
}

func TestWorkspacePersistsAcrossReopenAndOutbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "durable with spaces.sqlite3")
	first := newTestWorkspace(t, path)
	requestWire[serviceState](t, first, "initialize", nil)

	project := executeCommand(t, first, workspaceCommand("project.create", "", map[string]any{"name": "Durable project"}))
	projectID := project.Affected.IDs[0]
	task := executeCommand(t, first, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Reopen me",
	}))
	taskID := task.Affected.IDs[0]
	executeCommand(t, first, workspaceCommand("task.patch", taskID, map[string]any{
		"patch": map[string]any{"title": "Reopened title", "status": "done"},
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := first.Close(ctx); err != nil {
		cancel()
		t.Fatalf("close first workspace: %v", err)
	}
	cancel()

	second := newTestWorkspace(t, path)
	state := requestWire[serviceState](t, second, "initialize", nil)
	if len(state.Snapshot.Tasks) != 1 {
		t.Fatalf("task count after reopen = %d, want 1", len(state.Snapshot.Tasks))
	}
	if reopened := state.Snapshot.Tasks[0]; reopened.Title != "Reopened title" || reopened.Status != "done" {
		t.Fatalf("task did not persist: %#v", reopened)
	}
	if state.SyncStatus.Pending != 3 {
		t.Fatalf("pending after reopen = %d, want 3", state.SyncStatus.Pending)
	}

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open outbox database: %v", err)
	}
	defer db.Close()
	var outboxCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM sync_outbox").Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 3 {
		t.Fatalf("outbox count = %d, want 3", outboxCount)
	}
	var processedCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM processed_commands").Scan(&processedCount); err != nil {
		t.Fatalf("count processed commands: %v", err)
	}
	if processedCount != 3 {
		t.Fatalf("processed command count = %d, want 3", processedCount)
	}
}

func TestWorkspaceConcurrentClients(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.sqlite3")
	setup := newTestWorkspace(t, path)
	requestWire[serviceState](t, setup, "initialize", nil)
	project := executeCommand(t, setup, workspaceCommand("project.create", "", map[string]any{"name": "Concurrent project"}))
	projectID := project.Affected.IDs[0]
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := setup.Close(ctx); err != nil {
		cancel()
		t.Fatalf("close setup workspace: %v", err)
	}
	cancel()

	first := newTestWorkspace(t, path)
	second := newTestWorkspace(t, path)
	requestWire[serviceState](t, first, "initialize", nil)
	requestWire[serviceState](t, second, "initialize", nil)

	const writes = 8
	start := make(chan struct{})
	var wait sync.WaitGroup
	errors := make(chan error, writes)
	for index := 0; index < writes; index++ {
		workspace := first
		if index%2 == 1 {
			workspace = second
		}
		wait.Add(1)
		go func(index int, workspace *Workspace) {
			defer wait.Done()
			<-start
			response, err := workspace.Request("execute", workspaceCommand("task.create", "", map[string]any{
				"projectId": projectID,
				"title":     fmt.Sprintf("Concurrent task %d", index),
			}))
			if err != nil {
				errors <- err
				return
			}
			var wire wireResponse[executeState]
			if err := json.Unmarshal(response, &wire); err != nil {
				errors <- err
				return
			}
			if !wire.OK || !wire.Result.Result.OK {
				errors <- fmt.Errorf("command %d failed: %s", index, response)
			}
		}(index, workspace)
	}
	close(start)
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}

	state := requestWire[serviceState](t, first, "snapshot", nil)
	if len(state.Snapshot.Tasks) != writes {
		t.Fatalf("concurrent task count = %d, want %d", len(state.Snapshot.Tasks), writes)
	}
	if state.SyncStatus.Pending != writes+1 {
		t.Fatalf("concurrent pending = %d, want %d", state.SyncStatus.Pending, writes+1)
	}
}

func TestWorkspaceSyncConfigurationUsesEmbeddedFetch(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path != "/v1/sync/pull" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("content-type", "application/json")
		_, _ = writer.Write([]byte(`{"protocolVersion":1,"cursor":0,"hasMore":false,"changes":[]}`))
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sync.sqlite3")
	workspace := newTestWorkspace(t, path, WorkspaceOptions{SyncBaseURL: server.URL, AutoSyncDelay: time.Millisecond})
	requestWire[serviceState](t, workspace, "initialize", nil)
	state := requestWire[serviceState](t, workspace, "sync", nil)
	status := state.SyncStatus
	if !status.Configured || status.State != "synced" || status.Pending != 0 {
		t.Fatalf("unexpected sync status: %#v", status)
	}
	if requests.Load() == 0 {
		t.Fatal("sync did not reach the configured HTTP endpoint")
	}
}

func TestWorkspaceCloseRejectsRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "close.sqlite3")
	workspace, err := NewWorkspace(path)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := workspace.Close(ctx); err != nil {
		cancel()
		t.Fatalf("close workspace: %v", err)
	}
	cancel()
	if _, err := workspace.Request("snapshot", nil); err != ErrWorkspaceClosed {
		t.Fatalf("request after close error = %v, want %v", err, ErrWorkspaceClosed)
	}
}
