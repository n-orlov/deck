package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// TranscriptPlace is where an agent keeps the transcripts of its
// conversations: the files below dir whose path from there satisfies levels,
// one name predicate for each component.
type TranscriptPlace struct {
	dir    string
	levels []func(string) bool
}

// transcriptPlace is the place below dir, which is "" when it is not known:
// then there is none.
func transcriptPlace(dir string, levels ...func(string) bool) []TranscriptPlace {
	if dir == "" {
		return nil
	}
	return []TranscriptPlace{{dir: filepath.Clean(dir), levels: levels}}
}

// named matches the one name want.
func named(want string) func(string) bool {
	return func(name string) bool { return name == want }
}

// jsonlName matches the name of a .jsonl file.
func jsonlName(name string) bool { return strings.HasSuffix(name, ".jsonl") }

// holds reports whether the file at path belongs to the place.
func (p TranscriptPlace) holds(path string) bool {
	below, ok := strings.CutPrefix(path, p.dir+string(filepath.Separator))
	names := strings.Split(below, string(filepath.Separator))
	if !ok || len(names) != len(p.levels) {
		return false
	}
	for i, name := range names {
		if !p.levels[i](name) {
			return false
		}
	}
	return true
}

// transcriptCensus is every transcript that some places held at one moment.
type transcriptCensus struct {
	places []TranscriptPlace
	// sizes is the size each transcript had, by its path.
	sizes map[string]int64
	// unread holds the paths that could not be looked at: of what is at or
	// below one, nothing is known.
	unread []string
}

// takeCensus lists the transcripts the places hold now. It reads no file, and
// fails only when done closes.
func takeCensus(places []TranscriptPlace, done <-chan struct{}) (transcriptCensus, error) {
	c := transcriptCensus{places: places, sizes: map[string]int64{}}
	for _, place := range places {
		if err := c.list(place.dir, place.levels, done); err != nil {
			return transcriptCensus{}, err
		}
	}
	return c, nil
}

// list adds the files below dir that satisfy levels.
func (c *transcriptCensus) list(dir string, levels []func(string) bool, done <-chan struct{}) error {
	entries, err := readDirUntil(dir, done)
	if errors.Is(err, ErrTranscriptReadStopped) {
		return err
	}
	if err != nil {
		c.missed(dir, err)
		return nil
	}
	for _, entry := range entries {
		if !levels[0](entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if len(levels) == 1 {
			c.add(path)
			continue
		}
		if !entryIsDir(path, entry) {
			continue
		}
		if err := c.list(path, levels[1:], done); err != nil {
			return err
		}
	}
	return nil
}

// add notes the file at path and its size now.
func (c *transcriptCensus) add(path string) {
	info, err := os.Stat(path)
	if err != nil {
		c.missed(path, err)
		return
	}
	c.sizes[path] = info.Size()
}

// missed notes that path could not be looked at, unless nothing is there.
func (c *transcriptCensus) missed(path string, err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		c.unread = append(c.unread, path)
	}
}

// lacked reports that there was surely no transcript at path: it belongs to one
// of the places, was not found there, and all that leads to it could be read.
func (c *transcriptCensus) lacked(path string) bool {
	if _, found := c.sizes[path]; found {
		return false
	}
	for _, unread := range c.unread {
		if path == unread || strings.HasPrefix(path, unread+string(filepath.Separator)) {
			return false
		}
	}
	for _, place := range c.places {
		if place.holds(path) {
			return true
		}
	}
	return false
}

// placeholderID stands for any conversation where a place is worked out from
// the path of one conversation's transcript.
const placeholderID = "id"

// foldersOf is one place for each folder the transcripts at paths are in.
func foldersOf(paths []string) []TranscriptPlace {
	var places []TranscriptPlace
	for _, path := range paths {
		places = append(places, transcriptPlace(filepath.Dir(path), jsonlName)...)
	}
	return places
}
