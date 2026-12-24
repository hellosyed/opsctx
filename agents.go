// Package opsctx holds the guide for agents, so that the program can print it.
package opsctx

import _ "embed"

// Guide is AGENTS.md.
//
//go:embed AGENTS.md
var Guide string
