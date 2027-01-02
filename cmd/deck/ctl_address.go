package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlAddressUsage words the address form in the usage of a verb that takes it
// (SPEC §3.4).
const ctlAddressUsage = `
A session of another profile is <profile>/<name> or <profile>/#<id>. The call's
own profile is looked up first; the call then does what
"deck <profile> -ctl <verb> <name>" does.`

// ctlTarget is the session a <session> argument names: inv acts on the profile
// that holds it, with that profile's settings and open store.
type ctlTarget struct {
	inv      ctlInvocation
	settings config.Settings
	db       *store.Store
	session  store.Session
}

// openCtlSession resolves <session>: the whole of ref in the call's own profile
// first, and only when that finds nothing, ref as the address
// <profile>/<name> or <profile>/#<id> (SPEC §3.4). A code other than 0 was
// already reported; with 0 the caller owes db.Close.
func openCtlSession(inv ctlInvocation, ref string) (ctlTarget, int) {
	target, found, code := lookCtlSession(inv, ref)
	if code != 0 || found {
		return target, code
	}
	addressed, rest, code := ctlAddressed(inv, ref)
	if code != 0 {
		return ctlTarget{}, code
	}
	target, found, code = lookCtlSession(addressed, rest)
	if code != 0 || found {
		return target, code
	}
	return ctlTarget{}, ctlFail(inv, ctlExitNotFound, "no session %q", ref)
}

// resolveCtlSession is openCtlSession for a verb that opens its own store, or
// none: the target comes back with its store closed.
func resolveCtlSession(inv ctlInvocation, ref string) (ctlTarget, int) {
	target, code := openCtlSession(inv, ref)
	if code == 0 {
		_ = target.db.Close()
	}
	return target, code
}

// lookCtlSession looks ref up in the profile of inv by exact name or #<id>. A
// code other than 0 was already reported. Only a session that was found comes
// with an open store, which the caller then owes db.Close.
func lookCtlSession(inv ctlInvocation, ref string) (ctlTarget, bool, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return ctlTarget{}, false, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	// Opening the store would create it. A profile without one holds no
	// session, and a lookup that finds nothing creates nothing (SPEC §3.4).
	if _, err := os.Stat(settings.Paths.StateDB); errors.Is(err, fs.ErrNotExist) {
		return ctlTarget{}, false, 0
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return ctlTarget{}, false, code
	}
	session, found, err := findCtlSession(context.Background(), db, ref)
	if err != nil {
		_ = db.Close()
		return ctlTarget{}, false, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		_ = db.Close()
		return ctlTarget{}, false, 0
	}
	return ctlTarget{inv: inv, settings: settings, db: db, session: session}, true, 0
}

// ctlAddressed reads ref as an address: the invocation on the profile before
// the first "/", and the rest to look up there. A ref that is no address, or
// names a profile that does not exist, is exit 3; nothing is created.
func ctlAddressed(inv ctlInvocation, ref string) (ctlInvocation, string, int) {
	profile, rest, slash := strings.Cut(ref, "/")
	if !slash || config.ValidateProfileName(profile) != nil {
		return inv, "", ctlFail(inv, ctlExitNotFound, "no session %q", ref)
	}
	exists, err := config.ProfileExists(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		return inv, "", ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !exists {
		return inv, "", ctlFail(inv, ctlExitNotFound, "no session %q: no profile %q", ref, profile)
	}
	inv.profile = profile
	return inv, rest, 0
}
