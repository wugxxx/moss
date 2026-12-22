package main

import (
	"path/filepath"
	"testing"
)

func TestDesktopLocale(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "simplified Chinese", value: "zh-CN", want: "zh-CN"},
		{name: "language only", value: "zh", want: "zh-CN"},
		{name: "script tag", value: "zh-Hans", want: "zh-CN"},
		{name: "English", value: "en", want: "en"},
		{name: "English region", value: "en-US", want: "en"},
		{name: "unsupported", value: "fr", want: ""},
		{name: "missing", value: nil, want: ""},
		{name: "non-string", value: 42, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := desktopLocale(test.value); got != test.want {
				t.Fatalf("desktopLocale(%v) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestStoredDesktopLocale(t *testing.T) {
	root := t.TempDir()
	if got := storedDesktopLocale(root); got != "" {
		t.Fatalf("missing device state locale = %q, want empty", got)
	}

	if err := writeJSONAtomic(filepath.Join(root, deviceStateFile), deviceState{
		Prefs: map[string]any{"language": "zh-CN"},
		Views: map[string]any{},
	}); err != nil {
		t.Fatalf("write device state: %v", err)
	}
	if got := storedDesktopLocale(root); got != "zh-CN" {
		t.Fatalf("stored device state locale = %q, want zh-CN", got)
	}
}
