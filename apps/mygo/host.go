package main

import (
	"context"

	"github.com/egoist/mygo"
)

var (
	OpenTask    = mygo.NewEvent[string]("host:openTask")
	Navigate    = mygo.NewEvent[string]("host:navigate")
	NewTask     = mygo.NewEvent[struct{}]("host:newTask")
	QuickSearch = mygo.NewEvent[struct{}]("host:quickSearch")
	TrayRefresh = mygo.NewEvent[struct{}]("host:trayRefresh")
)

// Host exposes window and tray controls for the two packaged pages.
type Host struct{}

func appCallerPage(ctx context.Context) *mygo.Page {
	page := mygo.CallerPage(ctx)
	if page == nil || !isAppURL(page.URL()) {
		return nil
	}
	return page
}

func isTrayCaller(ctx context.Context) bool {
	page := appCallerPage(ctx)
	return page != nil && trayFlyout != nil && page == trayFlyout.Page()
}

func (Host) OpenTask(ctx context.Context, taskID string) {
	if appCallerPage(ctx) == nil {
		return
	}
	if taskID == "" {
		return
	}
	hideTray()
	showMainWindow()
	_ = OpenTask.Broadcast(taskID)
}

func (Host) OpenApp(ctx context.Context) {
	if appCallerPage(ctx) == nil {
		return
	}
	hideTray()
	showMainWindow()
	_ = Navigate.Broadcast("focus")
}

func (Host) ResizeTray(ctx context.Context, height int) {
	if !isTrayCaller(ctx) {
		return
	}
	resizeTray(height)
}

func (Host) HideTray(ctx context.Context) {
	if !isTrayCaller(ctx) {
		return
	}
	hideTray()
}
