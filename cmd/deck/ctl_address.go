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
A session of another profile is <profile>/<name> or <profile>/#<id>; the call
then does what "deck <profile> -ctl <verb> <name>" does. When the profile
exists, <profile>/#<id> is only ever an address. A <profile>/<name> that is also
the whole name of a session in the call's own profile is ambiguous: exit 4 with
nothing done, and stderr gives the #<id> form of both.`

// ctlTarget is the session a <session> argument names: inv acts on the profile
// that holds it, with that profile's settings and open store. The zero value is
// no session.
type ctlTarget struct {
	inv      ctlInvocation
	settings config.Settings
	db       *store.Store
	session  store.Session
}

// found reports whether the lookup found a session; its db is then open.
func (t ctlTarget) found() bool { return t.db != nil }

// close closes the store of a target that has one.
func (t ctlTarget) close() {
	if t.db != nil {
		_ = t.db.Close()
	}
}

// openCtlSession resolves <session> (SPEC §3.4). With an existing profile,
// <profile>/#<id> is looked up in that profile only, and <profile>/<name> both
// there and as a whole name in the call's own profile; any other ref is looked
// up in the call's own profile only. A session's name can come from its agent,
// so a ref that finds two sessions is refused rather than guessed. A code other
// than 0 was already reported; with 0 the caller owes db.Close.
func openCtlSession(inv ctlInvocation, ref string) (ctlTarget, int) {
	address, code := readCtlAddress(inv, ref)
	if code != 0 {
		return ctlTarget{}, code
	}
	var addressed, local ctlTarget
	if address.exists {
		if addressed, code = lookCtlSession(address.inv, address.rest); code != 0 {
			return ctlTarget{}, code
		}
	}
	if !address.byID() {
		if local, code = lookCtlSession(inv, ref); code != 0 {
			addressed.close()
			return ctlTarget{}, code
		}
	}
	return chooseCtlTarget(inv, ref, address, addressed, local)
}

// chooseCtlTarget settles on the one session ref found, and closes the store of
// any other. None is exit 3, two different ones are exit 4.
func chooseCtlTarget(inv ctlInvocation, ref string, address ctlAddress, addressed, local ctlTarget) (ctlTarget, int) {
	switch {
	case addressed.found() && local.found():
		local.close()
		if addressed.session.ID == local.session.ID && addressed.settings.Paths.StateDB == local.settings.Paths.StateDB {
			return addressed, 0
		}
		addressed.close()
		return ctlTarget{}, ctlFail(inv, ctlExitRefused, "session %q is ambiguous: a session of this profile has that name, and profile %q has the session it addresses; use %s or %s",
			ref, address.inv.profile, ctlShellQuote("#"+local.session.ID), ctlShellQuote(address.inv.profile+"/#"+addressed.session.ID))
	case addressed.found():
		return addressed, 0
	case local.found():
		return local, 0
	case address.missing != "":
		return ctlTarget{}, ctlFail(inv, ctlExitNotFound, "no session %q: no profile %q", ref, address.missing)
	}
	return ctlTarget{}, ctlFail(inv, ctlExitNotFound, "no session %q", ref)
}

// ctlShellQuote single-quotes s as one word of a POSIX shell.
func ctlShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// resolveCtlSession is openCtlSession for a verb that opens its own store, or
// none: the target comes back with its store closed.
func resolveCtlSession(inv ctlInvocation, ref string) (ctlTarget, int) {
	target, code := openCtlSession(inv, ref)
	if code == 0 {
		target.close()
	}
	return target, code
}

// lookCtlSession looks ref up in the profile of inv by exact name or #<id>. A
// code other than 0 was already reported. Only a session that was found comes
// with an open store, which the caller then owes db.Close.
func lookCtlSession(inv ctlInvocation, ref string) (ctlTarget, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return ctlTarget{}, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	// Opening the store would create it. A profile without one holds no
	// session, and a lookup that finds nothing creates nothing (SPEC §3.4).
	if _, err := os.Stat(settings.Paths.StateDB); errors.Is(err, fs.ErrNotExist) {
		return ctlTarget{}, 0
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return ctlTarget{}, code
	}
	session, found, err := findCtlSession(context.Background(), db, ref)
	if err != nil {
		_ = db.Close()
		return ctlTarget{}, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		_ = db.Close()
		return ctlTarget{}, 0
	}
	return ctlTarget{inv: inv, settings: settings, db: db, session: session}, 0
}

// ctlAddress is a ref read as <profile>/<rest>. The zero value is a ref that is
// no address.
type ctlAddress struct {
	exists  bool          // the profile exists
	inv     ctlInvocation // the call made in that profile, when it exists
	rest    string        // what to look up there
	missing string        // the profile, when it does not exist
}

// byID reports whether the address is <profile>/#<id> of an existing profile,
// which is never looked up as a name.
func (a ctlAddress) byID() bool { return a.exists && strings.HasPrefix(a.rest, "#") }

// readCtlAddress reads ref as an address: a valid profile name before the first
// "/", and the rest. Nothing is created; a code other than 0 was already
// reported.
func readCtlAddress(inv ctlInvocation, ref string) (ctlAddress, int) {
	profile, rest, slash := strings.Cut(ref, "/")
	if !slash || config.ValidateProfileName(profile) != nil {
		return ctlAddress{}, 0
	}
	exists, err := config.ProfileExists(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		return ctlAddress{}, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !exists {
		return ctlAddress{missing: profile}, 0
	}
	inv.profile = profile
	return ctlAddress{exists: true, inv: inv, rest: rest}, 0
}
