package agent

import (
	"path/filepath"
	"regexp"
)

// claudeProjectOutside matches every character Claude Code does not keep in the
// name of a project folder.
var claudeProjectOutside = regexp.MustCompile(`[^A-Za-z0-9]`)

// ClaudeProjectDir is the name of the folder under <config root>/projects that
// Claude Code keeps the conversations of the directory cwd in: the path with
// every character outside [A-Za-z0-9] written as "-".
func ClaudeProjectDir(cwd string) string {
	return claudeProjectOutside.ReplaceAllString(cwd, "-")
}

// claudeTranscriptCandidates lists where the conversation's transcript can be
// under Claude's config root: in the folder of the cleaned working directory
// and, when that directory is reached through a link, in the folder of the
// directory it resolves to (which is what a process started there sees as its
// cwd). The working directory is cleaned first because Claude names the folder
// after the cleaned path; an empty one stays empty, not ".".
func claudeTranscriptCandidates(root, cwd, conversationID string) []string {
	var cwds []string
	if cwd != "" {
		cwd = filepath.Clean(cwd)
		if resolved, err := filepath.EvalSymlinks(cwd); err == nil && resolved != cwd {
			cwds = []string{resolved}
		}
	}
	cwds = append([]string{cwd}, cwds...)
	paths := make([]string, len(cwds))
	for i, dir := range cwds {
		paths[i] = filepath.Join(root, "projects", ClaudeProjectDir(dir), conversationID+".jsonl")
	}
	return paths
}

// claudeTranscriptAt picks among the candidates of claudeTranscriptCandidates:
// the first where there is a transcript, else the first one. The state is
// transcriptAbsent only when nothing is at any of them, and transcriptUnknown
// when none holds one and a lookup failed.
func claudeTranscriptAt(candidates []string) (string, transcriptState) {
	found := transcriptAbsent
	for _, path := range candidates {
		switch state := transcriptStateAt(path); {
		case state.exists():
			return path, state
		case state == transcriptUnknown:
			found = transcriptUnknown
		}
	}
	return candidates[0], found
}
