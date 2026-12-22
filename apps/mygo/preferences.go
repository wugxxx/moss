package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

const deviceStateFile = "device-state.json"

type deviceState struct {
	Prefs     map[string]any `json:"prefs"`
	Views     map[string]any `json:"views"`
	Collapsed bool           `json:"collapsed"`
}

type DevicePreferences struct{}

var deviceStateMu sync.Mutex

func (DevicePreferences) Save(ctx context.Context, raw string) error {
	page := mygo.CallerPage(ctx)
	if page == nil || !isAppURL(page.URL()) || len(raw) > 1024*1024 {
		return errors.New("invalid desktop preferences request")
	}
	var state deviceState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return err
	}
	if state.Prefs == nil {
		return errors.New("desktop preferences are missing")
	}
	deviceStateMu.Lock()
	defer deviceStateMu.Unlock()
	return writeJSONAtomic(filepath.Join(userDataDirectory(), deviceStateFile), state)
}

func readDeviceState(root string) (deviceState, bool, error) {
	var state deviceState
	if root == "" {
		return state, false, nil
	}
	found, err := readJSONFile(filepath.Join(root, deviceStateFile), &state)
	return state, found && state.Prefs != nil, err
}

func transferDeviceState(source, destination string) error {
	if source == "" || destination == "" {
		return nil
	}
	_, found, err := readDeviceState(destination)
	if err != nil || found {
		return err
	}
	state, found, err := readDeviceState(source)
	if err != nil || !found {
		return err
	}
	return writeJSONAtomic(filepath.Join(destination, deviceStateFile), state)
}

func deviceStatePreload(root string) string {
	state, found, err := readDeviceState(root)
	if err != nil || !found {
		return ""
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return ""
	}
	value, _ := json.Marshal(string(encoded))
	return "try { if (!localStorage.getItem('moss.v2')) localStorage.setItem('moss.v2', " + string(value) + "); } catch {}\n"
}

func desktopLocale(value any) string {
	language, ok := value.(string)
	if !ok {
		return ""
	}
	language = strings.ToLower(strings.TrimSpace(language))
	switch {
	case language == "zh" || strings.HasPrefix(language, "zh-"):
		return "zh-CN"
	case language == "en" || strings.HasPrefix(language, "en-"):
		return "en"
	default:
		return ""
	}
}

func storedDesktopLocale(root string) string {
	state, found, err := readDeviceState(root)
	if err != nil || !found {
		return ""
	}
	return desktopLocale(state.Prefs["language"])
}

func trayLocale(root string) string {
	if locale := storedDesktopLocale(root); locale != "" {
		return locale
	}
	for _, tag := range mygo.App.PreferredLanguages() {
		if locale := desktopLocale(tag); locale != "" {
			return locale
		}
	}
	return mygo.App.Locale()
}
