package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func requestWireContext[T any](t *testing.T, ctx context.Context, workspace *Workspace, method string, params any) T {
	t.Helper()
	response, err := workspace.RequestContext(ctx, method, params)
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

func executeCommandContext(t *testing.T, ctx context.Context, workspace *Workspace, command map[string]any) commandResult {
	t.Helper()
	state := requestWireContext[executeState](t, ctx, workspace, "execute", command)
	if !state.Result.OK {
		t.Fatalf("command failed: %#v", state.Result.Error)
	}
	return state.Result
}

func openWorkspaceDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open workspace database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close workspace database: %v", err)
		}
	})
	return db
}

func countDatabaseRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	if err := db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return count
}

func TestWorkspaceExecuteBatchAtomicityAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "atomic-batch.sqlite3")
	workspace := newTestWorkspace(t, path)
	requestWire[serviceState](t, workspace, "initialize", nil)

	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Atomic project",
	}))
	projectID := project.Affected.IDs[0]
	firstTask := executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Atomic baseline",
	}))
	firstTaskID := firstTask.Affected.IDs[0]
	secondTask := executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Second baseline",
	}))
	secondTaskID := secondTask.Affected.IDs[0]

	before := requestWire[serviceState](t, workspace, "snapshot", nil)
	pendingBefore := before.SyncStatus.Pending
	db := openWorkspaceDatabase(t, path)
	outboxBefore := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sync_outbox WHERE workspace_id = ?", "local")

	firstCommand := workspaceCommand("task.patch", firstTaskID, map[string]any{
		"patch": map[string]any{"title": "Must roll back"},
	})
	failingCommand := workspaceCommand("task.patch", "missing-task", map[string]any{
		"patch": map[string]any{"title": "Missing"},
	})
	firstCommandID := firstCommand["clientCommandId"].(string)
	failingCommandID := failingCommand["clientCommandId"].(string)

	batch := requestWire[batchState](t, workspace, "executeBatch", []map[string]any{firstCommand, failingCommand})
	if len(batch.Results) != 2 {
		t.Fatalf("batch result count = %d, want 2", len(batch.Results))
	}
	if !batch.Results[0].OK {
		t.Fatalf("first batch command failed: %#v", batch.Results[0].Error)
	}
	if batch.Results[1].OK || batch.Results[1].Error == nil {
		t.Fatalf("second batch command should fail with an error: %#v", batch.Results[1])
	}

	afterFailure := requestWire[serviceState](t, workspace, "snapshot", nil)
	if !reflect.DeepEqual(before.Snapshot, afterFailure.Snapshot) {
		t.Fatalf("failed batch changed the snapshot\nbefore: %#v\nafter:  %#v", before.Snapshot, afterFailure.Snapshot)
	}
	if afterFailure.SyncStatus.Pending != pendingBefore {
		t.Fatalf("failed batch changed pending outbox: got %d, want %d", afterFailure.SyncStatus.Pending, pendingBefore)
	}

	var storedData string
	if err := db.QueryRow("SELECT data FROM tasks WHERE id = ?", firstTaskID).Scan(&storedData); err != nil {
		t.Fatalf("read first task row: %v", err)
	}
	var storedTask struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(storedData), &storedTask); err != nil {
		t.Fatalf("decode first task row: %v", err)
	}
	if storedTask.Title != "Atomic baseline" {
		t.Fatalf("failed batch changed the database title to %q", storedTask.Title)
	}

	outboxAfter := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sync_outbox WHERE workspace_id = ?", "local")
	if outboxAfter != outboxBefore {
		t.Fatalf("failed batch left outbox rows: got %d, want %d", outboxAfter, outboxBefore)
	}
	for _, commandID := range []string{firstCommandID, failingCommandID} {
		if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sync_outbox WHERE workspace_id = ? AND client_command_id = ?", "local", commandID); count != 0 {
			t.Fatalf("failed batch left an outbox row for %s", commandID)
		}
		if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM processed_commands WHERE workspace_id = ? AND client_command_id = ?", "local", commandID); count != 0 {
			t.Fatalf("failed batch left a processed command for %s", commandID)
		}
	}

	retryFirst := firstCommand
	retrySecond := workspaceCommand("task.patch", secondTaskID, map[string]any{
		"patch": map[string]any{"title": "Second retry applied"},
	})
	retrySecond["clientCommandId"] = failingCommandID
	retry := requestWire[batchState](t, workspace, "executeBatch", []map[string]any{retryFirst, retrySecond})
	if len(retry.Results) != 2 || !retry.Results[0].OK || !retry.Results[1].OK {
		t.Fatalf("corrected batch retry did not succeed: %#v", retry.Results)
	}
	for _, commandID := range []string{firstCommandID, failingCommandID} {
		if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sync_outbox WHERE workspace_id = ? AND client_command_id = ?", "local", commandID); count != 1 {
			t.Fatalf("retried command %s has %d outbox rows, want 1", commandID, count)
		}
		if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM processed_commands WHERE workspace_id = ? AND client_command_id = ?", "local", commandID); count != 1 {
			t.Fatalf("retried command %s has %d processed rows, want 1", commandID, count)
		}
	}

	afterRetry := requestWire[serviceState](t, workspace, "snapshot", nil)
	if afterRetry.SyncStatus.Pending != pendingBefore+2 {
		t.Fatalf("successful retry pending = %d, want %d", afterRetry.SyncStatus.Pending, pendingBefore+2)
	}
	titleByID := make(map[string]string, len(afterRetry.Snapshot.Tasks))
	for _, task := range afterRetry.Snapshot.Tasks {
		titleByID[task.ID] = task.Title
	}
	if titleByID[firstTaskID] != "Must roll back" {
		t.Fatalf("retried first command title = %q, want %q", titleByID[firstTaskID], "Must roll back")
	}
	if titleByID[secondTaskID] != "Second retry applied" {
		t.Fatalf("retried second command title = %q, want %q", titleByID[secondTaskID], "Second retry applied")
	}
}

type changedEventWire struct {
	Type  string `json:"type"`
	State struct {
		Snapshot json.RawMessage `json:"snapshot"`
		Sequence int             `json:"sequence"`
	} `json:"state"`
}

func TestWorkspaceEventBurstBackpressureAndDrops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "event-burst.sqlite3")
	workspace := newTestWorkspace(t, path)
	requestWire[serviceState](t, workspace, "initialize", nil)
	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Event project",
	}))
	projectID := project.Affected.IDs[0]

	const writes = 300
	const maxQueuedEvents = 256

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseConsumer := func() {
		releaseOnce.Do(func() { close(release) })
	}
	defer releaseConsumer()

	events := make(chan WorkspaceEvent, writes+2)
	var startedOnce sync.Once
	unsubscribe := workspace.Subscribe(func(event WorkspaceEvent) {
		startedOnce.Do(func() { close(started) })
		<-release
		time.Sleep(time.Millisecond)
		events <- event
	})
	defer unsubscribe()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	writeStarted := time.Now()
	for index := 0; index < writes; index++ {
		executeCommandContext(t, ctx, workspace, workspaceCommand("task.create", "", map[string]any{
			"projectId": projectID,
			"title":     fmt.Sprintf("Event task %03d", index),
		}))
	}
	if elapsed := time.Since(writeStarted); elapsed >= 3*time.Minute {
		t.Fatalf("writes took %s while the subscriber was blocked", elapsed)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow subscriber never received an event")
	}
	releaseConsumer()

	var lastEvent changedEventWire
	var lastSequence int
	delivered := 0
	timeout := time.After(10 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Name != workspaceEventName {
				t.Fatalf("event name = %q, want %q", event.Name, workspaceEventName)
			}
			var decoded changedEventWire
			if err := json.Unmarshal(event.JSON, &decoded); err != nil {
				t.Fatalf("decode event %d: %v\n%s", delivered, err, event.JSON)
			}
			if decoded.Type != "changed" {
				t.Fatalf("event type = %q, want changed", decoded.Type)
			}
			if decoded.State.Sequence <= lastSequence {
				t.Fatalf("event sequence is not increasing: previous=%d current=%d", lastSequence, decoded.State.Sequence)
			}
			lastSequence = decoded.State.Sequence
			lastEvent = decoded
			delivered++

			var snapshot struct {
				Tasks []json.RawMessage `json:"tasks"`
			}
			if err := json.Unmarshal(decoded.State.Snapshot, &snapshot); err != nil {
				t.Fatalf("decode event snapshot: %v", err)
			}
			if len(snapshot.Tasks) == writes {
				goto drained
			}
		case <-timeout:
			t.Fatalf("timed out after %d events waiting for the final snapshot", delivered)
		}
	}

drained:
	if delivered > maxQueuedEvents+1 {
		t.Fatalf("delivered %d events, above the queue cap of %d plus one in flight", delivered, maxQueuedEvents+1)
	}
	if delivered >= writes {
		t.Fatalf("delivered %d events; expected the burst to exceed the queue cap and drop events", delivered)
	}
	if delivered < 200 {
		t.Fatalf("delivered only %d events, expected most of the burst to survive", delivered)
	}
	t.Logf("delivered %d of %d events with a blocked subscriber; maxQueuedEvents=%d", delivered, writes, maxQueuedEvents)

	type rawState struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	final := requestWireContext[rawState](t, ctx, workspace, "snapshot", nil)
	var eventSnapshot any
	if err := json.Unmarshal(lastEvent.State.Snapshot, &eventSnapshot); err != nil {
		t.Fatalf("decode final event snapshot: %v", err)
	}
	var finalSnapshot any
	if err := json.Unmarshal(final.Snapshot, &finalSnapshot); err != nil {
		t.Fatalf("decode final snapshot: %v", err)
	}
	if !reflect.DeepEqual(eventSnapshot, finalSnapshot) {
		t.Fatal("last event snapshot does not equal the final snapshot response")
	}
}

type syncPushEnvelope struct {
	ProtocolVersion int    `json:"protocolVersion"`
	WorkspaceID     string `json:"workspaceId"`
	DeviceID        string `json:"deviceId"`
	Cursor          int    `json:"cursor"`
	Commands        []struct {
		LocalSequence   int             `json:"localSequence"`
		ClientCommandID string          `json:"clientCommandId"`
		Command         json.RawMessage `json:"command"`
	} `json:"commands"`
}

func writeSyncJSON(t *testing.T, writer http.ResponseWriter, payload any) {
	t.Helper()
	writer.Header().Set("content-type", "application/json")
	if err := json.NewEncoder(writer).Encode(payload); err != nil {
		t.Errorf("encode sync response: %v", err)
	}
}

func TestWorkspaceSyncServerFailureRetry(t *testing.T) {
	var pushCalls atomic.Int32
	var pushesMu sync.Mutex
	var pushedCommandIDs [][]string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/sync/push":
			call := pushCalls.Add(1)
			var envelope syncPushEnvelope
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Errorf("decode push request: %v", err)
				http.Error(writer, "invalid request", http.StatusBadRequest)
				return
			}
			commandIDs := make([]string, 0, len(envelope.Commands))
			for _, command := range envelope.Commands {
				commandIDs = append(commandIDs, command.ClientCommandID)
			}
			pushesMu.Lock()
			pushedCommandIDs = append(pushedCommandIDs, commandIDs)
			pushesMu.Unlock()
			if call == 1 {
				writer.WriteHeader(http.StatusInternalServerError)
				_, _ = writer.Write([]byte("temporary server failure"))
				return
			}
			results := make([]map[string]any, 0, len(envelope.Commands))
			for index, command := range envelope.Commands {
				results = append(results, map[string]any{
					"clientCommandId": command.ClientCommandID,
					"localSequence":   command.LocalSequence,
					"status":          "accepted",
					"revision":        1,
					"serverSequence":  index + 1,
				})
			}
			writeSyncJSON(t, writer, map[string]any{
				"protocolVersion": 1,
				"results":         results,
				"cursor":          len(envelope.Commands),
			})
		case "/v1/sync/pull":
			after, _ := strconv.Atoi(request.URL.Query().Get("after"))
			writeSyncJSON(t, writer, map[string]any{
				"protocolVersion": 1,
				"cursor":          after,
				"hasMore":         false,
				"changes":         []any{},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sync-retry.sqlite3")
	workspace := newTestWorkspace(t, path, WorkspaceOptions{SyncBaseURL: server.URL, AutoSyncDelay: time.Hour})
	requestWire[serviceState](t, workspace, "initialize", nil)
	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Sync project",
	}))
	projectID := project.Affected.IDs[0]
	task := executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Sync me",
	}))
	taskID := task.Affected.IDs[0]

	failed := requestWire[serviceState](t, workspace, "sync", nil)
	if failed.SyncStatus.State != "error" && failed.SyncStatus.State != "offline" {
		t.Fatalf("sync state after HTTP 500 = %q, want error or offline", failed.SyncStatus.State)
	}
	if failed.SyncStatus.Pending == 0 {
		t.Fatal("sync failure left no pending outbox entries")
	}
	if !failed.SyncStatus.Configured {
		t.Fatal("sync status is not configured")
	}
	if calls := pushCalls.Load(); calls != 1 {
		t.Fatalf("push calls after first sync = %d, want 1", calls)
	}

	db := openWorkspaceDatabase(t, path)
	var retryAt string
	if err := db.QueryRow(
		"SELECT MAX(retry_at) FROM sync_outbox WHERE workspace_id = ? AND state = 'pending'",
		"local",
	).Scan(&retryAt); err != nil {
		t.Fatalf("read retry deadline: %v", err)
	}
	deadline, err := time.Parse(time.RFC3339Nano, retryAt)
	if err != nil {
		t.Fatalf("parse retry deadline %q: %v", retryAt, err)
	}
	if wait := time.Until(deadline); wait > 0 {
		time.Sleep(wait + 100*time.Millisecond)
	}

	retried := requestWire[serviceState](t, workspace, "retryFailed", nil)
	if calls := pushCalls.Load(); calls != 2 {
		t.Fatalf("push calls after retryFailed = %d, want 2", calls)
	}
	if retried.SyncStatus.State != "synced" {
		t.Fatalf("sync state after retryFailed = %q, want synced", retried.SyncStatus.State)
	}
	if retried.SyncStatus.Pending != 0 {
		t.Fatalf("pending after retryFailed = %d, want 0", retried.SyncStatus.Pending)
	}
	if len(retried.Snapshot.Tasks) != 1 || retried.Snapshot.Tasks[0].ID != taskID {
		t.Fatalf("retry changed local tasks: %#v", retried.Snapshot.Tasks)
	}

	pushesMu.Lock()
	defer pushesMu.Unlock()
	if len(pushedCommandIDs) != 2 {
		t.Fatalf("server recorded %d pushes, want 2", len(pushedCommandIDs))
	}
	if !reflect.DeepEqual(pushedCommandIDs[0], pushedCommandIDs[1]) {
		t.Fatalf("retry did not resend the same commands: first=%v retry=%v", pushedCommandIDs[0], pushedCommandIDs[1])
	}
}

func TestWorkspaceSyncOfflineThenWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.NotFound(writer, request)
	}))
	endpoint := server.URL
	server.Close()

	path := filepath.Join(t.TempDir(), "sync-offline.sqlite3")
	workspace := newTestWorkspace(t, path, WorkspaceOptions{SyncBaseURL: endpoint, AutoSyncDelay: time.Hour})
	requestWire[serviceState](t, workspace, "initialize", nil)
	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Offline project",
	}))
	projectID := project.Affected.IDs[0]
	executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Offline baseline",
	}))
	before := requestWire[serviceState](t, workspace, "snapshot", nil)

	failed := requestWire[serviceState](t, workspace, "sync", nil)
	if failed.SyncStatus.State != "offline" && failed.SyncStatus.State != "error" {
		t.Fatalf("sync state for an unreachable endpoint = %q, want offline or error", failed.SyncStatus.State)
	}
	if failed.SyncStatus.Pending == 0 {
		t.Fatal("offline sync left no pending outbox entries")
	}
	afterFailure := requestWire[serviceState](t, workspace, "snapshot", nil)
	if !reflect.DeepEqual(before.Snapshot, afterFailure.Snapshot) {
		t.Fatal("offline sync changed local data")
	}

	status := requestWire[syncStatus](t, workspace, "getSyncStatus", nil)
	if status.State != failed.SyncStatus.State || status.Pending == 0 || !status.Configured {
		t.Fatalf("getSyncStatus returned %#v after offline sync", status)
	}

	executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Written while offline",
	}))
	afterWrite := requestWire[serviceState](t, workspace, "snapshot", nil)
	if len(afterWrite.Snapshot.Tasks) != len(before.Snapshot.Tasks)+1 {
		t.Fatalf("task count after offline write = %d, want %d", len(afterWrite.Snapshot.Tasks), len(before.Snapshot.Tasks)+1)
	}
	found := false
	for _, task := range afterWrite.Snapshot.Tasks {
		if task.Title == "Written while offline" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("offline write was not present in the snapshot")
	}
}

func TestWorkspaceBulkWriteReopen(t *testing.T) {
	const taskCount = 500
	path := filepath.Join(t.TempDir(), "bulk-reopen.sqlite3")
	workspace := newTestWorkspace(t, path)
	requestWire[serviceState](t, workspace, "initialize", nil)
	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Bulk project",
	}))
	projectID := project.Affected.IDs[0]

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	for index := 0; index < taskCount; index++ {
		executeCommandContext(t, ctx, workspace, workspaceCommand("task.create", "", map[string]any{
			"projectId": projectID,
			"title":     fmt.Sprintf("Bulk task %03d", index),
		}))
	}
	cancel()

	before := requestWire[serviceState](t, workspace, "snapshot", nil)
	if len(before.Snapshot.Tasks) != taskCount {
		t.Fatalf("bulk task count = %d, want %d", len(before.Snapshot.Tasks), taskCount)
	}
	titleByID := make(map[string]string, taskCount)
	for _, task := range before.Snapshot.Tasks {
		titleByID[task.ID] = task.Title
	}
	pendingBeforeClose := before.SyncStatus.Pending
	if pendingBeforeClose != taskCount+1 {
		t.Fatalf("pending before close = %d, want %d", pendingBeforeClose, taskCount+1)
	}

	closeCtx, closeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := workspace.Close(closeCtx); err != nil {
		closeCancel()
		t.Fatalf("close workspace: %v", err)
	}
	closeCancel()

	reopened := newTestWorkspace(t, path)
	after := requestWire[serviceState](t, reopened, "initialize", nil)
	if len(after.Snapshot.Tasks) != taskCount {
		t.Fatalf("reopened task count = %d, want %d", len(after.Snapshot.Tasks), taskCount)
	}
	for _, task := range after.Snapshot.Tasks {
		if titleByID[task.ID] != task.Title {
			t.Fatalf("reopened task %s title = %q, want %q", task.ID, task.Title, titleByID[task.ID])
		}
	}
	if after.SyncStatus.Pending != pendingBeforeClose {
		t.Fatalf("pending after reopen = %d, want %d", after.SyncStatus.Pending, pendingBeforeClose)
	}

	db := openWorkspaceDatabase(t, path)
	if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM tasks WHERE workspace_id = ? AND deleted_at IS NULL", "local"); count != taskCount {
		t.Fatalf("database task count after reopen = %d, want %d", count, taskCount)
	}
	if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sync_outbox WHERE workspace_id = ? AND state = 'pending'", "local"); count != pendingBeforeClose {
		t.Fatalf("database pending outbox after reopen = %d, want %d", count, pendingBeforeClose)
	}
}

func TestWorkspaceUnknownMethodKeepsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unknown-method.sqlite3")
	workspace := newTestWorkspace(t, path)
	requestWire[serviceState](t, workspace, "initialize", nil)
	project := executeCommand(t, workspace, workspaceCommand("project.create", "", map[string]any{
		"name": "Whitelist project",
	}))
	projectID := project.Affected.IDs[0]
	executeCommand(t, workspace, workspaceCommand("task.create", "", map[string]any{
		"projectId": projectID,
		"title":     "Whitelist task",
	}))
	before := requestWire[serviceState](t, workspace, "snapshot", nil)

	response, err := workspace.Request("dropTable", nil)
	if err != nil {
		t.Fatalf("unknown method returned a transport error instead of a wire response: %v", err)
	}
	var wire wireResponse[json.RawMessage]
	if err := json.Unmarshal(response, &wire); err != nil {
		t.Fatalf("decode unknown method response: %v\n%s", err, response)
	}
	if wire.OK || wire.Error == nil || wire.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("unexpected unknown method response: %s", response)
	}

	after := requestWire[serviceState](t, workspace, "snapshot", nil)
	if !reflect.DeepEqual(before.Snapshot, after.Snapshot) {
		t.Fatal("unknown method changed the workspace snapshot")
	}

	db := openWorkspaceDatabase(t, path)
	for _, table := range []string{"workspaces", "tasks", "sync_outbox", "processed_commands"} {
		if count := countDatabaseRows(t, db, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table); count != 1 {
			t.Fatalf("table %s is missing after unknown method", table)
		}
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatalf("integrity check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity check = %q, want ok", integrity)
	}
}
