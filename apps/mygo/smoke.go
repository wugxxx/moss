package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

func smokeDesktop() {
	if os.Getenv("MOSS_MYGO_DATA_DIR") == "" || os.Getenv("MOSS_LEGACY_USER_DATA") == "" {
		log.Fatal("desktop smoke requires explicit disposable profile directories")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := verifyDesktop(ctx); err != nil {
		log.Fatalf("desktop smoke failed: %v", err)
	}
	log.Print("desktop smoke passed")
	if os.Getenv("MOSS_MYGO_SMOKE_HOLD") == "1" {
		select {}
	}
	mygo.App.Quit()
}

func verifyDesktop(ctx context.Context) error {
	var main, flyout *mygo.Window
	mygo.RunOnMain(func() { main, flyout = mainWindow, trayFlyout })
	if main == nil || flyout == nil {
		return errors.New("main and tray WebViews were not created")
	}
	for _, page := range []*mygo.Page{main.Page(), flyout.Page()} {
		if err := waitForDesktopBridge(ctx, page); err != nil {
			return err
		}
	}
	if err := verifyBlobDownload(ctx, main.Page()); err != nil {
		return err
	}
	if err := verifyFileImportPrimitives(ctx, main.Page()); err != nil {
		return err
	}
	test := func(page *mygo.Page, script string) error {
		value, err := page.EvalContext(ctx, script)
		if err != nil {
			return err
		}
		if value != true {
			return errors.New("WebView returned an unexpected smoke result")
		}
		return nil
	}
	if err := test(main.Page(), `
		if (typeof window.__smokeOpenTaskCancel === 'function') window.__smokeOpenTaskCancel();
		window.__smokeOpenTask = null;
		window.__smokeOpenTaskCancel = window.mossDesktop.onOpenTask(id => { window.__smokeOpenTask = id; });
		return true;
	`); err != nil {
		return err
	}
	taskValue, err := main.Page().EvalContext(ctx, `
		const bridge = window.mossDesktop;
		const state = await bridge.snapshot();
		const command = (type, payload) => bridge.execute({
			workspaceId: 'local', deviceId: 'desktop', actorId: state.me,
			clientCommandId: crypto.randomUUID(), createdAt: new Date().toISOString(), type, payload,
		});
		const project = await command('project.create', { name: 'WebView smoke project' });
		if (!project.ok) throw Error(project.error.message);
		const now = new Date();
		const due = [now.getFullYear(), String(now.getMonth() + 1).padStart(2, '0'), String(now.getDate()).padStart(2, '0')].join('-');
		const task = await command('task.create', { projectId: project.affected.ids[0], title: 'WebView smoke task', due });
		if (!task.ok) throw Error(task.error.message);
		const bytes = new Uint8Array([1, 2, 3]);
		const file = await bridge.attachments.save({name: 'smoke.txt', contentType: 'text/plain', bytes});
		const read = await bridge.attachments.read(file.storageKey);
		await bridge.attachments.remove(file.storageKey);
		if (read.join(',') !== bytes.join(',')) throw Error('attachment bytes changed in transit');
		window.__smokeProjectId = project.affected.ids[0];
		window.__smokeTaskId = task.affected.ids[0];
		return window.__smokeTaskId;
	`)
	if err != nil {
		return err
	}
	smokeTaskID, ok := taskValue.(string)
	if !ok || smokeTaskID == "" {
		return errors.New("WebView smoke task did not return its id")
	}
	if err := verifySnapshotImport(ctx, main.Page()); err != nil {
		return err
	}
	value, err := main.Page().EvalContext(ctx, `
		const bridge = window.mossDesktop;
		const state = await bridge.snapshot();
		const command = (type, payload, entityId) => bridge.execute({
			workspaceId: 'local', deviceId: 'desktop', actorId: state.me,
			clientCommandId: crypto.randomUUID(), createdAt: new Date().toISOString(), entityId, type, payload,
		});
		const task = state.tasks.find(item => item.id === window.__smokeTaskId);
		if (!task) throw Error('task missing for attachment cleanup');
		const unreferenced = new Uint8Array([7, 8, 9]);
		const referenced = new Uint8Array([10, 11, 12, 13]);
		const a = await bridge.attachments.save({name: 'cleanup-a.txt', contentType: 'text/plain', bytes: unreferenced});
		const b = await bridge.attachments.save({name: 'cleanup-b.txt', contentType: 'text/plain', bytes: referenced});
		const attachment = {
			id: 'smoke-cleanup-b-' + task.id, name: b.name, type: 'other', size: String(b.byteSize) + ' B',
			by: state.me, at: Date.now(), contentType: b.contentType, byteSize: b.byteSize, sha256: b.sha256, storageKey: b.storageKey,
		};
		const patched = await command('task.patch', {patch: {attachments: [...task.attachments, attachment]}}, task.id);
		if (!patched.ok) throw Error(patched.error.message);
		const next = await bridge.snapshot();
		const keep = [...new Set((next.files ?? []).map(file => file.storageKey).filter(Boolean))];
		if (!keep.includes(b.storageKey)) throw Error('referenced attachment missing from snapshot');
		const removed = await bridge.attachments.cleanup(keep);
		if (removed < 1) throw Error('cleanup removed no attachment directories');
		let unreferencedMissing = false;
		try {
			await bridge.attachments.read(a.storageKey);
		} catch {
			unreferencedMissing = true;
		}
		if (!unreferencedMissing) throw Error('cleanup kept the unreferenced attachment');
		const read = await bridge.attachments.read(b.storageKey);
		if (read.join(',') !== referenced.join(',')) throw Error('cleanup deleted the referenced attachment');
		return b.storageKey;
	`)
	if err != nil {
		return err
	}
	cleanupKey, ok := value.(string)
	if !ok || cleanupKey == "" {
		return errors.New("attachment cleanup did not return its referenced storage key")
	}
	main.Close()
	if main.IsVisible() {
		return errors.New("main window remained visible after close")
	}
	mygo.RunOnMain(toggleFlyout)
	if !flyout.IsVisible() {
		return errors.New("tray flyout did not open")
	}
	if err := test(flyout.Page(), fmt.Sprintf(`
		const taskId = %q;
		const bridge = window.mossDesktop;
		const state = await bridge.snapshot();
		const task = state.tasks.find(item => item.id === taskId);
		if (!task) throw Error('task missing from tray');
		const complete = '[data-complete="' + CSS.escape(task.id) + '"]';
		const undo = '[data-undo="' + CSS.escape(task.id) + '"]';
		async function click(selector) {
			const deadline = Date.now() + 3500;
			while (Date.now() < deadline) {
				const button = document.querySelector(selector);
				if (button && !button.disabled) {
					button.click();
					return;
				}
				await new Promise(resolve => setTimeout(resolve, 25));
			}
			throw Error('missing tray control: ' + selector);
		}
		await click(complete);
		await click(undo);
		let undone = false;
		const undoDeadline = Date.now() + 3500;
		while (Date.now() < undoDeadline) {
			const next = await bridge.snapshot();
			if (next.tasks.some(item => item.id === task.id && item.status !== 'done')) {
				undone = true;
				break;
			}
			await new Promise(resolve => setTimeout(resolve, 25));
		}
		if (!undone) throw Error('tray undo did not restore the task');
		await click(complete);
		const deadline = Date.now() + 3500;
		while (Date.now() < deadline) {
			const next = await bridge.snapshot();
			if (next.tasks.some(item => item.id === task.id && item.status === 'done')) return true;
			await new Promise(resolve => setTimeout(resolve, 25));
		}
		throw Error('tray completion did not persist');
	`, smokeTaskID)); err != nil {
		return err
	}
	mygo.RunOnMain(toggleFlyout)
	if flyout.IsVisible() {
		return errors.New("tray flyout did not close on toggle")
	}
	mygo.RunOnMain(showMainWindow)
	if !main.IsVisible() {
		return errors.New("main window did not reopen")
	}
	if err := test(main.Page(), `
		const state = await window.mossDesktop.snapshot();
		return state.tasks.some(task => task.id === window.__smokeTaskId && task.title === 'WebView smoke task' && task.status === 'done');
	`); err != nil {
		return err
	}
	if err := verifyMygoDesktopFeatures(ctx, main.Page()); err != nil {
		return err
	}
	mygo.RunOnMain(func() {
		hideTray()
		resizeTray(trayFlyoutHeight)
	})
	var baselineWidth, baselineHeight int
	mygo.RunOnMain(func() { baselineWidth, baselineHeight = flyout.Size() })
	if baselineWidth != trayFlyoutWidth || baselineHeight != trayFlyoutHeight {
		return errors.New("tray flyout did not reset to its default size")
	}
	if err := test(main.Page(), `
		window.mossDesktop.hideTray();
		window.mossDesktop.resizeTray(500);
		await new Promise(resolve => setTimeout(resolve, 200));
		return true;
	`); err != nil {
		return err
	}
	var visible bool
	var guardedWidth, guardedHeight int
	mygo.RunOnMain(func() {
		visible = flyout.IsVisible()
		guardedWidth, guardedHeight = flyout.Size()
	})
	if visible {
		return errors.New("main page was allowed to hide the tray flyout")
	}
	if guardedWidth != trayFlyoutWidth || guardedHeight != trayFlyoutHeight {
		return errors.New("main page was allowed to resize the tray flyout")
	}
	mygo.RunOnMain(toggleFlyout)
	if !flyout.IsVisible() {
		return errors.New("tray flyout did not reopen for the guard check")
	}
	if err := test(flyout.Page(), `
		window.mossDesktop.hideTray();
		await new Promise(resolve => setTimeout(resolve, 200));
		return true;
	`); err != nil {
		return err
	}
	mygo.RunOnMain(func() { visible = flyout.IsVisible() })
	if visible {
		return errors.New("tray page was not allowed to hide the tray flyout")
	}
	openTaskValue, err := main.Page().EvalContext(ctx, `
		const bridge = window.mossDesktop;
		const state = await bridge.snapshot();
		const project = state.projects.find(item => !item.archived);
		if (!project) throw Error('no active project for the tray openTask check');
		const now = new Date();
		const due = [now.getFullYear(), String(now.getMonth() + 1).padStart(2, '0'), String(now.getDate()).padStart(2, '0')].join('-');
		const created = await bridge.execute({
			workspaceId: 'local', deviceId: 'desktop', actorId: state.me,
			clientCommandId: crypto.randomUUID(), createdAt: new Date().toISOString(), type: 'task.create',
			payload: { projectId: project.id, title: 'WebView smoke open task', due },
		});
		if (!created.ok) throw Error(created.error.message);
		return created.affected.ids[0];
	`)
	if err != nil {
		return err
	}
	openTaskID, ok := openTaskValue.(string)
	if !ok || openTaskID == "" {
		return errors.New("tray openTask check did not create its task")
	}
	mygo.RunOnMain(main.Hide)
	if main.IsVisible() {
		return errors.New("main window did not hide before the tray openTask check")
	}
	mygo.RunOnMain(toggleFlyout)
	if !flyout.IsVisible() {
		return errors.New("tray flyout did not open for the openTask check")
	}
	value, err = flyout.Page().EvalContext(ctx, fmt.Sprintf(`
		async function find(selector) {
			const deadline = Date.now() + 3500;
			while (Date.now() < deadline) {
				const target = document.querySelector(selector);
				if (target && !target.disabled) {
					return target;
				}
				await new Promise(resolve => setTimeout(resolve, 25));
			}
			throw Error('missing tray control: ' + selector);
		}
		const taskId = %q;
		const target = await find('[data-task="' + CSS.escape(taskId) + '"]');
		target.click();
		return taskId;
	`, openTaskID))
	if err != nil {
		return err
	}
	openedTaskID, ok := value.(string)
	if !ok || openedTaskID == "" {
		return errors.New("tray task click did not return its task id")
	}
	if err := waitForOpenTask(ctx, main, openedTaskID); err != nil {
		return err
	}
	if attachmentStore.root == nil {
		return errors.New("attachment store is unavailable for the caller guard")
	}
	legalPath, err := attachmentStore.systemPath(cleanupKey)
	if err != nil {
		return fmt.Errorf("valid attachment key was rejected: %w", err)
	}
	relativePath, err := filepath.Rel(attachmentStore.root.Name(), legalPath)
	if err != nil || !filepath.IsLocal(relativePath) {
		return errors.New("attachment system path escaped the attachment root")
	}
	for _, key := range []string{
		"attachments/not-a-uuid/not-a-file",
		"attachments/00000000-0000-4000-8000-000000000000/../../../escape.txt",
		"../../escape.txt",
	} {
		if _, err := attachmentStore.systemPath(key); err == nil {
			return fmt.Errorf("attachment system path accepted invalid key %q", key)
		}
	}
	outside, err := os.CreateTemp(filepath.Dir(attachmentStore.root.Name()), "moss-smoke-attachment-*")
	if err != nil {
		return fmt.Errorf("create attachment symlink target: %w", err)
	}
	outsidePath := outside.Name()
	defer os.Remove(outsidePath)
	if _, err := outside.Write([]byte("outside attachment root")); err != nil {
		_ = outside.Close()
		return fmt.Errorf("write attachment symlink target: %w", err)
	}
	if err := outside.Close(); err != nil {
		return fmt.Errorf("close attachment symlink target: %w", err)
	}
	linkDirectory := attachmentUUID()
	linkName := attachmentUUID() + ".txt"
	linkPath := filepath.Join(attachmentStore.root.Name(), linkDirectory)
	if err := os.Mkdir(linkPath, 0o700); err != nil {
		return fmt.Errorf("create attachment symlink directory: %w", err)
	}
	defer os.RemoveAll(linkPath)
	if err := os.Symlink(outsidePath, filepath.Join(linkPath, linkName)); err != nil {
		return fmt.Errorf("create attachment symlink: %w", err)
	}
	if _, err := attachmentStore.systemPath("attachments/" + linkDirectory + "/" + linkName); err == nil {
		return errors.New("attachment system path accepted a symlink escaping the attachment root")
	}
	countAttachments := func() (int, error) {
		entries, err := os.ReadDir(attachmentStore.root.Name())
		return len(entries), err
	}
	before, err := countAttachments()
	if err != nil {
		return err
	}
	guardCtx := context.Background()
	guards := []struct {
		name string
		call func() error
	}{
		{"Cleanup", func() error {
			_, err := attachmentStore.Cleanup(guardCtx, nil)
			return err
		}},
		{"BeginUpload", func() error {
			_, err := attachmentStore.BeginUpload(guardCtx)
			return err
		}},
		{"Read", func() error {
			_, err := attachmentStore.Read(guardCtx, "attachments/00000000-0000-4000-8000-000000000000/00000000-0000-4000-8000-000000000000", 0)
			return err
		}},
		{"Open", func() error {
			return attachmentStore.Open(guardCtx, cleanupKey)
		}},
		{"Reveal", func() error {
			return attachmentStore.Reveal(guardCtx, cleanupKey)
		}},
		{"Remove", func() error {
			return attachmentStore.Remove(guardCtx, cleanupKey)
		}},
	}
	for _, guard := range guards {
		if err := guard.call(); err == nil {
			return errors.New(guard.name + " accepted a call without a Moss page")
		}
	}
	after, err := countAttachments()
	if err != nil {
		return err
	}
	if after != before {
		return errors.New("attachment caller guard changed the attachment directory")
	}
	if _, err := attachmentStore.read(cleanupKey, 0); err != nil {
		return errors.New("attachment caller guard deleted the referenced attachment")
	}
	return nil
}

type mygoFeatureObservation struct {
	MediaMatches       bool    `json:"mediaMatches"`
	InitialTheme       string  `json:"initialTheme"`
	FirstTheme         string  `json:"firstTheme"`
	SecondTheme        string  `json:"secondTheme"`
	CurrentTheme       string  `json:"currentTheme"`
	ThemeStored        bool    `json:"themeStored"`
	InitialLanguage    string  `json:"initialLanguage"`
	CurrentLanguage    string  `json:"currentLanguage"`
	LanguageStored     bool    `json:"languageStored"`
	InitialLead        string  `json:"initialLead"`
	CurrentLead        string  `json:"currentLead"`
	InitialTitle       string  `json:"initialTitle"`
	CurrentTitle       string  `json:"currentTitle"`
	PaletteOpened      bool    `json:"paletteOpened"`
	SearchOpened       bool    `json:"searchOpened"`
	NewTaskOpened      bool    `json:"newTaskOpened"`
	TaskRoute          bool    `json:"taskRoute"`
	ShortcutsOpened    bool    `json:"shortcutsOpened"`
	EscapeClosed       bool    `json:"escapeClosed"`
	FileDropOver       bool    `json:"fileDropOver"`
	FileDropName       string  `json:"fileDropName"`
	FileDropStorageKey string  `json:"fileDropStorageKey"`
	FileDropBytesMatch bool    `json:"fileDropBytesMatch"`
	CardDropSetData    bool    `json:"cardDropSetData"`
	CardStatusBefore   string  `json:"cardStatusBefore"`
	CardStatusAfter    string  `json:"cardStatusAfter"`
	CardOrderBefore    float64 `json:"cardOrderBefore"`
	CardOrderAfter     float64 `json:"cardOrderAfter"`
	OriginalRoute      string  `json:"originalRoute"`
	OriginalRouteID    string  `json:"originalRouteID"`
	OriginalRouteTab   string  `json:"originalRouteTab"`
}

func verifyMygoDesktopFeatures(ctx context.Context, page *mygo.Page) error {
	if err := syncSmokeLanguageBaseline(ctx, page); err != nil {
		return err
	}
	value, err := page.EvalContext(ctx, `
		const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
		async function waitFor(predicate, label, timeout = 6000) {
			const deadline = Date.now() + timeout;
			let last;
			while (Date.now() < deadline) {
				try {
					last = await predicate();
					if (last) return last;
				} catch {
					last = undefined;
				}
				await sleep(40);
			}
			throw Error('timed out waiting for ' + label + (last === undefined ? '' : ': ' + String(last)));
		}
		const key = (value, options = {}) => document.dispatchEvent(new KeyboardEvent('keydown', { key: value, bubbles: true, cancelable: true, ...options }));
		const click = selector => {
			const target = document.querySelector(selector);
			if (!target) throw Error('missing control: ' + selector);
			target.click();
			return target;
		};
		const prefs = () => JSON.parse(localStorage.getItem('moss.v2') || '{}').prefs || {};
		const currentTheme = () => document.documentElement.dataset.theme || 'system';
		async function closeOverlays() {
			for (let i = 0; i < 8 && document.querySelector('.palette,.modal,.pop'); i += 1) {
				key('Escape');
				await sleep(30);
			}
			if (document.querySelector('.palette,.modal,.pop')) throw Error('overlay did not close with Escape');
			if (document.querySelector('.drawer')) {
				key('Escape');
				await sleep(30);
			}
		}
		await closeOverlays();

		const activeRoute = document.querySelector('.side .sitem[aria-current="page"]') || document.querySelector('.side .sitem.on');
		const originalRoute = activeRoute?.dataset.r || 'home';
		const originalRouteID = activeRoute?.dataset.id || '';
		const originalRouteTab = activeRoute?.dataset.tab || '';
		const initialTheme = prefs().theme || currentTheme();
		const initialLanguage = prefs().language || document.documentElement.lang || 'en';

		const media = window.matchMedia('(prefers-color-scheme: dark)');
		if (!media || typeof media.matches !== 'boolean') throw Error('matchMedia prefers-color-scheme did not return a matches boolean');
		const mediaMatches = media.matches;
		key('l', { metaKey: true, shiftKey: true });
		await waitFor(() => ['dark', 'light'].includes(currentTheme()), 'dark/light theme data attribute');
		const firstTheme = currentTheme();
		await waitFor(() => prefs().theme === firstTheme, 'first theme preference persistence');
		key('l', { metaKey: true, shiftKey: true });
		await waitFor(() => ['dark', 'light'].includes(currentTheme()) && currentTheme() !== firstTheme, 'second dark/light theme toggle');
		const secondTheme = currentTheme();
		await waitFor(() => prefs().theme === secondTheme, 'second theme preference persistence');
		const currentThemeName = currentTheme();
		const themeStored = prefs().theme === currentThemeName;
		if (!themeStored) throw Error('localStorage theme does not match the rendered theme');

		key('g');
		key('s');
		await waitFor(() => document.querySelector('.set-nav'), 'settings navigation');
		click('.set-nav [data-sec="language"]');
		const languageSelect = await waitFor(() => document.querySelector('select[data-k="language"]'), 'language preference select');
		const initialLead = document.querySelector('.set-in .lead')?.textContent.trim() || '';
		const initialTitle = document.title;
		const currentLanguage = initialLanguage === 'zh-CN' ? 'en' : 'zh-CN';
		languageSelect.value = currentLanguage;
		languageSelect.dispatchEvent(new Event('change', { bubbles: true }));
		await waitFor(() => document.documentElement.lang === currentLanguage, 'document language update');
		await waitFor(() => prefs().language === currentLanguage, 'language preference persistence');
		const currentLead = document.querySelector('.set-in .lead')?.textContent.trim() || '';
		const expectedLead = currentLanguage === 'zh-CN' ? '选择界面显示的语言。' : 'Choose the language used by the interface.';
		if (!currentLead || currentLead === initialLead || currentLead !== expectedLead) {
			throw Error('localized settings copy did not update: ' + JSON.stringify({ initialLead, currentLead, expectedLead }));
		}
		const currentTitle = document.title;
		if (currentTitle === initialTitle) throw Error('document title did not localize');
		window.dispatchEvent(new Event('pagehide'));
		const languageStored = prefs().language === currentLanguage;
		if (!languageStored) throw Error('localStorage language was not updated');

		key('k', { metaKey: true });
		await waitFor(() => document.querySelector('.palette'), 'command palette');
		const paletteOpened = true;
		key('Escape');
		await waitFor(() => !document.querySelector('.palette'), 'command palette close');

		key('/');
		await waitFor(() => document.querySelector('.palette .pal-in .badge'), 'search palette');
		const searchOpened = true;
		key('Escape');
		await waitFor(() => !document.querySelector('.palette'), 'search palette close');

		key('n');
		await waitFor(() => document.querySelector('.modal #f-title'), 'new task composer');
		const newTaskOpened = true;
		key('Escape');
		await waitFor(() => !document.querySelector('.modal'), 'new task composer close');

		key('g');
		key('t');
		await waitFor(() => document.querySelector('.side .sitem[data-r="tasks"][aria-current="page"]'), 'tasks route');
		const taskRoute = true;

		key('?');
		await waitFor(() => document.querySelector('.modal[aria-labelledby="mt-shortcuts"]'), 'shortcuts modal');
		const shortcutsOpened = true;
		key('Escape');
		await waitFor(() => !document.querySelector('.modal'), 'shortcuts modal close');
		const escapeClosed = !document.querySelector('.modal,.palette,.pop');

		const bridge = window.mossDesktop;
		const state = await bridge.snapshot();
		const projectId = window.__smokeProjectId || state.projects.find(project => !project.archived)?.id;
		if (!projectId) throw Error('drag smoke needs an active project');
		const dragTaskTitle = 'MyGo drag smoke ' + crypto.randomUUID();
		const created = await bridge.execute({
			workspaceId: 'local', deviceId: 'desktop', actorId: state.me,
			clientCommandId: crypto.randomUUID(), createdAt: new Date().toISOString(), type: 'task.create',
			payload: { projectId, title: dragTaskTitle, status: 'backlog' },
		});
		if (!created.ok) throw Error(created.error.message);
		const dragTaskId = created.affected.ids[0];

		click('.side .sitem[data-r="project"][data-id="' + CSS.escape(projectId) + '"]:not([data-tab])');
		await waitFor(() => document.querySelector('.tabs .tab[data-tab="files"]'), 'project tabs');
		click('.tabs .tab[data-tab="files"]');
		if (typeof DataTransfer !== 'function' || typeof DragEvent !== 'function') throw Error('MyGo WebView does not expose DataTransfer and DragEvent');
		const transfer = new DataTransfer();
		const dropName = 'mygo-smoke-drag.txt';
		const dropText = 'mygo drag and drop smoke';
		transfer.items.add(new File([dropText], dropName, { type: 'text/plain' }));
			const fileDropOver = await waitFor(() => {
				const dropzone = document.querySelector('[data-dropzone]');
				if (!dropzone?.isConnected) return false;
				dropzone.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: transfer }));
				if (!dropzone.classList.contains('over')) return false;
				dropzone.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: transfer }));
				return true;
			}, 'file dragover and drop');
		const dropped = await waitFor(async () => {
			const next = await bridge.snapshot();
			return next.files.find(file => file.name === dropName && file.project === projectId);
		}, 'dropped file record');
		const droppedBytes = await bridge.attachments.read(dropped.storageKey);
		const fileDropBytesMatch = new TextDecoder().decode(droppedBytes) === dropText;
		if (!fileDropBytesMatch) throw Error('dropped file attachment bytes changed');

		click('.tabs .tab[data-tab="board"]');
		const beforeTask = (await bridge.snapshot()).tasks.find(task => task.id === dragTaskId);
		if (!beforeTask) throw Error('drag task disappeared before dragstart');
			let cardDropSetData = false;
			await waitFor(() => {
				const card = document.querySelector('.kcard[data-drag-card="' + CSS.escape(dragTaskId) + '"]');
				const targetColumn = document.querySelector('[data-drop-col="progress"]');
				if (!card?.isConnected || !targetColumn?.isConnected) return false;
				const cardTransfer = new DataTransfer();
				card.dispatchEvent(new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: cardTransfer }));
				if (cardTransfer.getData('text/plain') !== dragTaskId) return false;
				cardDropSetData = true;
				const rect = targetColumn.getBoundingClientRect();
				const clientY = Math.max(rect.top + 1, rect.bottom - 2);
				targetColumn.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: cardTransfer, clientY }));
				targetColumn.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: cardTransfer, clientY }));
				return true;
			}, 'card dragstart and drop');
		if (!cardDropSetData) throw Error('card dragstart did not write task id through DataTransfer.setData');
		const afterTask = await waitFor(async () => {
			const next = await bridge.snapshot();
			const task = next.tasks.find(item => item.id === dragTaskId);
			return task?.status === 'progress' ? task : null;
		}, 'card drop status persistence');

		return {
			mediaMatches,
			initialTheme,
			firstTheme,
			secondTheme,
			currentTheme: currentThemeName,
			themeStored,
			initialLanguage,
			currentLanguage,
			languageStored,
			initialLead,
			currentLead,
			initialTitle,
			currentTitle,
			paletteOpened,
			searchOpened,
			newTaskOpened,
			taskRoute,
			shortcutsOpened,
			escapeClosed,
			fileDropOver,
			fileDropName: dropped.name,
			fileDropStorageKey: dropped.storageKey,
			fileDropBytesMatch,
			cardDropSetData,
			cardStatusBefore: beforeTask.status,
			cardStatusAfter: afterTask.status,
			cardOrderBefore: beforeTask.order,
			cardOrderAfter: afterTask.order,
			originalRoute,
			originalRouteID,
			originalRouteTab,
		};
	`)
	if err != nil {
		return fmt.Errorf("verify MyGo theme/localization/shortcuts/drag-drop: %w", err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode desktop feature observations: %w", err)
	}
	var observation mygoFeatureObservation
	if err := json.Unmarshal(data, &observation); err != nil {
		return fmt.Errorf("decode desktop feature observations: %w", err)
	}
	if err := waitForDevicePreferences(ctx, map[string]string{
		"theme":    observation.CurrentTheme,
		"language": observation.CurrentLanguage,
	}); err != nil {
		return err
	}
	log.Printf(
		"smoke desktop features: matchMedia.matches=%v; theme=%s -> %s -> %s (stored=%v); language=%s -> %s (stored=%v, lang=%s); palette=%v search=%v newTask=%v tasksRoute=%v shortcuts=%v escapeClosed=%v; fileDrop over=%v name=%q storageKey=%q bytesMatch=%v; cardDrag setData=%v status=%s -> %s order=%v -> %v; restore route=%s id=%q tab=%q",
		observation.MediaMatches,
		observation.InitialTheme,
		observation.FirstTheme,
		observation.SecondTheme,
		observation.ThemeStored,
		observation.InitialLanguage,
		observation.CurrentLanguage,
		observation.LanguageStored,
		observation.CurrentLanguage,
		observation.PaletteOpened,
		observation.SearchOpened,
		observation.NewTaskOpened,
		observation.TaskRoute,
		observation.ShortcutsOpened,
		observation.EscapeClosed,
		observation.FileDropOver,
		observation.FileDropName,
		observation.FileDropStorageKey,
		observation.FileDropBytesMatch,
		observation.CardDropSetData,
		observation.CardStatusBefore,
		observation.CardStatusAfter,
		observation.CardOrderBefore,
		observation.CardOrderAfter,
		observation.OriginalRoute,
		observation.OriginalRouteID,
		observation.OriginalRouteTab,
	)

	restore, err := json.Marshal(map[string]string{
		"theme":    observation.InitialTheme,
		"language": observation.InitialLanguage,
		"route":    observation.OriginalRoute,
		"routeID":  observation.OriginalRouteID,
		"routeTab": observation.OriginalRouteTab,
	})
	if err != nil {
		return fmt.Errorf("encode desktop feature restore state: %w", err)
	}
	value, err = page.EvalContext(ctx, `
		const original = `+string(restore)+`;
		const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
		async function waitFor(predicate, label, timeout = 4000) {
			const deadline = Date.now() + timeout;
			while (Date.now() < deadline) {
				const value = await predicate();
				if (value) return value;
				await sleep(40);
			}
			throw Error('timed out restoring ' + label);
		}
		const key = value => document.dispatchEvent(new KeyboardEvent('keydown', { key: value, bubbles: true, cancelable: true }));
		const click = selector => {
			const target = document.querySelector(selector);
			if (!target) throw Error('missing restore control: ' + selector);
			target.click();
			return target;
		};
		const prefs = () => JSON.parse(localStorage.getItem('moss.v2') || '{}').prefs || {};
		async function closeOverlays() {
			for (let i = 0; i < 8 && document.querySelector('.palette,.modal,.pop'); i += 1) {
				key('Escape');
				await sleep(30);
			}
			if (document.querySelector('.drawer')) {
				key('Escape');
				await sleep(30);
			}
		}
		await closeOverlays();
		key('g');
		key('s');
		await waitFor(() => document.querySelector('.set-nav'), 'settings navigation');
		click('.set-nav [data-sec="language"]');
		const languageSelect = await waitFor(() => document.querySelector('select[data-k="language"]'), 'language select');
		languageSelect.value = original.language;
		languageSelect.dispatchEvent(new Event('change', { bubbles: true }));
		await waitFor(() => document.documentElement.lang === original.language && prefs().language === original.language, 'original language');
		click('.set-nav [data-sec="appearance"]');
		const themeCard = await waitFor(() => document.querySelector('[data-a="setTheme"][data-v="' + CSS.escape(original.theme) + '"]'), 'theme option');
		themeCard.click();
		await waitFor(() => prefs().theme === original.theme, 'original theme');
		if (original.route === 'project' && original.routeID) {
			click('.side .sitem[data-r="project"][data-id="' + CSS.escape(original.routeID) + '"]:not([data-tab])');
			await waitFor(() => document.querySelector('.tabs'), 'project route');
			if (original.routeTab) {
				click('.tabs .tab[data-tab="' + CSS.escape(original.routeTab) + '"]');
			}
		} else if (original.route === 'settings') {
			key('g');
			key('s');
			await waitFor(() => document.querySelector('.set-nav'), 'settings route');
			if (original.routeTab) {
				click('.set-nav [data-sec="' + CSS.escape(original.routeTab) + '"]');
			}
		} else {
			click('.side .sitem[data-r="' + CSS.escape(original.route) + '"]');
		}
		await waitFor(() => document.querySelector('.side .sitem.on[data-r="' + CSS.escape(original.route) + '"]'), 'original route');
		window.dispatchEvent(new Event('pagehide'));
		await waitFor(() => prefs().theme === original.theme && prefs().language === original.language, 'restored preference storage');
		return true;
	`)
	if err != nil {
		return fmt.Errorf("restore MyGo desktop feature state: %w", err)
	}
	if value != true {
		return errors.New("MyGo desktop feature restore returned an unexpected result")
	}
	if err := waitForDevicePreferences(ctx, map[string]string{
		"theme":    observation.InitialTheme,
		"language": observation.InitialLanguage,
	}); err != nil {
		return err
	}
	log.Printf("smoke desktop features restore: theme=%s language=%s route=%s id=%q tab=%q", observation.InitialTheme, observation.InitialLanguage, observation.OriginalRoute, observation.OriginalRouteID, observation.OriginalRouteTab)
	return nil
}

func syncSmokeLanguageBaseline(ctx context.Context, page *mygo.Page) error {
	state, found, err := readDeviceState(profileOptions().ElectronUserData)
	if err != nil || !found {
		state, found, err = readDeviceState(userDataDirectory())
		if err != nil || !found {
			return nil
		}
	}
	language, ok := state.Prefs["language"].(string)
	if !ok || language == "" {
		return nil
	}
	value, err := page.EvalContext(ctx, fmt.Sprintf(`
		const target = %q;
		const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
		async function waitFor(predicate, label, timeout = 4000) {
			const deadline = Date.now() + timeout;
			while (Date.now() < deadline) {
				const value = await predicate();
				if (value) return value;
				await sleep(40);
			}
			throw Error('timed out waiting for ' + label);
		}
		const key = value => document.dispatchEvent(new KeyboardEvent('keydown', { key: value, bubbles: true, cancelable: true }));
		const click = selector => {
			const element = document.querySelector(selector);
			if (!element) throw Error('missing language baseline control: ' + selector);
			element.click();
		};
		const prefs = () => JSON.parse(localStorage.getItem('moss.v2') || '{}').prefs || {};
		if (prefs().language === target) return { changed: false, language: prefs().language };
		for (let i = 0; i < 8 && document.querySelector('.palette,.modal,.pop'); i += 1) {
			key('Escape');
			await sleep(30);
		}
		if (document.querySelector('.drawer')) {
			key('Escape');
			await sleep(30);
		}
		key('g');
		key('s');
		await waitFor(() => document.querySelector('.set-nav'), 'settings navigation');
		click('.set-nav [data-sec="language"]');
		const select = await waitFor(() => document.querySelector('select[data-k="language"]'), 'language select');
		select.value = target;
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await waitFor(() => document.documentElement.lang === target && prefs().language === target, 'language baseline');
		window.dispatchEvent(new Event('pagehide'));
		return { changed: true, language: prefs().language };
	`, language))
	if err != nil {
		return fmt.Errorf("sync MyGo smoke language baseline: %w", err)
	}
	result, ok := value.(map[string]any)
	if !ok {
		return errors.New("language baseline returned an unexpected result")
	}
	if result["changed"] == true {
		log.Printf("smoke desktop features baseline: aligned WebView language to disposable profile language=%s", language)
	}
	return nil
}

func waitForDevicePreferences(ctx context.Context, expected map[string]string) error {
	deadline := time.Now().Add(5 * time.Second)
	var last deviceState
	for {
		state, found, err := readDeviceState(userDataDirectory())
		if err == nil && found {
			last = state
			matches := true
			for key, want := range expected {
				got, ok := state.Prefs[key].(string)
				if !ok || got != want {
					matches = false
					break
				}
			}
			if matches {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("device-state.json did not persist preferences %v: found=%v prefs=%v err=%v", expected, last.Prefs != nil, last.Prefs, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func verifyBlobDownload(ctx context.Context, page *mygo.Page) error {
	directory, err := os.MkdirTemp("", "moss-smoke-download-")
	if err != nil {
		return fmt.Errorf("create download temp directory: %w", err)
	}
	defer os.RemoveAll(directory)
	path := filepath.Join(directory, "moss-smoke-export.json")
	content := `{"format":"moss-backup","version":1}`
	type willEvent struct {
		URL           string
		SuggestedName string
		Path          string
	}
	will := make(chan willEvent, 1)
	done := make(chan *mygo.Download, 1)
	offWill := page.OnWillDownload(func(event *mygo.DownloadEvent) {
		event.Path = path
		select {
		case will <- willEvent{URL: event.URL, SuggestedName: event.SuggestedName, Path: event.Path}:
		default:
		}
	})
	defer offWill()
	offDone := page.OnDownloadDone(func(download *mygo.Download) {
		select {
		case done <- download:
		default:
		}
	})
	defer offDone()
	if _, err := page.EvalContext(ctx, `
		const blob = new Blob([JSON.stringify({ format: 'moss-backup', version: 1 })], { type: 'application/json' });
		const url = URL.createObjectURL(blob);
		const a = document.createElement('a');
		a.href = url;
		a.download = 'moss-smoke-export.json';
		document.body.appendChild(a);
		a.click();
		a.remove();
		setTimeout(() => URL.revokeObjectURL(url), 1000);
		return true;
	`); err != nil {
		return fmt.Errorf("trigger blob download: %w", err)
	}
	var started willEvent
	select {
	case started = <-will:
	case <-ctx.Done():
		return fmt.Errorf("wait for OnWillDownload: %w", ctx.Err())
	case <-time.After(5 * time.Second):
		return errors.New("OnWillDownload was not triggered for a blob: URL download")
	}
	if started.SuggestedName != "moss-smoke-export.json" {
		return fmt.Errorf("download suggested name = %q, want %q", started.SuggestedName, "moss-smoke-export.json")
	}
	if filepath.Clean(started.Path) != filepath.Clean(path) {
		return fmt.Errorf("download destination = %q, want temp path %q", started.Path, path)
	}
	var finished *mygo.Download
	select {
	case finished = <-done:
	case <-ctx.Done():
		return fmt.Errorf("wait for OnDownloadDone: %w", ctx.Err())
	case <-time.After(5 * time.Second):
		return errors.New("OnDownloadDone was not triggered for a blob: URL download")
	}
	if finished.Err != nil {
		return fmt.Errorf("download failed: %w", finished.Err)
	}
	if filepath.Clean(finished.Path) != filepath.Clean(path) {
		return fmt.Errorf("finished download path = %q, want temp path %q", finished.Path, path)
	}
	data, err := os.ReadFile(finished.Path)
	if err != nil {
		return fmt.Errorf("read downloaded export: %w", err)
	}
	if string(data) != content {
		return fmt.Errorf("downloaded export = %q, want %q", data, content)
	}
	if err := os.Remove(finished.Path); err != nil {
		return fmt.Errorf("remove downloaded export: %w", err)
	}
	log.Printf("smoke export: suggestedName=%q path=%q err=%v bytes=%d", started.SuggestedName, finished.Path, finished.Err, len(data))
	return nil
}

func verifyFileImportPrimitives(ctx context.Context, page *mygo.Page) error {
	value, err := page.EvalContext(ctx, `
		const json = JSON.stringify({ format: 'moss-backup', version: 1 });
		const input = document.createElement('input');
		input.type = 'file';
		input.accept = 'application/json,.json';
		document.body.appendChild(input);
		const hasFileList = input.files instanceof FileList;
		const typeIsFile = input.type === 'file';
		const transfer = new DataTransfer();
		transfer.items.add(new File([json], 'x.json', { type: 'application/json' }));
		input.files = transfer.files;
		const count = input.files.length;
		const selectedText = count === 1 ? await input.files[0].text() : '';
		const file = new File([json], 'x.json', { type: 'application/json' });
		const fileText = await file.text();
		const buffer = await file.arrayBuffer();
		const decoded = new TextDecoder().decode(buffer);
		input.remove();
		return { hasFileList, typeIsFile, count, selectedText, fileText, decoded, byteLength: buffer.byteLength };
	`)
	if err != nil {
		return fmt.Errorf("verify file import primitives: %w", err)
	}
	result, ok := value.(map[string]any)
	if !ok {
		return errors.New("file import smoke returned an unexpected result")
	}
	if result["hasFileList"] != true {
		return errors.New("input.files is not a FileList")
	}
	if result["typeIsFile"] != true {
		return fmt.Errorf("input.type = %v, want file", result["typeIsFile"])
	}
	if result["count"] != float64(1) {
		return fmt.Errorf("input.files.length = %v, want 1", result["count"])
	}
	const json = `{"format":"moss-backup","version":1}`
	if result["selectedText"] != json {
		return fmt.Errorf("input.files[0].text() = %q, want %q", result["selectedText"], json)
	}
	if result["fileText"] != json {
		return fmt.Errorf("File.text() = %q, want %q", result["fileText"], json)
	}
	if result["decoded"] != json {
		return fmt.Errorf("File.arrayBuffer() decoded = %q, want %q", result["decoded"], json)
	}
	if result["byteLength"] != float64(len(json)) {
		return fmt.Errorf("File.arrayBuffer().byteLength = %v, want %d", result["byteLength"], len(json))
	}
	log.Printf("smoke import primitives: FileList=%v type=%v files=%v text=%q arrayBuffer=%v bytes=%v", result["hasFileList"], result["typeIsFile"], result["count"], result["selectedText"], result["decoded"], result["byteLength"])
	return nil
}

func verifySnapshotImport(ctx context.Context, page *mygo.Page) error {
	value, err := page.EvalContext(ctx, `
		const bridge = window.mossDesktop;
		const before = await bridge.snapshot();
		if (!before.tasks.length) throw Error('snapshot import needs an existing task');
		const task = structuredClone(before.tasks[0]);
		task.id = 'smoke-import-' + crypto.randomUUID();
		task.title = 'Imported smoke task';
		task.status = 'todo';
		const next = structuredClone(before);
		next.tasks = [...before.tasks, task];
		await bridge.replaceSnapshot(next);
		const after = await bridge.snapshot();
		if (!after.tasks.some(item => item.id === task.id && item.title === 'Imported smoke task')) throw Error('imported task missing after replaceSnapshot');
		for (const item of before.tasks) {
			if (!after.tasks.some(current => current.id === item.id)) throw Error('replaceSnapshot dropped task ' + item.id);
		}
		return { id: task.id, before: before.tasks.length, after: after.tasks.length };
	`)
	if err != nil {
		return fmt.Errorf("verify snapshot import: %w", err)
	}
	result, ok := value.(map[string]any)
	if !ok {
		return errors.New("snapshot import smoke returned an unexpected result")
	}
	log.Printf("smoke import round trip: id=%v before=%v after=%v", result["id"], result["before"], result["after"])
	return nil
}

func waitForOpenTask(ctx context.Context, main *mygo.Window, taskID string) error {
	deadline := time.Now().Add(3500 * time.Millisecond)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if main.IsVisible() {
			value, err := main.Page().EvalContext(ctx, "window.__smokeOpenTask")
			if err == nil && value == taskID {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("main window did not become visible and receive the tray openTask event")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitForDesktopBridge(ctx context.Context, page *mygo.Page) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		value, err := page.EvalContext(ctx, "document.readyState === 'complete' && !!window.mossDesktop")
		if err == nil && value == true {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("desktop bridge did not load at " + page.URL())
		case <-ticker.C:
		}
	}
}
