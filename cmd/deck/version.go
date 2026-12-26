package main

import (
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
)

// version is the release tag baked in at build time by the release build
// (ci/release-build.sh, Jenkinsfile.release) via -ldflags "-X main.version=vX.Y.Z". A
// plain `go build` leaves it "dev", and buildVersion then falls back to the
// module's own vcs revision when the binary carries one.
var version = "dev"

// isVersionRequest reports whether args asks for the version and nothing
// else. It is answered before configuration is loaded so the flag works on
// a workstation with no tmux, no config and no state directory.
func isVersionRequest(args []string) bool {
	if len(args) != 2 {
		return false
	}
	switch args[1] {
	case "--version", "-version", "-v", "version":
		return true
	}
	return false
}

// readBuildInfo is debug.ReadBuildInfo, replaced by tests: a test binary
// carries no vcs revision.
var readBuildInfo = debug.ReadBuildInfo

// printVersion writes versionLine to w.
func printVersion(w io.Writer) {
	sayf(w, "%s\n", versionLine())
}

// versionLine is "deck <version> <os>/<arch>", e.g. "deck v0.1.0 linux/amd64":
// what `deck version` prints and what the `?` help overlay names. A "dev"
// build adds the short vcs revision when the Go toolchain stamped one (go
// build from a git checkout does).
func versionLine() string {
	return fmt.Sprintf("deck %s %s/%s", buildVersion(), runtime.GOOS, runtime.GOARCH)
}

// buildVersion is the version string versionLine reports: the release tag,
// or "dev-<short vcs revision>" for a dev build that carries one.
func buildVersion() string {
	v := version
	if v == "dev" {
		if info, ok := readBuildInfo(); ok {
			for _, s := range info.Settings {
				if s.Key == "vcs.revision" && len(s.Value) >= 12 {
					v = "dev-" + s.Value[:12]
					break
				}
			}
		}
	}
	return v
}
