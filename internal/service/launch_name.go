package service

import (
	"context"
	"strings"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// launchName is the name an adapter may hand to its agent for session: the
// row's name only when its provenance is 'user' (typed at create or set by a
// rename), and never a blank one. A derived or harness row yields "", so the
// agent keeps its own auto-title (R250). An empty NameSource is the in-memory
// spelling of 'user' that store.CreateSession normalises the same way.
//
// A name that came from the harness is data only (R253): a title adopted as
// explicit is frozen as name_source=user but keeps NameAdopted, so it never
// reaches a shell command or a launch/resume argv. Only a name entered in deck
// does.
func launchName(session store.Session) string {
	if session.NameAdopted {
		return ""
	}
	if session.NameSource != "" && session.NameSource != "user" {
		return ""
	}
	return strings.TrimSpace(session.Name)
}

// noteLaunchName records the name a launch passes to its agent as a sent name
// (SPEC §8). newConversation reports whether the launch argv is the adapter's
// Launch, not its Resume: an adapter that names only new conversations passes none then. A
// name that is typed after launch is recorded by the push that types it.
func (s Service) noteLaunchName(ctx context.Context, adapter agent.Adapter, session store.Session, newConversation func() bool) {
	if name, ok := argvName(adapter, session, newConversation); ok {
		s.noteSentName(ctx, adapter, session.ID, name)
	}
}

// endPushPassed ends the due push of a name the launched argv carried (SPEC
// §8, R538). It is called once the pane is up.
func (s Service) endPushPassed(ctx context.Context, adapter agent.Adapter, session store.Session, newConversation bool) {
	if name, ok := argvName(adapter, session, func() bool { return newConversation }); ok {
		_ = s.Store.EndPush(ctx, session.ID, name)
	}
}

// argvName is the name a launch of session passes in its argv, if it does.
func argvName(adapter agent.Adapter, session store.Session, newConversation func() bool) (string, bool) {
	mode := adapter.Capabilities().Name.LaunchName
	if mode != agent.NameLaunchFlag && (mode != agent.NameLaunchFlagNewSessionOnly || !newConversation()) {
		return "", false
	}
	return agent.SanitisePushName(session.Agent, launchName(session))
}
