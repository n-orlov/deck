package tmux

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
)

// PaneVariable answers one variable as the pane of a session that this process
// launched now would hold it, before the launch's own Env: what Create's
// new-session copies from this process for the update-environment option of a
// running server, over LaunchVariable. It starts no server.
func (c Client) PaneVariable(ctx context.Context, key string) (string, bool) {
	// From a deck pane new-session gets -E, and the pane variables are taken out
	// of the client's environment: neither is ever copied.
	if _, inPane := paneServerSocket(); !inPane && !slices.Contains(paneVariables, key) {
		names := c.updateEnvironment(ctx)
		value, set := os.LookupEnv(key)
		if set && slices.ContainsFunc(names, func(pattern string) bool { return matchesName(pattern, key) }) {
			return value, true
		}
		// A name the client does not have is removed from the session, under the
		// option's own spelling only: a wildcard that matches nothing removes none.
		if !set && slices.Contains(names, key) {
			return "", false
		}
	}
	return c.LaunchVariable(ctx, key)
}

// updateEnvironment is the update-environment option new sessions of this
// client's server get, none when no server runs: one that a launch starts has
// the launching process's environment already.
func (c Client) updateEnvironment(ctx context.Context) []string {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "show-options", "-gv", "update-environment").CombinedOutput()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
}

// patternToken is one element of an fnmatch(3) pattern, which is how tmux reads
// an update-environment name.
var patternToken = regexp.MustCompile(`(?s)\\.|\[[!^]?\]?(?:\[:[a-z]+:\]|[^\]])*\]|.`)

// matchesName is fnmatch(3) of pattern and a variable's name.
func matchesName(pattern, name string) bool {
	expression := patternToken.ReplaceAllStringFunc(pattern, func(token string) string {
		switch {
		case token == "*":
			return ".*"
		case token == "?":
			return "."
		case len(token) > 1 && token[0] == '\\':
			return regexp.QuoteMeta(token[1:])
		case strings.HasPrefix(token, "[!"):
			return "[^" + token[2:]
		case len(token) > 1 && token[0] == '[':
			return token
		}
		return regexp.QuoteMeta(token)
	})
	matcher, err := regexp.Compile("(?s)^(?:" + expression + ")$")
	return err == nil && matcher.MatchString(name)
}
