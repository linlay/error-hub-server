package main

import (
	"os"
	"testing"
)

func TestSettingCompatibility(t *testing.T) {
	t.Setenv("ERROR_MAPS_DIR", "legacy")
	t.Setenv("TELEMETRY_MAPS_DIR", "updated")
	if setting("MAPS_DIR", "ERROR_MAPS_DIR") != "updated" {
		t.Fatal("new setting must win")
	}
	t.Setenv("TELEMETRY_MAPS_DIR", "")
	if setting("MAPS_DIR", "ERROR_MAPS_DIR") != "" {
		t.Fatal("explicit opt-out ignored")
	}
	if err := os.Unsetenv("TELEMETRY_MAPS_DIR"); err != nil {
		t.Fatal(err)
	}
	if setting("MAPS_DIR", "ERROR_MAPS_DIR") != "legacy" {
		t.Fatal("old setting ignored")
	}
}
