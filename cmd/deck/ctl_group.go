package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlDefaultGroup is the reserved name of the implicit default group (SPEC §11).
const ctlDefaultGroup = "default"

// resolveCtlGroup maps `new --group`'s value onto the group id the create
// service takes: nil (the default group) for an empty value or "default" in any
// case, else the id of the existing group of that name. An unknown name is an
// error and creates nothing: a group is never created implicitly.
func resolveCtlGroup(settings config.Settings, name string) (*int64, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, ctlDefaultGroup) {
		return nil, nil
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		return nil, fmt.Errorf("open state database: %w", err)
	}
	defer func() { _ = db.Close() }()
	groups, err := db.ListGroups(context.Background())
	if err != nil {
		return nil, err
	}
	return findCtlGroup(groups, name)
}

// findCtlGroup is the id of the group called name, matched as the groups table
// matches (COLLATE NOCASE folds ASCII letters only).
func findCtlGroup(groups []store.Group, name string) (*int64, error) {
	for _, g := range groups {
		if asciiFoldEqual(g.Name, name) {
			id := g.ID
			return &id, nil
		}
	}
	return nil, fmt.Errorf("no group %q: new does not create groups", name)
}

// asciiFoldEqual reports whether a and b are equal when only the ASCII letters
// are folded, as SQLite's NOCASE collation folds them.
func asciiFoldEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}
	return true
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
