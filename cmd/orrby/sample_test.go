//go:build !addontest

package main

import "testing"

const sampleBuilt = false

func sampleCommands(*testing.T, []string, string, *syncBuffer) {}
