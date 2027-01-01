package main

import (
	"context"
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
	_ = target.db.Close()
	addressed, rest, code := ctlAddressed(inv, ref)
	if code != 0 {
		return ctlTarget{}, code
	}
	target, found, code = lookCtlSession(addressed, rest)
	if code != 0 || found {
		return target, code
	}
	_ = target.db.Close()
	return ctlTarget{}, ctlFail(inv, ctlExitNotFound, "no session %q", ref)
}

// lookCtlSession opens the profile of inv and looks ref up in it by exact name
// or #<id>. A code other than 0 was already reported; with 0 the caller owes
// db.Close, whether or not the session was found.
func lookCtlSession(inv ctlInvocation, ref string) (ctlTarget, bool, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return ctlTarget{}, false, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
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
	return ctlTarget{inv: inv, settings: settings, db: db, session: session}, found, 0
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
