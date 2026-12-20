//go:build !embed_ui

// Package ui provides the embedded console in release builds.
// Without the embed_ui tag, run the Vite development server separately.
package ui

import "io/fs"

func Assets() fs.FS { return nil }
