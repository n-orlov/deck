package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlDefaultGroup is the reserved name of the implicit default group (SPEC §11).
const ctlDefaultGroup = "default"

// errCtlGroupUnknown is what --group-strict reports for a group that does not
// exist: exit 2, nothing created.
var errCtlGroupUnknown = errors.New("no such group")

// ctlGroupUsageError marks a --group value that no group can hold (the §11
// validator refused it): a usage error, exit 2.
type ctlGroupUsageError struct{ error }

// ctlGroupResolution is where `new --group` puts the session: ID is nil for the
// default group, Created says this call created the group, Name is its name.
type ctlGroupResolution struct {
	ID      *int64
	Name    string
	Created bool
}

// resolveCtlGroup maps `new --group`'s value onto the group id the create
// service takes: nil (the default group) for an empty value or "default" in any
// case, else the id of the group of that name. A group that does not exist is
// created (R450), once the name passes the §11 validator, unless strict, which
// is errCtlGroupUnknown with nothing created.
func resolveCtlGroup(settings config.Settings, name string, strict bool) (ctlGroupResolution, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, ctlDefaultGroup) {
		return ctlGroupResolution{}, nil
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		return ctlGroupResolution{}, fmt.Errorf("open state database: %w", err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return ctlGroupResolution{}, err
	}
	if id, err := findCtlGroup(groups, name); err == nil {
		return ctlGroupResolution{ID: id, Name: name}, nil
	}
	if strict {
		return ctlGroupResolution{}, fmt.Errorf("no group %q (--group-strict: nothing was created): %w", name, errCtlGroupUnknown)
	}
	valid, err := store.ValidateGroupName(name)
	if err != nil {
		return ctlGroupResolution{}, ctlGroupUsageError{err}
	}
	group, created, err := ctlEnsureGroup(ctx, db, valid)
	if err != nil {
		return ctlGroupResolution{}, err
	}
	return ctlGroupResolution{ID: &group.ID, Name: group.Name, Created: created}, nil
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
	return nil, fmt.Errorf("no group %q: %w", name, errCtlGroupUnknown)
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
