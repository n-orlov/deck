package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pi 0.84.1 has no end-of-options marker and refuses an unregistered flag, so
// the extension must register PiInitialMessageFlag before anything that can
// return early (no hook executable), and submit its value through
// pi.sendUserMessage, the prompt path that fires before_agent_start (and so
// UserPromptSubmit) exactly as a typed prompt does.
func TestPiExtensionRegistersTheInitialMessageFlagBeforeItCanReturn(t *testing.T) {
	register := `pi.registerFlag("` + PiInitialMessageFlag + `", { type: "string"`
	at := strings.Index(PiExtensionSource, register)
	if at < 0 {
		t.Fatalf("the extension does not register --%s as a string flag:\n%s", PiInitialMessageFlag, PiExtensionSource)
	}
	if early := strings.Index(PiExtensionSource, "if (!executable) return;"); early < 0 || early < at {
		t.Fatalf("the flag is registered at %d, after the early return at %d: a launch without a hook executable would refuse the flag", at, early)
	}
	for _, want := range []string{`pi.getFlag("` + PiInitialMessageFlag + `")`, "pi.sendUserMessage(message)", `e.reason !== "startup"`} {
		if !strings.Contains(PiExtensionSource, want) {
			t.Errorf("the extension lacks %q", want)
		}
	}
	argv, err := Pi{}.Launch(LaunchInput{ConversationID: "pi-id", InitialMessage: "-v"})
	if err != nil {
		t.Fatal(err)
	}
	if last := argv[len(argv)-1]; last != "--"+PiInitialMessageFlag+"=-v" {
		t.Fatalf("a message that is itself a pi option (-v) is passed as %q, want the attached extension flag", last)
	}
}

// TestPiInitialMessageExtensionUnderNode runs the real extension text under
// node against a stub pi: the flag's value is submitted once, verbatim, after
// a startup session_start, also without a hook executable; a later
// session_start (a /new inside the same process) submits nothing; and a launch
// without the flag submits nothing. Skipped where node is not installed (the
// CI image has none).
func TestPiInitialMessageExtensionUnderNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	ext := filepath.Join(dir, "deck-hook.js")
	if err := os.WriteFile(ext, []byte(PiExtensionSource), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "driver.mjs")
	script := `const run = async (value) => {
  const handlers = {};
  const flags = {};
  const sent = [];
  const pi = {
    on: (e, h) => { (handlers[e] = handlers[e] || []).push(h); },
    registerFlag: (name, options) => { flags[name] = options; },
    getFlag: (name) => (name in flags ? value : undefined),
    sendUserMessage: (text) => sent.push(text),
    getSessionName: () => "",
    setSessionName: () => {},
  };
  const mod = await import(process.argv[2]);
  mod.default(pi);
  if (!flags["` + PiInitialMessageFlag + `"] || flags["` + PiInitialMessageFlag + `"].type !== "string") throw new Error("flag not registered as a string");
  for (const h of handlers.session_start || []) h({ reason: "startup" }, {});
  await new Promise((r) => setTimeout(r, 50));
  for (const h of handlers.session_start || []) h({ reason: "new" }, {});
  await new Promise((r) => setTimeout(r, 50));
  return sent;
};
console.log(JSON.stringify([await run(process.argv[3]), await run(undefined)]));
`
	if err := os.WriteFile(driver, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	message := "-fix \"it's\"  $HOME;\nsecond\tline"
	cmd := exec.Command(node, driver, ext, message)
	cmd.Env = withoutEnv(os.Environ(), PiHookExecutableEnv)
	timer := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := `[["-fix \"it's\"  $HOME;\nsecond\tline"],[]]`
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("submitted %s, want %s", got, want)
	}
}

// withoutEnv returns env without any entry for key.
func withoutEnv(env []string, key string) []string {
	kept := env[:0:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, key+"=") {
			kept = append(kept, entry)
		}
	}
	return kept
}

// pi reads a positional that begins with `@` as a file to attach and inline,
// so a message such as "@~/.aws/credentials" must ride in the extension flag,
// never as a bare positional.
func TestPiInitialMessageStartingWithAtUsesTheExtensionFlag(t *testing.T) {
	argv, err := Pi{}.Launch(LaunchInput{ConversationID: "pi-id", InitialMessage: "@/etc/passwd"})
	if err != nil {
		t.Fatal(err)
	}
	if last := argv[len(argv)-1]; last != "--"+PiInitialMessageFlag+"=@/etc/passwd" {
		t.Fatalf("a message starting with @ is passed as %q, want the attached extension flag", last)
	}
	for _, a := range argv {
		if a == "@/etc/passwd" {
			t.Fatalf("the message is also a bare positional pi would attach as a file: %q", argv)
		}
	}
}
