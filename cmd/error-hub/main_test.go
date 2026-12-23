package main

import (
	"os"
	"testing"
)

func TestSettingCompatibility(t *testing.T) {
	t.Setenv("ERROR_HUB_SSO_ISSUER", "legacy")
	t.Setenv("TELEMETRY_SSO_ISSUER", "updated")
	if setting("SSO_ISSUER", "ERROR_HUB_SSO_ISSUER") != "updated" {
		t.Fatal("new setting must win")
	}
	t.Setenv("TELEMETRY_SSO_ISSUER", "")
	if setting("SSO_ISSUER", "ERROR_HUB_SSO_ISSUER") != "" {
		t.Fatal("explicit opt-out ignored")
	}
	if err := os.Unsetenv("TELEMETRY_SSO_ISSUER"); err != nil {
		t.Fatal(err)
	}
	if setting("SSO_ISSUER", "ERROR_HUB_SSO_ISSUER") != "legacy" {
		t.Fatal("old setting ignored")
	}
}
