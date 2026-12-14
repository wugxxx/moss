package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/eventloop"
)

const workspaceEventName = "workspace:changed"

var (
	// ErrWorkspaceClosed is returned once workspace shutdown has started.
	ErrWorkspaceClosed = errors.New("workspace is closed")
)

// WorkspaceOptions configures the long-lived local workspace runtime.
type WorkspaceOptions struct {
	// SyncBaseURL enables the existing HTTP sync runner when non-empty.
	SyncBaseURL string
	// AutoSyncDelay controls the debounce before a committed command syncs.
	AutoSyncDelay time.Duration
}

// WorkspaceEvent is a serialized workspace:changed event. JSON is the complete
// event payload emitted by the TypeScript workspace service.
type WorkspaceEvent struct {
	Name string
	JSON []byte
}

type workspaceRequestResult struct {
	payload []byte
	err     error
}

// Workspace owns one private Goja runtime, one synchronous SQLite connection,
// and one TypeScript workspace service. The renderer only sees validated
// business methods and serialized change events.
type Workspace struct {
	path    string
	options WorkspaceOptions
	sqlite  *sqlitePort
	db      *sql.DB
	loop    *eventloop.EventLoop

	stateMu sync.Mutex
	closing bool

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error

	eventMu      sync.Mutex
	eventCond    *sync.Cond
	eventsClosed bool
	events       []WorkspaceEvent
	subscribers  map[uint64]func(WorkspaceEvent)
	nextSub      uint64
}

// NewWorkspace opens path, applies the TS migrations, seeds an empty workspace,
// and starts the embedded Goja service. The returned Workspace is safe for
// concurrent callers; requests are serialized by the service runtime.
func NewWorkspace(path string, options ...WorkspaceOptions) (*Workspace, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("workspace path is required")
	}
	var opts WorkspaceOptions
	if len(options) > 1 {
		return nil, errors.New("NewWorkspace accepts at most one WorkspaceOptions value")
	}
	if len(options) == 1 {
		opts = options[0]
	}
	if opts.SyncBaseURL != "" {
		parsed, err := url.Parse(opts.SyncBaseURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("workspace sync URL must be an absolute HTTP(S) URL: %q", opts.SyncBaseURL)
		}
	}
	if opts.AutoSyncDelay == 0 {
		opts.AutoSyncDelay = time.Second
	}

	db, port, err := openSQLiteWorkspace(path)
	if err != nil {
		return nil, err
	}
	workspace := &Workspace{
		path:        path,
		options:     opts,
		sqlite:      port,
		db:          db,
		closeDone:   make(chan struct{}),
		subscribers: make(map[uint64]func(WorkspaceEvent)),
	}
	workspace.eventCond = sync.NewCond(&workspace.eventMu)
	workspace.loop = eventloop.NewEventLoop(eventloop.EnableConsole(false))

	initialized := make(chan error, 1)
	if !workspace.loop.RunOnLoop(func(vm *goja.Runtime) {
		initialized <- workspace.initializeRuntime(vm)
	}) {
		workspace.cleanupTransport()
		return nil, errors.New("workspace runtime could not be initialized")
	}
	workspace.loop.Start()
	if err := <-initialized; err != nil {
		workspace.loop.Terminate()
		workspace.cleanupTransport()
		return nil, fmt.Errorf("initialize workspace runtime: %w", err)
	}
	go workspace.dispatchEvents()
	return workspace, nil
}

// Path returns the SQLite database path owned by this workspace.
func (w *Workspace) Path() string {
	return w.path
}

// Request forwards one WorkspaceServiceMethod and returns the JSON-safe
// {ok,result} or {ok,error} response unchanged.
func (w *Workspace) Request(method string, params any) (json.RawMessage, error) {
	return w.RequestContext(context.Background(), method, params)
}

// RequestContext is Request with cancellation for the caller's wait. The
// service request itself runs to completion on the private event loop.
func (w *Workspace) RequestContext(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	w.stateMu.Lock()
	closing := w.closing
	w.stateMu.Unlock()
	if closing {
		return nil, ErrWorkspaceClosed
	}
	if strings.TrimSpace(method) == "" {
		return nil, errors.New("workspace method is required")
	}
	paramsJSON, err := marshalWorkspaceParams(params)
	if err != nil {
		return nil, err
	}

	result := make(chan workspaceRequestResult, 1)
	if !w.loop.RunOnLoop(func(vm *goja.Runtime) {
		request, ok := goja.AssertFunction(vm.Get("__mossWorkspaceRequest"))
		if !ok {
			result <- workspaceRequestResult{err: errors.New("workspace request bridge is unavailable")}
			return
		}
		done := func(success bool, payload string) {
			if success {
				result <- workspaceRequestResult{payload: []byte(payload)}
			} else {
				result <- workspaceRequestResult{err: errors.New(payload)}
			}
		}
		if _, err := request(goja.Undefined(), vm.ToValue(method), vm.ToValue(string(paramsJSON)), vm.ToValue(done)); err != nil {
			result <- workspaceRequestResult{err: err}
		}
	}) {
		return nil, ErrWorkspaceClosed
	}

	select {
	case response := <-result:
		if response.err != nil {
			return nil, response.err
		}
		if !json.Valid(response.payload) {
			return nil, errors.New("workspace returned invalid JSON")
		}
		return json.RawMessage(response.payload), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.closeDone:
		return nil, ErrWorkspaceClosed
	}
}

// Subscribe receives serialized workspace:changed events. Delivery happens on
// a dedicated goroutine so user callbacks cannot re-enter the Goja event loop.
func (w *Workspace) Subscribe(listener func(WorkspaceEvent)) (unsubscribe func()) {
	if listener == nil {
		return func() {}
	}
	w.eventMu.Lock()
	if w.eventsClosed {
		w.eventMu.Unlock()
		return func() {}
	}
	id := w.nextSub
	w.nextSub++
	w.subscribers[id] = listener
	w.eventMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			w.eventMu.Lock()
			delete(w.subscribers, id)
			w.eventMu.Unlock()
		})
	}
}

// Close stops the service, event loop, SQLite connection, and event delivery.
// It is idempotent and waits for the caller's context.
func (w *Workspace) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	w.closeOnce.Do(func() {
		go func() {
			w.closeErr = w.shutdown()
			close(w.closeDone)
		}()
	})
	select {
	case <-w.closeDone:
		return w.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Workspace) shutdown() error {
	w.stateMu.Lock()
	w.closing = true
	w.stateMu.Unlock()

	closeErr := w.closeService()
	w.loop.Terminate()
	w.cleanupTransport()

	w.eventMu.Lock()
	w.eventsClosed = true
	w.eventCond.Broadcast()
	w.eventMu.Unlock()

	if closeErr != nil {
		return fmt.Errorf("close workspace service: %w", closeErr)
	}
	return nil
}

func (w *Workspace) closeService() error {
	result := make(chan error, 1)
	if !w.loop.RunOnLoop(func(vm *goja.Runtime) {
		closeFn, ok := goja.AssertFunction(vm.Get("__mossWorkspaceClose"))
		if !ok {
			result <- errors.New("workspace close bridge is unavailable")
			return
		}
		done := func(success bool, message string) {
			if success {
				result <- nil
				return
			}
			result <- errors.New(message)
		}
		if _, err := closeFn(goja.Undefined(), vm.ToValue(done)); err != nil {
			result <- err
		}
	}) {
		return ErrWorkspaceClosed
	}
	return <-result
}

func (w *Workspace) cleanupTransport() {
	if w.sqlite != nil {
		w.sqlite.close()
		w.sqlite = nil
	}
	if w.db != nil {
		_ = w.db.Close()
		w.db = nil
	}
}

func (w *Workspace) initializeRuntime(vm *goja.Runtime) error {
	host := vm.NewObject()
	if err := host.Set("sqlite", w.sqlite.jsObject(vm)); err != nil {
		return err
	}
	if err := host.Set("syncBaseUrl", w.options.SyncBaseURL); err != nil {
		return err
	}
	if err := host.Set("autoSyncDelayMs", w.options.AutoSyncDelay.Milliseconds()); err != nil {
		return err
	}
	if err := host.Set("emit", func(payload string) {
		w.enqueueEvent(payload)
	}); err != nil {
		return err
	}
	if err := host.Set("log", func(level, message string) {
		log.Printf("workspace [%s] %s", level, message)
	}); err != nil {
		return err
	}
	if err := host.Set("fetch", w.hostFetch); err != nil {
		return err
	}
	if err := host.Set("randomUUID", func() string {
		value, err := randomUUID()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return value
	}); err != nil {
		return err
	}
	if err := host.Set("randomHex", func(length int) string {
		value, err := randomHex(length)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return value
	}); err != nil {
		return err
	}
	if err := vm.Set("__mossWorkspaceHost", host); err != nil {
		return err
	}
	if _, err := vm.RunString(workspacePolyfills); err != nil {
		return err
	}
	if _, err := vm.RunString(workspaceBundle); err != nil {
		return err
	}
	if _, ok := goja.AssertFunction(vm.Get("__mossWorkspaceRequest")); !ok {
		return errors.New("workspace bundle did not install its request bridge")
	}
	return nil
}

func (w *Workspace) enqueueEvent(payload string) {
	if !json.Valid([]byte(payload)) {
		log.Printf("workspace ignored invalid event JSON")
		return
	}
	event := WorkspaceEvent{Name: workspaceEventName, JSON: []byte(payload)}
	w.eventMu.Lock()
	if !w.eventsClosed {
		const maxQueuedEvents = 256
		if len(w.events) >= maxQueuedEvents {
			copy(w.events, w.events[len(w.events)-maxQueuedEvents+1:])
			w.events = w.events[:maxQueuedEvents-1]
		}
		w.events = append(w.events, event)
		w.eventCond.Signal()
	}
	w.eventMu.Unlock()
}

func (w *Workspace) dispatchEvents() {
	for {
		w.eventMu.Lock()
		for len(w.events) == 0 && !w.eventsClosed {
			w.eventCond.Wait()
		}
		if len(w.events) == 0 && w.eventsClosed {
			w.eventMu.Unlock()
			return
		}
		event := w.events[0]
		copy(w.events, w.events[1:])
		w.events = w.events[:len(w.events)-1]
		listeners := make([]func(WorkspaceEvent), 0, len(w.subscribers))
		for _, listener := range w.subscribers {
			listeners = append(listeners, listener)
		}
		w.eventMu.Unlock()

		for _, listener := range listeners {
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						log.Printf("workspace event listener panicked: %v", recovered)
					}
				}()
				listener(event)
			}()
		}
	}
}

func marshalWorkspaceParams(params any) ([]byte, error) {
	if params == nil {
		return []byte("null"), nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		if !json.Valid(raw) {
			return nil, errors.New("workspace params contain invalid JSON")
		}
		return raw, nil
	}
	value, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal workspace params: %w", err)
	}
	return value, nil
}

func openSQLiteWorkspace(path string) (*sql.DB, *sqlitePort, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, nil, fmt.Errorf("create workspace directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, nil, fmt.Errorf("open workspace database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("open workspace connection: %w", err)
	}
	port := &sqlitePort{conn: conn, statements: make(map[string]*sql.Stmt)}
	for _, pragma := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
	} {
		if err := port.exec(pragma); err != nil {
			port.close()
			_ = db.Close()
			return nil, nil, fmt.Errorf("prepare workspace connection: %w", err)
		}
	}
	return db, port, nil
}

func (w *Workspace) hostFetch(call goja.FunctionCall) goja.Value {
	endpoint := call.Argument(0).String()
	initJSON := call.Argument(1).String()
	callback, ok := goja.AssertFunction(call.Argument(2))
	if !ok {
		panic("workspace fetch callback is not a function")
	}
	var init struct {
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	if err := json.Unmarshal([]byte(initJSON), &init); err != nil {
		w.completeFetch(callback, fmt.Sprintf("invalid fetch request: %v", err), "")
		return goja.Undefined()
	}

	go func() {
		response, err := performWorkspaceFetch(endpoint, init.Method, init.Headers, init.Body)
		if err != nil {
			w.completeFetch(callback, err.Error(), "")
			return
		}
		encoded, err := json.Marshal(response)
		if err != nil {
			w.completeFetch(callback, err.Error(), "")
			return
		}
		w.completeFetch(callback, "", string(encoded))
	}()
	return goja.Undefined()
}

type workspaceHTTPResponse struct {
	OK         bool              `json:"ok"`
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
}

func performWorkspaceFetch(endpoint, method string, headers map[string]string, body string) (workspaceHTTPResponse, error) {
	if method == "" {
		method = http.MethodGet
	}
	request, err := http.NewRequest(method, endpoint, strings.NewReader(body))
	if err != nil {
		return workspaceHTTPResponse{}, err
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	client := &http.Client{Timeout: 25 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return workspaceHTTPResponse{}, err
	}
	defer response.Body.Close()
	const maxResponseBytes = 16 << 20
	payload, err := readLimited(response.Body, maxResponseBytes)
	if err != nil {
		return workspaceHTTPResponse{}, err
	}
	responseHeaders := make(map[string]string, len(response.Header))
	for name, values := range response.Header {
		if len(values) > 0 {
			responseHeaders[strings.ToLower(name)] = values[0]
		}
	}
	return workspaceHTTPResponse{
		OK:         response.StatusCode >= 200 && response.StatusCode < 300,
		Status:     response.StatusCode,
		StatusText: http.StatusText(response.StatusCode),
		Headers:    responseHeaders,
		Body:       string(payload),
	}, nil
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > limit {
		return nil, fmt.Errorf("workspace fetch response exceeds %d bytes", limit)
	}
	return payload, nil
}

func (w *Workspace) completeFetch(callback goja.Callable, errorMessage, responseJSON string) {
	w.loop.RunOnLoop(func(vm *goja.Runtime) {
		_, _ = callback(goja.Undefined(), vm.ToValue(errorMessage), vm.ToValue(responseJSON))
	})
}
