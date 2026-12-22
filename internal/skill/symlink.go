package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProjectLink is the first symlink among the directories between the repository
// root and an agent's project SKILL.md (the agent directory, `skills`, `deck`),
// and false when none of them is one. A cloned repository can plant such a link,
// so deck writes no project copy through it. root itself and what lies above it
// are the user's own paths and are not looked at, and neither is SKILL.md: the
// rename WriteFile ends with replaces a link there instead of following it.
func ProjectLink(root, agent string) (string, bool) {
	dir := root
	for _, part := range strings.Split(filepath.Join(projectDirs[agent], filepath.Dir(file)), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			// Nothing there, or nothing WriteFile can go through either.
			return "", false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return dir, true
		}
	}
	return "", false
}

// LinkError is why a project copy behind the symlinked directory link is not
// written.
func LinkError(link string) error {
	return fmt.Errorf("%s is a symlink, and deck writes no project copy through one", link)
}
