package agent

import (
	"slices"
	"strings"
	"testing"
)

const (
	initialMessageUUID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	// initialMessageHostile holds spaces, both quote kinds, a newline, a tab, a
	// shell metacharacter and a leading '-', so a message that is mistaken for an
	// option, split on a space or run through a shell cannot survive intact.
	initialMessageHostile = "-fix \"it's\"  $HOME;\nsecond\tline"
	initialMessagePlain   = "fix \"it's\"  $HOME;\nsecond\tline"
)

func TestCapsDeclareInitialMessageDelivery(t *testing.T) {
	cases := []struct {
		kind  string
		want  InitialMessage
		paste bool
	}{
		{"claude", InitialMessageArgv, true},
		{"codex", InitialMessageArgv, true},
		{"copilot", InitialMessageArgv, true},
		{"pi", InitialMessageArgv, true},
		{"shell", InitialMessageTyped, false},
	}
	adapters := map[string]Adapter{"claude": Claude{}, "codex": Codex{}, "copilot": Copilot{}, "pi": Pi{}, "shell": Shell{}}
	for _, tc := range cases {
		adapter := adapters[tc.kind]
		caps := adapter.Capabilities()
		if caps.InitialMessage != tc.want {
			t.Errorf("%s: Caps.InitialMessage = %q, want %q", tc.kind, caps.InitialMessage, tc.want)
		}
		if caps.BracketedPaste != tc.paste {
			t.Errorf("%s: Caps.BracketedPaste = %v, want %v", tc.kind, caps.BracketedPaste, tc.paste)
		}
	}
}

func TestInitialMessageArgvGolden(t *testing.T) {
	deck := "/opt/deck/deck"
	cases := []struct {
		name    string
		adapter Adapter
		in      LaunchInput
		want    func(message string) []string
	}{
		{
			name:    "claude puts the message after -- as the last element",
			adapter: Claude{},
			in:      LaunchInput{ConversationID: initialMessageUUID, Profile: "safe", ExtraArgs: []string{"--add-dir", "/tmp"}},
			want: func(m string) []string {
				return []string{"claude", "--session-id", initialMessageUUID, "--add-dir", "/tmp", "--", m}
			},
		},
		{
			name:    "codex puts the message after -- as the last element",
			adapter: Codex{},
			in:      LaunchInput{Profile: "safe", ExtraArgs: []string{"--search"}},
			want: func(m string) []string {
				return []string{"codex", "-a", "on-request", "-s", "workspace-write", "--search", "--", m}
			},
		},
		{
			name:    "copilot attaches the message to --interactive",
			adapter: Copilot{},
			in:      LaunchInput{ConversationID: initialMessageUUID, Profile: "safe", ExtraArgs: []string{"--banner"}},
			want: func(m string) []string {
				return []string{"copilot", "--session-id", initialMessageUUID, "--interactive=" + m, "--no-auto-update", "--banner"}
			},
		},
		{
			// pi 0.84.1's parser has no `--`: a positional argument beginning
			// with `-` is an unknown option, so that message rides deck's
			// extension flag in the attached form, whose value pi never parses.
			name:    "pi puts the message last, positional or as --deck-initial-message when it begins with a dash",
			adapter: Pi{},
			in:      LaunchInput{ConversationID: "pi-id", Profile: "safe", ExtraArgs: []string{"--thinking", "high"}},
			want: func(m string) []string {
				argv := []string{"pi", "--session-id", "pi-id", "--thinking", "high"}
				if strings.HasPrefix(m, "-") {
					return append(argv, "--deck-initial-message="+m)
				}
				return append(argv, m)
			},
		},
	}
	for _, tc := range cases {
		for _, message := range []string{initialMessageHostile, initialMessagePlain} {
			t.Run(tc.name, func(t *testing.T) {
				in := tc.in
				in.DeckExecutable = deck
				in.InitialMessage = message
				argv, err := tc.adapter.Launch(in)
				if err != nil {
					t.Fatalf("Launch: %v", err)
				}
				if want := tc.want(message); !slices.Equal(argv, want) {
					t.Fatalf("argv =\n%q\nwant\n%q", argv, want)
				}
				if slices.Contains(argv, "") {
					t.Fatalf("argv holds an empty element: %q", argv)
				}
			})
		}
	}
}

// A launch without a message is byte-identical to what it was before the field
// existed: no `--`, no flag, nothing.
func TestLaunchWithoutInitialMessageCarriesNothing(t *testing.T) {
	for _, adapter := range []Adapter{Claude{}, Codex{}, Copilot{}, Pi{}, Shell{}} {
		in := LaunchInput{ConversationID: initialMessageUUID, Profile: "safe"}
		if adapter.Kind() == "shell" {
			in.Profile = ""
		}
		argv, err := adapter.Launch(in)
		if err != nil {
			t.Fatalf("%s: Launch: %v", adapter.Kind(), err)
		}
		for _, element := range argv {
			if element == "--" || strings.HasPrefix(element, "--interactive") || strings.HasPrefix(element, "--"+PiInitialMessageFlag) {
				t.Errorf("%s: argv carries %q with no message: %q", adapter.Kind(), element, argv)
			}
		}
	}
}

// A typed adapter's launch argv never carries the message: deck types it.
func TestShellLaunchIgnoresInitialMessage(t *testing.T) {
	argv, err := Shell{}.Launch(LaunchInput{InitialMessage: initialMessageHostile})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(argv, []string{""}) {
		t.Fatalf("shell argv = %q, want the bare executable slot", argv)
	}
}

// The resume argv of a row that was created with a message carries no message:
// ResumeInput has no field for one, and the argv equals the one built for the
// same row created without a message.
func TestResumeArgvOfARowCreatedWithAMessageCarriesNoMessage(t *testing.T) {
	cases := []struct {
		adapter Adapter
		id      string
	}{
		{Claude{}, initialMessageUUID},
		{Codex{}, initialMessageUUID},
		{Copilot{}, initialMessageUUID},
		{Pi{}, "pi-id"},
	}
	for _, tc := range cases {
		t.Run(tc.adapter.Kind(), func(t *testing.T) {
			launched, err := tc.adapter.Launch(LaunchInput{ConversationID: tc.id, Profile: "safe", InitialMessage: initialMessageHostile})
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if !slices.Contains(launched, initialMessageHostile) && !slices.Contains(launched, "--interactive="+initialMessageHostile) && !slices.Contains(launched, "--"+PiInitialMessageFlag+"="+initialMessageHostile) {
				t.Fatalf("launch argv does not carry the message, so this test proves nothing: %q", launched)
			}
			resumed, err := tc.adapter.Resume(ResumeInput{ConversationID: tc.id, Profile: "safe"})
			if err != nil {
				t.Fatalf("Resume: %v", err)
			}
			for _, element := range resumed {
				if strings.Contains(element, "fix") || strings.Contains(element, "second") || element == "--" || strings.HasPrefix(element, "--interactive") || strings.HasPrefix(element, "--"+PiInitialMessageFlag) {
					t.Fatalf("resume argv carries message text or its delimiter %q: %q", element, resumed)
				}
			}
		})
	}
}
