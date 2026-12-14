package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const (
	appName             = "Moss"
	trayID              = "moss"
	trayFlyoutWidth     = 380
	trayFlyoutHeight    = 360
	trayFlyoutMinHeight = 120
	trayFlyoutMaxHeight = 560
)

//go:embed preload.js
var preloadFiles embed.FS

var (
	mainWindow      *mygo.Window
	trayFlyout      *mygo.Window
	tray            *mygo.Tray
	workspace       *Workspace
	attachmentStore = &AttachmentStore{}
	quitting        atomic.Bool
)

func main() {
	mygo.App.SetName(appName)
	directory := os.Getenv("MOSS_MYGO_DATA_DIR")
	if directory == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		directory = filepath.Join(config, "Moss MyGo")
		if !mygo.App.IsPackaged() {
			directory += " Dev"
		}
	}
	if !filepath.IsAbs(directory) {
		log.Fatal("MOSS_MYGO_DATA_DIR must be an absolute path")
	}
	mygo.App.SetPath(mygo.PathUserData, directory)
	if len(os.Args) == 2 && os.Args[1] == "--rollback-to-electron" {
		result, err := RollbackMyGoProfile(context.Background(), profileOptions())
		if err != nil {
			log.Fatal(err)
		}
		if err := transferDeviceState(userDataDirectory(), filepath.Dir(result.DatabasePath), true); err != nil {
			log.Printf("restore desktop preferences: %v", err)
		}
		log.Print("Moss data is ready to reopen in Electron")
		return
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		showMainWindow()
	})

	preload := readPreload()
	mygo.Bind(Host{}, &WorkspaceBridge{}, attachmentStore, DevicePreferences{})
	var profile *ProfileLease

	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		quitting.Store(true)
	})
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			showMainWindow()
		}
	})

	mygo.App.WhenReady(func() {
		var err error
		profile, err = OpenMyGoProfile(context.Background(), profileOptions())
		if err != nil {
			log.Fatal(err)
		}
		if err := transferDeviceState(profileOptions().ElectronUserData, userDataDirectory(), false); err != nil {
			log.Printf("import desktop preferences: %v", err)
		}
		preload = deviceStatePreload(userDataDirectory()) + preload
		syncURL := strings.TrimSpace(os.Getenv("MOSS_SYNC_URL"))
		if syncURL != "" && !validSyncURL(syncURL) {
			log.Print("Ignoring invalid MOSS_SYNC_URL")
			syncURL = ""
		}
		workspace, err = NewWorkspace(profile.DatabasePath(), WorkspaceOptions{SyncBaseURL: syncURL})
		if err != nil {
			log.Fatal(err)
		}
		workspace.Subscribe(func(event WorkspaceEvent) {
			_ = WorkspaceChanged.Broadcast(json.RawMessage(event.JSON))
			_ = TrayRefresh.Broadcast(struct{}{})
		})
		store, err := openAttachmentStore(profile.AttachmentsPath())
		if err != nil {
			log.Fatal(err)
		}
		attachmentStore.root = store.root
		attachmentStore.active = store.active
		if err := cleanupWorkspaceAttachments(); err != nil {
			log.Printf("cleanup workspace attachments: %v", err)
		}
		createMainWindow(preload)
		createTray(preload)
		if os.Getenv("MOSS_MYGO_SMOKE") == "1" {
			go smokeDesktop()
		}
		if syncURL != "" {
			go func() {
				if _, err := workspace.Request("sync", nil); err != nil {
					log.Printf("startup sync: %v", err)
				}
			}()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	if workspace != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := workspace.Close(ctx); err != nil {
			log.Printf("close workspace: %v", err)
		}
	}
	if attachmentStore.root != nil {
		_ = attachmentStore.root.Close()
	}
	if profile != nil {
		if err := profile.Close(); err != nil {
			log.Printf("close Moss profile: %v", err)
		}
	}
}

func validSyncURL(raw string) bool {
	endpoint, err := url.Parse(raw)
	return err == nil && endpoint.Hostname() != "" && endpoint.User == nil && (endpoint.Scheme == "http" || endpoint.Scheme == "https")
}

func profileOptions() ProfileOptions {
	electronDirectory := os.Getenv("MOSS_ELECTRON_USER_DATA")
	if electronDirectory == "" && os.Getenv("MOSS_MYGO_DATA_DIR") == "" && mygo.App.IsPackaged() {
		if config, err := os.UserConfigDir(); err == nil {
			candidate := filepath.Join(config, "Moss")
			if info, err := os.Stat(filepath.Join(candidate, "workspace.sqlite3")); err == nil && info.Mode().IsRegular() {
				electronDirectory = candidate
			}
		}
	}
	return ProfileOptions{
		ElectronUserData: electronDirectory,
		MyGoUserData:     userDataDirectory(),
	}
}

var WorkspaceChanged = mygo.NewEvent[json.RawMessage]("workspace:changed")

type WorkspaceBridge struct{}

func (WorkspaceBridge) Request(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	page := mygo.CallerPage(ctx)
	if workspace == nil || page == nil || !isAppURL(page.URL()) {
		return nil, errors.New("workspace request requires a Moss page")
	}
	return workspace.RequestContext(ctx, method, params)
}

func cleanupWorkspaceAttachments() error {
	response, err := workspace.Request("snapshot", nil)
	if err != nil {
		return err
	}
	var state struct {
		OK     bool `json:"ok"`
		Result struct {
			Snapshot *struct {
				Files []struct {
					StorageKey string `json:"storageKey"`
				} `json:"files"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response, &state); err != nil {
		return err
	}
	if !state.OK || state.Result.Snapshot == nil || state.Result.Snapshot.Files == nil {
		return errors.New("workspace attachment snapshot is unavailable")
	}
	keys := make([]string, 0, len(state.Result.Snapshot.Files))
	for _, file := range state.Result.Snapshot.Files {
		keys = append(keys, file.StorageKey)
	}
	_, err = attachmentStore.cleanup(keys)
	return err
}

func userDataDirectory() string {
	path, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		log.Fatal(err)
	}
	return path
}

func readPreload() string {
	data, err := preloadFiles.ReadFile("preload.js")
	if err != nil {
		panic(err)
	}
	return string(data)
}

func createMainWindow(preload string) {
	mainWindow = mygo.NewWindow(mygo.WindowOptions{
		Title:                "Moss",
		URL:                  "/",
		Width:                1440,
		Height:               920,
		MinWidth:             780,
		MinHeight:            600,
		Hidden:               true,
		BackgroundColor:      "#f6f4ef",
		TitleBarStyle:        mygo.TitleBarHiddenInset,
		TrafficLightPosition: &mygo.Point{X: 16, Y: 16},
		StateKey:             "main",
		Page: mygo.PageOptions{
			PreloadScript:  preload,
			TrustedOrigins: []string{"mygo://localhost"},
		},
	})
	configurePage(mainWindow)
	mainWindow.OnReadyToShow(mainWindow.Show)
	mainWindow.OnClose(func(e *mygo.CloseEvent) {
		if quitting.Load() {
			return
		}
		e.PreventDefault()
		mainWindow.Hide()
	})
	mainWindow.OnClosed(func() {
		mainWindow = nil
	})
}

func showMainWindow() {
	if mainWindow == nil {
		return
	}
	if mainWindow.IsMinimized() {
		mainWindow.Restore()
	}
	mainWindow.Show()
	mainWindow.Focus()
}

func createTray(preload string) {
	icon, err := trayIcon()
	if err != nil {
		log.Printf("tray icon unavailable: %v", err)
		return
	}
	tray, err = mygo.NewTray(mygo.TrayOptions{
		ID:             trayID,
		Icon:           icon,
		IconIsTemplate: true,
		ToolTip:        "Moss",
	})
	if err != nil {
		log.Printf("tray unavailable: %v", err)
		return
	}
	tray.OnClick(toggleFlyout)
	tray.OnRightClick(func() {
		hideTray()
		menu := buildTrayMenu()
		tray.SetMenu(menu)
		tray.PopUpMenu()
		tray.SetMenu(nil)
	})
	createFlyout(preload)
}

func createFlyout(preload string) {
	if tray == nil || trayFlyout != nil {
		return
	}
	trayFlyout = mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:      tray,
		URL:       "/tray.html",
		Placement: mygo.PlacementBottom,
		Width:     trayFlyoutWidth,
		Height:    trayFlyoutHeight,
		MinWidth:  trayFlyoutWidth,
		MaxWidth:  trayFlyoutWidth,
		MinHeight: trayFlyoutMinHeight,
		MaxHeight: trayFlyoutMaxHeight,
		Focusable: true,
		Shadow:    true,
		Hidden:    true,
		Page: mygo.PageOptions{
			PreloadScript:  preload,
			TrustedOrigins: []string{"mygo://localhost"},
		},
	})
	configurePage(trayFlyout)
	trayFlyout.OnBlur(func() {
		time.AfterFunc(70*time.Millisecond, func() {
			mygo.RunOnMain(func() {
				if trayFlyout != nil && !trayFlyout.IsFocused() {
					trayFlyout.Hide()
				}
			})
		})
	})
	trayFlyout.OnClosed(func() {
		trayFlyout = nil
	})
}

func configurePage(window *mygo.Window) {
	window.Page().SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	window.Page().SetWindowOpenHandler(func(request mygo.WindowOpenRequest) *mygo.WindowOptions {
		openExternal(request.URL)
		return nil
	})
	window.Page().OnWillNavigate(func(event *mygo.NavigateEvent) {
		if !isAppURL(event.URL) {
			event.PreventDefault()
			openExternal(event.URL)
		}
	})
}

func isAppURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.User != nil {
		return false
	}
	if (parsed.Scheme == "mygo" && parsed.Host == "localhost") ||
		(parsed.Scheme == "http" && parsed.Host == "mygo.localhost") {
		return true
	}
	devOrigin := devServerOrigin()
	return devOrigin != "" && strings.EqualFold(parsed.Scheme+"://"+parsed.Host, devOrigin)
}

// devServerOrigin returns the origin `mygo dev` points windows at, or "".
// Development builds run from an app bundle too, so IsPackaged cannot tell
// them apart from release builds.
func devServerOrigin() string {
	if !mygo.IsDev() {
		return ""
	}
	parsed, err := url.Parse(strings.TrimSpace(os.Getenv("MYGO_DEV_URL")))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func openExternal(rawURL string) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" {
		return
	}
	if err := mygo.Shell.OpenExternal(parsed.String()); err != nil {
		log.Printf("open external URL: %v", err)
	}
}

func toggleFlyout() {
	if trayFlyout == nil {
		return
	}
	if trayFlyout.IsVisible() {
		trayFlyout.Hide()
		return
	}
	trayFlyout.Show()
	trayFlyout.Focus()
	_ = TrayRefresh.Broadcast(struct{}{})
}

func hideTray() {
	if trayFlyout != nil {
		trayFlyout.Hide()
	}
}

func resizeTray(height int) {
	if height < trayFlyoutMinHeight {
		height = trayFlyoutMinHeight
	}
	if height > trayFlyoutMaxHeight {
		height = trayFlyoutMaxHeight
	}
	if trayFlyout != nil {
		trayFlyout.SetSize(trayFlyoutWidth, height)
	}
}

func trayIcon() ([]byte, error) {
	var candidates []string
	if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
		candidates = append(candidates,
			filepath.Join(resources, "trayTemplate@2x.png"),
			filepath.Join(resources, "trayTemplate.png"),
		)
	}
	if workingDir, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(workingDir, "..", "..", "public", "trayTemplate@2x.png"))
	}
	for _, candidate := range candidates {
		if data, err := os.ReadFile(candidate); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, os.ErrNotExist
}

func buildTrayMenu() *mygo.Menu {
	zh := strings.HasPrefix(strings.ToLower(mygo.App.Locale()), "zh")
	text := func(en, cn string) string {
		if zh {
			return cn
		}
		return en
	}
	show := func(event func()) {
		hideTray()
		showMainWindow()
		event()
	}
	pending, overdue := trayCounts()
	today := text("Today · Nothing due", "今日 · 没有待办")
	if pending > 0 {
		today = text(fmt.Sprintf("Today · %d open", pending), fmt.Sprintf("今日 · %d 项待办", pending))
		if overdue > 0 {
			today += text(fmt.Sprintf(" · %d overdue", overdue), fmt.Sprintf(" · %d 项逾期", overdue))
		}
	}
	items := []*mygo.MenuItem{
		{Label: text("Open Moss", "打开 Moss"), Click: func(*mygo.MenuItem, *mygo.Window) {
			hideTray()
			showMainWindow()
		}},
		mygo.Separator(),
		{Label: text("New Task…", "新建任务…"), Accelerator: "CmdOrCtrl+N", Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = NewTask.Broadcast(struct{}{}) })
		}},
		{Label: text("Quick Search…", "快速搜索…"), Accelerator: "CmdOrCtrl+K", Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = QuickSearch.Broadcast(struct{}{}) })
		}},
		mygo.Separator(),
		{Label: today, Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = Navigate.Broadcast("focus") })
		}},
		{Label: text("Calendar", "日历"), Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = Navigate.Broadcast("calendar") })
		}},
		{Label: text("All Tasks", "所有任务"), Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = Navigate.Broadcast("tasks") })
		}},
		{Label: text("Settings…", "设置…"), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) {
			show(func() { _ = Navigate.Broadcast("settings") })
		}},
		mygo.Separator(),
	}
	if mygo.App.IsPackaged() {
		items = append(items, &mygo.MenuItem{
			Label:   text("Launch at Login", "登录时启动"),
			Type:    mygo.MenuItemCheckbox,
			Checked: mygo.App.OpenAtLogin(),
			Click: func(item *mygo.MenuItem, _ *mygo.Window) {
				enabled := !mygo.App.OpenAtLogin()
				if err := mygo.App.SetOpenAtLogin(enabled); err != nil {
					log.Printf("set login item: %v", err)
					return
				}
				item.SetChecked(enabled)
			},
		}, mygo.Separator())
	}
	items = append(items, &mygo.MenuItem{Role: mygo.RoleQuit})
	return mygo.NewMenu(items)
}

func trayCounts() (pending, overdue int) {
	response, err := workspace.Request("snapshot", nil)
	if err != nil {
		return 0, 0
	}
	var value struct {
		Result struct {
			Snapshot struct {
				Projects []struct {
					ID       string `json:"id"`
					Archived bool   `json:"archived"`
				} `json:"projects"`
				Tasks []struct {
					Project  string `json:"project"`
					Status   string `json:"status"`
					Due      string `json:"due"`
					Archived bool   `json:"archived"`
				} `json:"tasks"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response, &value); err != nil {
		return 0, 0
	}
	archived := make(map[string]bool)
	for _, project := range value.Result.Snapshot.Projects {
		archived[project.ID] = project.Archived
	}
	today := time.Now().Format(time.DateOnly)
	for _, task := range value.Result.Snapshot.Tasks {
		if task.Archived || task.Status == "done" || archived[task.Project] || task.Due == "" || task.Due > today {
			continue
		}
		pending++
		if task.Due < today {
			overdue++
		}
	}
	return pending, overdue
}
