package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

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
	name, err := ctlGroupArgName(name)
	if err != nil || name == "" {
		return ctlGroupResolution{}, err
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

// ctlGroupArgName is the trimmed `--group` value, "" for the default group (an
// empty value or "default" in any case); a control character anywhere is a
// usage error (ctlGroupRawCheck).
func ctlGroupArgName(name string) (string, error) {
	if err := ctlGroupRawCheck(name); err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if strings.EqualFold(name, ctlDefaultGroup) {
		return "", nil
	}
	return name, nil
}

// ctlGroupRawCheck refuses a group argument holding a control character
// anywhere, before any trimming (§11: "a control character anywhere"), so a
// trailing tab or newline can neither be trimmed into a valid name nor into
// "default" or the empty name. The refusal is the store validator's own, as a
// usage error (exit 2).
func ctlGroupRawCheck(name string) error {
	if strings.IndexFunc(name, unicode.IsControl) < 0 {
		return nil
	}
	_, err := store.ValidateGroupName(name)
	if err == nil {
		err = fmt.Errorf("group name %q contains a control character", name)
	}
	return ctlGroupUsageError{err}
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
