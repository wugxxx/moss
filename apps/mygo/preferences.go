package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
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

func transferDeviceState(source, destination string, replace bool) error {
	if source == "" || destination == "" {
		return nil
	}
	if !replace {
		_, found, err := readDeviceState(destination)
		if err != nil || found {
			return err
		}
	}
	state, found, err := readDeviceState(source)
	if err != nil || !found {
		return err
	}
	target := deviceStateFile
	if replace {
		target = "device-state.restore.json"
	}
	return writeJSONAtomic(filepath.Join(destination, target), state)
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
