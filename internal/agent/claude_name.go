package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// claudeTailBytes bounds how much of a transcript's end ReadName reads. A
// transcript grows without bound; the title records are appended as the
// session goes, so the end of the file is where the current one lives.
const claudeTailBytes = 512 * 1024

// claudePlaceholderTitle is the pane title Claude shows before it has a real
// one.
const claudePlaceholderTitle = "Claude Code"

// claudeOpen opens a file for ReadName. It is a seam so a test can record
// every path ReadName touches. It refuses anything that is not a regular
// file (a FIFO, a socket, a device, a symlink) before reading: it Lstats the
// path, then opens it O_NONBLOCK|O_NOFOLLOW so a file swapped in after the
// Lstat cannot block the open or redirect it, and checks the opened file again.
var claudeOpen = func(path string) (io.ReadSeekCloser, int64, error) {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		if err == nil {
			err = os.ErrInvalid
		}
		return nil, 0, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: read-only; path is a regular .jsonl, opened without following a link or blocking, and never executed
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, os.ErrInvalid
	}
	return f, info.Size(), nil
}

// ReadName returns Claude's current name for the conversation: the last
// custom-title or agent-name record in the tail of the transcript (the path
// the hook named, else the conversation's own transcript), else the last
// ai-title record there, else the pane title with Claude's glyph prefix
// stripped. custom-title and agent-name are names a human chose (explicit); an
// ai-title and a pane title are not. in.Answered is set when the transcript
// could be read, and in.Record to the record a chosen name came from.
// ~/.claude/sessions/<pid>.json is never opened.
func (Claude) ReadName(in NameProbeInput) (string, bool, bool) {
	if path := claudeNamePath(in); path != "" {
		if tail, read := claudeReadTitles(path); read {
			if in.Answered != nil {
				*in.Answered = true
			}
			if name, explicit, line, ok := claudeLastTitle(tail.lines); ok {
				if explicit && in.Record != nil {
					*in.Record = tail.record(line)
				}
				return name, explicit, true
			}
		}
	}
	if in.PaneTitle == nil {
		return "", false, false
	}
	title := claudePaneName(in.PaneTitle())
	return title, false, title != ""
}

// claudeNamePath is the transcript file to read: the hook's path when it is
// usable, else the path Claude derives from the cwd and the conversation id.
// The hook's path is usable only when it is an absolute, existing, regular
// .jsonl file whose symlink-resolved path lies inside the Claude projects root
// (<claude config dir>/projects); a missing file, a link and a non-regular file
// fall back to the derived path (R271, R279).
func claudeNamePath(in NameProbeInput) string {
	root := claudeConfigRoot(in)
	if root != "" && filepath.IsAbs(in.TranscriptPath) && filepath.Ext(in.TranscriptPath) == ".jsonl" {
		if path := filepath.Clean(in.TranscriptPath); claudeTranscriptConfined(path, filepath.Join(root, "projects")) {
			return path
		}
	}
	if !safeConversationID(in.ConversationID) || in.CWD == "" || root == "" {
		return ""
	}
	project := strings.ReplaceAll(filepath.Clean(in.CWD), string(filepath.Separator), "-")
	return filepath.Join(root, "projects", project, in.ConversationID+".jsonl")
}

// claudeConfigRoot is Claude's config directory: the session's
// CLAUDE_CONFIG_DIR, else <Home>/.claude; empty when neither is known.
func claudeConfigRoot(in NameProbeInput) string {
	if root := in.Env[claudeConfigDirKey]; root != "" {
		return root
	}
	if in.Home == "" {
		return ""
	}
	return filepath.Join(in.Home, ".claude")
}

// claudeTranscriptConfined reports whether path (already cleaned) may be read
// as the hook's transcript: it lies lexically inside projects, it exists, its
// symlink-resolved form lies inside the resolved projects root and is a .jsonl
// file, and the path itself is a regular file. A missing file, a link, a FIFO,
// a socket or a device is not eligible, so the caller falls back to the
// derived transcript path.
func claudeTranscriptConfined(path, projects string) bool {
	projects = filepath.Clean(projects)
	if !filepath.IsAbs(projects) || !pathWithin(projects, path) {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(projects)
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Ext(resolved) != ".jsonl" || !pathWithin(realRoot, resolved) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// pathWithin reports whether path is root or lies below it, comparing cleaned
// paths lexically.
func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// claudePaneName cleans a pane title. Claude always puts an activity glyph
// (✳, or a spinner frame while it works) and a space in front of its title; a
// title without one is not Claude's (tmux shows the host name until Claude sets
// its own) and is no name. The glyph goes, and the placeholder is no name.
func claudePaneName(title string) string {
	glyph, rest, found := strings.Cut(strings.TrimSpace(title), " ")
	if !found || !claudePaneGlyphs(glyph) {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if rest == claudePlaceholderTitle {
		return ""
	}
	return rest
}

// claudePaneGlyphs reports whether glyph is one rune of Claude's activity
// glyphs: the ✳ family or a braille spinner frame.
func claudePaneGlyphs(glyph string) bool {
	runes := []rune(glyph)
	if len(runes) != 1 {
		return false
	}
	r := runes[0]
	return strings.ContainsRune("✳✶✻✽✢·", r) || (r >= 0x2800 && r <= 0x28FF)
}

// RecordsTitles marks Claude as a TitleRecorder: its transcript is append-only,
// so a title record keeps its place in the file.
func (Claude) RecordsTitles() {}

// claudeHeadBytes bounds how much of a transcript's first line identifies it.
// They are read out of the claudeTailBytes budget.
const claudeHeadBytes = 512

// claudeTitleTail is the tail of one transcript, split into lines.
type claudeTitleTail struct {
	file  string
	start int64
	lines [][]byte
}

// record identifies the line at index at.
func (t claudeTitleTail) record(at int) TitleRecord {
	offset := t.start
	for _, line := range t.lines[:at] {
		offset += int64(len(line)) + 1
	}
	return TitleRecord{File: t.file, Offset: offset, Sum: crc32.ChecksumIEEE(t.lines[at])}
}

// claudeReadTitles reads the end of path, together with what identifies the
// file, claudeTailBytes of it in all.
func claudeReadTitles(path string) (claudeTitleTail, bool) {
	f, size, err := claudeOpen(path)
	if err != nil {
		return claudeTitleTail{}, false
	}
	defer func() { _ = f.Close() }()
	file, err := claudeFileID(f)
	if err != nil {
		return claudeTitleTail{}, false
	}
	data, start, ok := claudeWindow(f, size, claudeTailBytes-claudeHeadBytes, nil)
	if !ok {
		return claudeTitleTail{}, false
	}
	tail := claudeTitleTail{file: file, start: start, lines: bytes.Split(data, []byte{'\n'})}
	tail.dropCutRename()
	return tail, true
}

// dropCutRename drops a leading agent-name of a tail that starts mid-file: the
// custom-title of its rename may be the line before, so its place is unknown.
func (t *claudeTitleTail) dropCutRename() {
	var first claudeTitleRecord
	if t.start > 0 && json.Unmarshal(t.lines[0], &first) == nil && first.Type == "agent-name" {
		t.start += int64(len(t.lines[0])) + 1
		t.lines = t.lines[1:]
	}
}

// claudeFileID identifies an open transcript by its inode and a checksum of its
// first line, which an append never changes. The checksum tells a new file from
// a removed one whose inode it took. The device number is left out: some file
// systems change it on a remount.
func claudeFileID(f io.ReadSeeker) (string, error) {
	head, err := io.ReadAll(io.LimitReader(f, claudeHeadBytes))
	if err != nil {
		return "", err
	}
	if end := bytes.IndexByte(head, '\n'); end >= 0 {
		head = head[:end]
	}
	id := fmt.Sprintf("%08x", crc32.ChecksumIEEE(head))
	if file, ok := f.(interface{ Stat() (os.FileInfo, error) }); ok {
		info, err := file.Stat()
		if err != nil {
			return "", err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			id = fmt.Sprintf("%d:%s", st.Ino, id)
		}
	}
	return id, nil
}

// claudeReadTailBytes returns up to limit bytes from the end of path. whole
// reports that the data starts at the beginning of the file; a window holding
// no line break yields no data but is not a failure.
func claudeReadTailBytes(path string, limit int64, done <-chan struct{}) (data []byte, whole, ok bool) {
	f, size, err := claudeOpen(path)
	if err != nil {
		return nil, false, false
	}
	defer func() { _ = f.Close() }()
	data, start, ok := claudeWindow(f, size, limit, done)
	return data, ok && start == 0, ok
}

// claudeWindow reads up to limit bytes from the end of f, of size bytes, and
// reports where in the file the data starts. When the read starts mid-file, the
// first (cut) line is dropped.
func claudeWindow(f io.ReadSeeker, size, limit int64, done <-chan struct{}) (data []byte, start int64, ok bool) {
	offset := int64(0)
	if size > limit {
		offset = size - limit
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, 0, false
	}
	data, err := readAllUntil(io.LimitReader(f, limit), done)
	if err != nil {
		return nil, 0, false
	}
	if offset == 0 {
		return data, 0, true
	}
	cut := bytes.IndexByte(data, '\n')
	if cut < 0 {
		// One line longer than the window: nothing whole to read yet.
		return nil, offset, true
	}
	return data[cut+1:], offset + int64(cut) + 1, true
}

// claudeTitleRecord is the part of a transcript line ReadName understands.
type claudeTitleRecord struct {
	Type        string `json:"type"`
	CustomTitle string `json:"customTitle"`
	AgentName   string `json:"agentName"`
	AITitle     string `json:"aiTitle"`
}

// title is the record's title, and whether a human chose it.
func (r claudeTitleRecord) title() (string, bool, bool) {
	switch r.Type {
	case "custom-title":
		return r.CustomTitle, true, true
	case "agent-name":
		return r.AgentName, true, true
	case "ai-title":
		return r.AITitle, false, true
	}
	return "", false, false
}

// claudeLastTitle scans lines from the end and returns the last non-blank
// title a human chose (custom-title, agent-name); a generated ai-title, however
// late it was written, answers only when the lines hold no chosen one (R537).
// line is the index of the record that wrote a chosen title. A line that is not
// a complete JSON object (a partial last line) is skipped.
func claudeLastTitle(lines [][]byte) (title string, explicit bool, line int, ok bool) {
	generated := ""
	for i := len(lines) - 1; i >= 0; i-- {
		var rec claudeTitleRecord
		if json.Unmarshal(lines[i], &rec) != nil {
			continue
		}
		title, explicit, ok := rec.title()
		if !ok || strings.TrimSpace(title) == "" {
			continue
		}
		if explicit {
			return title, true, claudeRenameLine(lines, i, rec), true
		}
		if generated == "" {
			generated = title
		}
	}
	return generated, false, 0, generated != ""
}

// claudeRenameLine is the line of the rename that the chosen record at i
// belongs to. Claude writes a custom-title and then its agent-name for one
// rename, so an agent-name right after a custom-title of the same title is
// that record: deck reads it once, also when a read falls between the two.
func claudeRenameLine(lines [][]byte, i int, rec claudeTitleRecord) int {
	var first claudeTitleRecord
	if rec.Type == "agent-name" && i > 0 && json.Unmarshal(lines[i-1], &first) == nil &&
		first.Type == "custom-title" && first.CustomTitle == rec.AgentName {
		return i - 1
	}
	return i
}

// readAllUntil is io.ReadAll that gives up (with an error) once done is
// closed, checked between chunks.
func readAllUntil(r io.Reader, done <-chan struct{}) ([]byte, error) {
	var out []byte
	chunk := make([]byte, 1<<20)
	for {
		if readStopped(done) {
			return nil, ErrTranscriptReadStopped
		}
		n, err := r.Read(chunk)
		out = append(out, chunk[:n]...)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
