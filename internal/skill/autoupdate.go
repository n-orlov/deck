package skill

import (
	"errors"
	"os"
	"path/filepath"
)

// AutoUpdateOptions says where AutoUpdate looks and what it stamps.
type AutoUpdateOptions struct {
	// Version is the deck_version a rewritten copy is stamped with.
	Version string
	// User is the user's home directory; Getenv reads $CLAUDE_CONFIG_DIR,
	// $CODEX_HOME and $COPILOT_HOME (Home).
	User   string
	Getenv func(string) string
	// Cwd is the directory whose git root holds the project targets; empty
	// means no project targets.
	Cwd string
}

// Failure is a copy AutoUpdate found stale and could not rewrite.
type Failure struct {
	Path string
	Err  error
}

// AutoUpdateResult is what AutoUpdate did: the copies it rewrote and the ones
// it could not.
type AutoUpdateResult struct {
	Updated []string
	Failed  []Failure
}

// Empty reports that nothing was rewritten and nothing failed.
func (r AutoUpdateResult) Empty() bool { return len(r.Updated) == 0 && len(r.Failed) == 0 }

// AutoUpdate rewrites, for every user-global target and every project target
// under the git root of opts.Cwd, a copy that deck wrote, nobody edited and
// whose deck_hash differs from the bundled body. It never creates a copy where
// none exists and never touches a modified one, or one whose body is current. A
// stale project copy behind a symlinked directory is a Failure (ProjectLink).
func AutoUpdate(opts AutoUpdateOptions) AutoUpdateResult {
	var result AutoUpdateResult
	for _, target := range autoUpdateTargets(opts) {
		rewrote, err := updateIfStale(target, opts.Version)
		switch {
		case err != nil:
			result.Failed = append(result.Failed, Failure{Path: target.path, Err: err})
		case rewrote:
			result.Updated = append(result.Updated, target.path)
		}
	}
	return result
}

// autoUpdateTarget is one copy AutoUpdate considers. root and agent are set for
// a project target only.
type autoUpdateTarget struct {
	path, root, agent string
}

// writable refuses a project target reached through a symlinked directory. A
// user-global one may be: its links are the user's own.
func (t autoUpdateTarget) writable() error {
	if t.root == "" {
		return nil
	}
	if link, found := ProjectLink(t.root, t.agent); found {
		return LinkError(link)
	}
	return nil
}

// autoUpdateTargets is every copy AutoUpdate considers, each path once: a path
// both a user-global and a project target name is the user-global one.
func autoUpdateTargets(opts AutoUpdateOptions) []autoUpdateTarget {
	var targets []autoUpdateTarget
	seen := map[string]bool{}
	add := func(t autoUpdateTarget) {
		if !seen[t.path] {
			seen[t.path] = true
			targets = append(targets, t)
		}
	}
	for _, agent := range Agents {
		// A relative home (no user home directory, no override) would land in the cwd.
		if home := Home(agent, opts.User, opts.Getenv); filepath.IsAbs(home) {
			add(autoUpdateTarget{path: GlobalPath(home)})
		}
	}
	root, ok := GitRoot(opts.Cwd)
	if opts.Cwd == "" || !ok {
		return targets
	}
	for _, agent := range Agents {
		add(autoUpdateTarget{path: ProjectPath(root, agent), root: root, agent: agent})
	}
	return targets
}

// updateIfStale rewrites the target when it holds a stale, unmodified copy and
// says whether it did. A missing file, a modified copy and a current one are
// left as they are.
func updateIfStale(target autoUpdateTarget, version string) (bool, error) {
	path := target.path
	have, err := os.ReadFile(path) //nolint:gosec // G304: a skill path built from the agent homes and the git root
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	text := string(have)
	if !Unmodified(text) {
		return false, nil
	}
	if hash, _ := StampedHash(text); hash == Hash() {
		return false, nil
	}
	if err := target.writable(); err != nil {
		return false, err
	}
	if err := WriteFile(path, Stamped(version)); err != nil {
		return false, err
	}
	return true, nil
}

// WriteFile writes content at path through a temporary file and a rename,
// creating its directories.
func WriteFile(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".SKILL.md.*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(content)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}
