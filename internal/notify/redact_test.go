package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestIsSecretShapedKeyMatchesSPEC64Pattern(t *testing.T) {
	for key, want := range map[string]bool{
		"API_TOKEN": true, "client_secret": true, "AWS_KEY": true, "DB_PASSWORD": true,
		"my.credential": true, "REGION": false, "PATH": false, "": false,
	} {
		if got := IsSecretShapedKey(key); got != want {
			t.Errorf("IsSecretShapedKey(%q) = %v, want %v", key, got, want)
		}
	}
}

// The allocation-free ASCII path must agree with the upper-casing reference
// (SPEC §6.4: case-insensitive substring) on mixed case, near misses and keys
// with non-ASCII letters, which take the Unicode path.
func TestIsSecretShapedKeyAgreesWithTheUpperCasingReference(t *testing.T) {
	for _, key := range []string{
		"ToKeN", "pAsSwOrD_x", "x-secret-y", "SECRE", "TOKE", "KE", "k_e_y", "credentia",
		"CREDENTIALS", "naïve_key", "ſecret", "tokën", "ΚEY", "a.b-c", "key",
	} {
		upper := strings.ToUpper(key)
		want := false
		for _, substr := range secretShapedKeySubstrings {
			want = want || strings.Contains(upper, substr)
		}
		if got := IsSecretShapedKey(key); got != want {
			t.Errorf("IsSecretShapedKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestRedactMasksSecretPairsAndSessionValues(t *testing.T) {
	env := map[string]string{"API_TOKEN": "tok-9f2", "REGION": "eu-north-7", "N": "12", "ONE": "Z", "EMPTY": "", "LONG": "eu-north-7-long"}
	for text, want := range map[string]string{
		`TOKEN=abc and "x"`:                     "TOKEN=" + MaskedPlaceholder + ` and "x"`,
		`password: 'hun ter2' ok`:               "password: " + MaskedPlaceholder + " ok",
		`secret = "a b"`:                        "secret = " + MaskedPlaceholder,
		"build=ok 12 steps":                     "build=ok " + MaskedPlaceholder + " steps",
		"short Z value":                         "short " + MaskedPlaceholder + " value",
		"nothing shaped like a value":           "nothing shaped like a value",
		"region eu-north-7 and eu-north-7-long": "region " + MaskedPlaceholder + " and " + MaskedPlaceholder,
		"used tok-9f2 here":                     "used " + MaskedPlaceholder + " here",
	} {
		if got := Redact(text, env); got != want {
			t.Errorf("Redact(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestTruncateCutsOnARuneBoundary(t *testing.T) {
	if got := truncate("abc", 10); got != "abc" {
		t.Errorf("short text changed: %q", got)
	}
	if got := truncate("abc", 0); got != "abc" {
		t.Errorf("zero limit must mean no cap, got %q", got)
	}
	got := truncate(strings.Repeat("é", 5), 3)
	if got != "é…" {
		t.Errorf("truncate = %q, want a whole rune then the marker", got)
	}
}

func TestTailBufferKeepsTheLastBytesOnARuneStart(t *testing.T) {
	b := newTailBuffer(5)
	_, _ = b.Write([]byte("héllo wörld"))
	got, dropped := b.tail()
	if !dropped || got != "örld" {
		t.Errorf("tail = %q dropped %v, want the last whole runes", got, dropped)
	}
	if got, trunc := capTail("abcdef", 3, false); got != "def" || !trunc {
		t.Errorf("capTail = %q %v", got, trunc)
	}
	if got, trunc := capTail("éé", 3, false); got != "é" || !trunc {
		t.Errorf("capTail rune = %q %v", got, trunc)
	}
}

const (
	testJWT = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	// The same token with the JOSE header spaced the way JSON allows: its first
	// bytes encode to eyAi, ewog and IHsi, not eyJ.
	testJWTSpaced  = "eyAiYWxnIjogIkhTMjU2IiwgInR5cCI6ICJKV1QiIH0.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	testJWTNewline = "ewogICJhbGciOiAiSFMyNTYiCn0.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	testJWTLeading = "IHsiYWxnIjoiUlMyNTYifSA.eyJzdWIiOiIxIn0.c2lnbmF0dXJlLXNlZ21lbnQ"
	testGHP        = "ghp_aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789"                   //nolint:gosec // G101: a fixture shaped like a credential on purpose, to prove the mask
	testPAT        = "github_pat_11ABCDEFG0aBcDeFgHiJkL_mNoPqRsTuVwXyZ0123456789" //nolint:gosec // G101: a fixture shaped like a credential on purpose, to prove the mask
	testAWSKey     = "AKIAIOSFODNN7EXAMPLE"                                       //nolint:gosec // G101: a fixture shaped like a credential on purpose, to prove the mask
	testSK         = "sk-proj-AbCdEfGhIjKlMnOp1234"
)

// Each secret shape of SPEC §10.1 and the lines next to them that must not be
// touched. A leak names the substring that must not survive.
var maskShapeCases = []struct {
	name, in, want, leak string
}{
	{"json quoted key", `{"api_key": "sk-x"}`, `{"api_key": ` + MaskedPlaceholder + `}`, "sk-x"},
	{"json quoted key no space", `"password":"hunter2"`, `"password":` + MaskedPlaceholder, "hunter2"},
	// JSON serialised into a JSON string: the key's quotes carry backslashes.
	{"escaped json key", `{\"api_key\":\"sk_live_abcdef123\"}`, `{\"api_key\":` + MaskedPlaceholder + `}`, "sk_live_abcdef123"},
	{"escaped json key space after colon", `{\"password\": \"hunter2hunter2\"}`, `{\"password\": ` + MaskedPlaceholder + `}`, "hunter2hunter2"},
	{"escaped json key space before colon", `{\"api_key\" : \"sk_live_spacecolon1\"}`, `{\"api_key\" : ` + MaskedPlaceholder + `}`, "sk_live_spacecolon1"},
	{"escaped json key two levels", `{\\\"api_key\\\":\\\"sk_live_twolevels1\\\"}`, `{\\\"api_key\\\":` + MaskedPlaceholder + `}`, "sk_live_twolevels1"},
	{"single quoted key", `{'client_secret' : 'a b'} next`, `{'client_secret' : ` + MaskedPlaceholder + `} next`, "a b"},
	{"authorization bearer", "Authorization: Bearer abc.def-123", "Authorization: Bearer " + MaskedPlaceholder, "abc.def-123"},
	{"bearer alone", "curl -H Bearer tok_8f3a2c9d now", "curl -H Bearer " + MaskedPlaceholder + " now", "tok_8f3a2c9d"},
	{"bearer lower case", "sent bearer zzTOPsecret1 ok", "sent bearer " + MaskedPlaceholder + " ok", "zzTOPsecret1"},
	{"flag token space", "run --token abc123 --verbose", "run --token " + MaskedPlaceholder + " --verbose", "abc123"},
	{"flag token equals", "run --token=abc123 --verbose", "run --token=" + MaskedPlaceholder + " --verbose", "abc123"},
	{"flag password space", "run --password abc123 go", "run --password " + MaskedPlaceholder + " go", "abc123"},
	{"flag password equals", "run --password=abc123 go", "run --password=" + MaskedPlaceholder + " go", "abc123"},
	{"flag api-key space", "run --api-key abc123 go", "run --api-key " + MaskedPlaceholder + " go", "abc123"},
	{"flag api-key equals", "run --api-key=abc123 go", "run --api-key=" + MaskedPlaceholder + " go", "abc123"},
	{"flag secret quoted", `run --client_secret "a b c" go`, "run --client_secret " + MaskedPlaceholder + " go", "a b c"},
	{"sk prefix", "key is " + testSK + " ok", "key is " + MaskedPlaceholder + " ok", testSK},
	{"ghp prefix", "pushed with " + testGHP + ".", "pushed with " + MaskedPlaceholder + ".", testGHP},
	{"github_pat prefix", "pat " + testPAT + " end", "pat " + MaskedPlaceholder + " end", testPAT},
	{"AKIA prefix", "aws " + testAWSKey + " end", "aws " + MaskedPlaceholder + " end", testAWSKey},
	{"jwt", "got " + testJWT + " back", "got " + MaskedPlaceholder + " back", "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"},
	{"jwt spaced header", "got " + testJWTSpaced + " back", "got " + MaskedPlaceholder + " back", "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"},
	{"jwt newline header", "tok=\n" + testJWTNewline + " back", "tok=\n" + MaskedPlaceholder + " back", "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"},
	{"jwt leading-space header", "x " + testJWTLeading + ", y", "x " + MaskedPlaceholder + ", y", "c2lnbmF0dXJl"},
	{"jwt spaced header in quotes", `{"note": "` + testJWTSpaced + `"}`, `{"note": "` + MaskedPlaceholder + `"}`, "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"},
	{"dotted prose", "see file.name.txt and e30.e30.x and aGVsbG8.d29ybGQ.IQ end", "see file.name.txt and e30.e30.x and aGVsbG8.d29ybGQ.IQ end", ""},
	{"non-object json header", "WzEsMl0.eyJhIjoxfQ.c2ln MQ.Mg.Mw", "WzEsMl0.eyJhIjoxfQ.c2ln MQ.Mg.Mw", ""},
	{"dotted words around", "a.b.c, foo.bar.baz. x.y", "a.b.c, foo.bar.baz. x.y", ""},
	// A backslash escapes the byte after it inside a quoted value: the secret
	// is masked through its real closing quote and no suffix survives.
	{"json escaped quote", `{"api_key": "ab\"cd-LEAK"} tail`, `{"api_key": ` + MaskedPlaceholder + `} tail`, "LEAK"},
	{"json escaped backslash then close", `"password":"a\\" tail`, `"password":` + MaskedPlaceholder + ` tail`, ""},
	{"json backslash backslash quote", `"secret":"a\\\"LEAK" tail`, `"secret":` + MaskedPlaceholder + ` tail`, "LEAK"},
	{"single quoted key escaped quote", `{'client_secret': 'it\'s LEAK'} next`, `{'client_secret': ` + MaskedPlaceholder + `} next`, "LEAK"},
	{"key value escaped quote", `API_TOKEN="a\"b LEAK" rest`, `API_TOKEN=` + MaskedPlaceholder + ` rest`, "LEAK"},
	{"flag escaped quote space", `run --token "a\"b LEAK" go`, "run --token " + MaskedPlaceholder + " go", "LEAK"},
	{"flag escaped quote equals", `run --password='x\'y LEAK' go`, "run --password=" + MaskedPlaceholder + " go", "LEAK"},
	{"flag escaped backslash", `run --api-key "a\\" go`, "run --api-key " + MaskedPlaceholder + " go", ""},
	{"escaped quote in a non-secret", `{"author": "a\"b c"}`, `{"author": "a\"b c"}`, ""},
	// Another shape inside a quoted secret value is part of that value: it
	// never takes the closing quote with it and leaves a suffix in the clear.
	{"flag value holding bearer", `--password "prefix\" EXPOSED_SUFFIX Bearer last" KEEP_AFTER`, "--password " + MaskedPlaceholder + " KEEP_AFTER", "EXPOSED_SUFFIX"},
	{"pair value holding bearer", `API_TOKEN="prefix\" EXPOSED_SUFFIX Bearer last" KEEP_AFTER`, "API_TOKEN=" + MaskedPlaceholder + " KEEP_AFTER", "EXPOSED_SUFFIX"},
	{"quoted key value holding bearer", `"password": "prefix\" EXPOSED_SUFFIX Bearer last" KEEP_AFTER`, `"password": ` + MaskedPlaceholder + " KEEP_AFTER", "EXPOSED_SUFFIX"},
	{"flag value holding a quoted key", `--password "a\" LEAK \"token\": b" KEEP`, "--password " + MaskedPlaceholder + " KEEP", "LEAK"},
	{"pair value holding a flag", `API_KEY='a\' LEAK --token b' KEEP`, "API_KEY=" + MaskedPlaceholder + " KEEP", "LEAK"},
	{"bearer token running into a pair", `Bearer API_TOKEN="a\" LEAK" KEEP`, "Bearer " + MaskedPlaceholder + " KEEP", "LEAK"},
	{"secret pair as a non-secret pair's value", "error: GITHUB_TOKEN=abc123 rejected", "error: GITHUB_TOKEN=" + MaskedPlaceholder + " rejected", "abc123"},
	{"quoted bearer token", `Authorization: Bearer "a\" LEAK" KEEP`, "Authorization: Bearer " + MaskedPlaceholder + " KEEP", "LEAK"},
	// Already masked before: they stay masked.
	{"export", "export GITHUB_TOKEN=x", "export GITHUB_TOKEN=" + MaskedPlaceholder, "=x"},
	{"aws colon", "AWS_SECRET_ACCESS_KEY: x", "AWS_SECRET_ACCESS_KEY: " + MaskedPlaceholder, ": x"},
	// Not secrets: byte-identical.
	{"tokens per minute", "--tokens-per-minute 5", "--tokens-per-minute 5", ""},
	{"max tokens", "run --max-tokens 100 --keyboard us", "run --max-tokens 100 --keyboard us", ""},
	{"author", "author: bob", "author: bob", ""},
	{"plain json", `{"author": "bob", "name": "x"}`, `{"author": "bob", "name": "x"}`, ""},
	{"short prefix words", "task-force disk-usage sk-learn ask-sk-x1234567890", "task-force disk-usage sk-learn ask-sk-x1234567890", ""},
	{"version dots", "v1.2.3 a.b.c eyJ.x", "v1.2.3 a.b.c eyJ.x", ""},
	{"flag then flag", "--token --verbose", "--token --verbose", ""},
	{"bearer in a word", "forbearer x", "forbearer x", ""},
}

func TestMaskSecretAssignmentsMasksEachSecretShape(t *testing.T) {
	for _, tc := range maskShapeCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := maskSecretAssignments(tc.in); got != tc.want {
				t.Errorf("maskSecretAssignments(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := Redact(tc.in, nil); got != tc.want {
				t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.leak != "" && strings.Contains(Redact(tc.in, nil), tc.leak) {
				t.Errorf("Redact(%q) still carries %q", tc.in, tc.leak)
			}
		})
	}
}

// The new passes stay linear: a megabyte of near-misses and real shapes is
// masked and costs about sixteen times what its first sixteenth does.
func TestMaskSecretAssignmentsStaysLinearOnAVeryLongText(t *testing.T) {
	text := strings.Repeat("--token abc Bearer xyz sk-aaaaaaaaaa eyJ.a.b \"api_key\": \"v\" --max-tokens 5 ::: ", 1<<14)
	got := requireMaskedLinearly(t, "long text", text, processCPU, maskSecretAssignments)
	for _, leak := range []string{"abc", "xyz", "aaaaaaaaaa", `"v"`} {
		if strings.Contains(got, leak) {
			t.Fatalf("%q survived in a %d-byte text", leak, len(text))
		}
	}
	if strings.Count(got, "--max-tokens 5") != 1<<14 {
		t.Fatal("a non-secret flag was altered or lost")
	}
}

// Every quoted secret value, whichever shape carries it and whichever quote
// it uses, is masked whole through its real closing quote, whatever other
// shape sits inside it: the inner shape is last, so masking it on its own
// would take the closing quote and leave the suffix in the clear.
func TestMaskSecretAssignmentsMasksAQuotedValueWholeWhateverShapeItHolds(t *testing.T) {
	outers := []string{"--password ", "--api-key=", "API_TOKEN=", "client_secret: ", "|password_|: ", "Bearer ", "error: API_KEY="}
	inners := []string{"Bearer tok", "--token tok", "PASSWORD=tok", `\|token\|: tok`, "x " + testSK, "x " + testJWT}
	for _, quote := range []string{`"`, "'"} {
		for _, outer := range outers {
			for _, inner := range inners {
				prefix := strings.ReplaceAll(outer, "|", quote)
				in := prefix + strings.ReplaceAll(quote+`pre\| LEAK `+inner+quote, "|", quote) + " KEEP"
				want := prefix + MaskedPlaceholder + " KEEP"
				if got := Redact(in, nil); got != want {
					t.Errorf("Redact(%q) = %q, want %q", in, got, want)
				}
			}
		}
	}
}

// One shape per field the script sees: the message in DECK_EVENT_MESSAGE and
// on stdin, and the script's own output in the stored tail, all through the
// same masking.
func TestSpawnMasksEscapedQuotedValuesInEnvPayloadAndStoredOutput(t *testing.T) {
	path, dir := captureScript(t, `echo "out: $DECK_EVENT_MESSAGE"; echo 'err: {"password": "x\"OUTLEAK y"} --token "q\"FLAGLEAK z" end' >&2`)
	req := baseRequest(path)
	req.Event.Message = `got {"api_key": "ab\"MSGLEAK"} and --secret "s\"ARGLEAK t" done`
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	env := envMap(read(t, filepath.Join(dir, "env")))
	var p struct{ Event struct{ Message string } }
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, "stdin"))), &p); err != nil {
		t.Fatal(err)
	}
	want := `got {"api_key": ` + MaskedPlaceholder + `} and --secret ` + MaskedPlaceholder + " done"
	if env["DECK_EVENT_MESSAGE"] != want || p.Event.Message != want {
		t.Errorf("message env %q, stdin %q, want %q", env["DECK_EVENT_MESSAGE"], p.Event.Message, want)
	}
	for _, leak := range []string{"MSGLEAK", "ARGLEAK", "OUTLEAK", "FLAGLEAK", " y\"", " z\"", " t\""} {
		if strings.Contains(res.Output, leak) || strings.Contains(env["DECK_EVENT_MESSAGE"], leak) || strings.Contains(p.Event.Message, leak) {
			t.Errorf("a surface carries %q: output %q", leak, res.Output)
		}
	}
	if !strings.Contains(res.Output, `"password": `+MaskedPlaceholder) || !strings.Contains(res.Output, "--token "+MaskedPlaceholder+" end") {
		t.Errorf("stored output = %q, want the masked shapes in the tail", res.Output)
	}
}

// A quoted secret value holding another shape is masked whole on every
// surface the script sees: DECK_EVENT_MESSAGE, the stdin JSON and the stored
// output tail.
func TestSpawnMasksAQuotedSecretHoldingAnotherShapeOnEverySurface(t *testing.T) {
	path, dir := captureScript(t, `echo "out: $DECK_EVENT_MESSAGE"; echo 'err: API_TOKEN="p\" OUTLEAK Bearer last" KEEP_OUT {"secret": "q\" JSONLEAK --token z"} done' >&2`)
	req := baseRequest(path)
	req.Event.Message = `--password "prefix\" MSGLEAK Bearer last" KEEP_AFTER and Bearer "t\" TOKLEAK" end`
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	env := envMap(read(t, filepath.Join(dir, "env")))
	var p struct{ Event struct{ Message string } }
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, "stdin"))), &p); err != nil {
		t.Fatal(err)
	}
	want := "--password " + MaskedPlaceholder + " KEEP_AFTER and Bearer " + MaskedPlaceholder + " end"
	if env["DECK_EVENT_MESSAGE"] != want || p.Event.Message != want {
		t.Errorf("message env %q, stdin %q, want %q", env["DECK_EVENT_MESSAGE"], p.Event.Message, want)
	}
	for _, leak := range []string{"MSGLEAK", "TOKLEAK", "OUTLEAK", "JSONLEAK", "last"} {
		if strings.Contains(res.Output, leak) || strings.Contains(env["DECK_EVENT_MESSAGE"], leak) || strings.Contains(p.Event.Message, leak) {
			t.Errorf("a surface carries %q: output %q", leak, res.Output)
		}
	}
	// The tail is masked once more as a whole, so the brace glued to the
	// masked JSON value goes with it.
	for _, kept := range []string{"out: " + want, "err: API_TOKEN=" + MaskedPlaceholder + " KEEP_OUT", `{"secret": ` + MaskedPlaceholder + " done"} {
		if !strings.Contains(res.Output, kept) {
			t.Errorf("stored output = %q, want it to hold %q", res.Output, kept)
		}
	}
}

func TestSpawnMasksTheNewShapesInEnvPayloadAndStoredOutput(t *testing.T) {
	const secret = testGHP
	path, dir := captureScript(t, `echo "out: $DECK_EVENT_MESSAGE"; echo "err: curl -H 'Authorization: Bearer tok-leak-12345' --password hunter2x" >&2`)
	req := baseRequest(path)
	req.Event.Message = `called with {"api_key": "sk-x"} and ` + secret + " --token abc123"
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	env := envMap(read(t, filepath.Join(dir, "env")))
	var p struct{ Event struct{ Message string } }
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, "stdin"))), &p); err != nil {
		t.Fatal(err)
	}
	want := `called with {"api_key": ` + MaskedPlaceholder + `} and ` + MaskedPlaceholder + " --token " + MaskedPlaceholder
	if env["DECK_EVENT_MESSAGE"] != want || p.Event.Message != want {
		t.Errorf("message env %q, stdin %q, want %q", env["DECK_EVENT_MESSAGE"], p.Event.Message, want)
	}
	for _, leak := range []string{secret, "sk-x", "abc123", "tok-leak-12345", "hunter2x"} {
		if strings.Contains(res.Output, leak) {
			t.Errorf("stored output tail carries %q: %q", leak, res.Output)
		}
	}
	// The tail is masked once more as a whole, so a closing brace or quote
	// glued to a masked value goes with it: only the masked shapes are asserted.
	if !strings.Contains(res.Output, `"api_key": `+MaskedPlaceholder) || !strings.Contains(res.Output, "--token "+MaskedPlaceholder) ||
		!strings.Contains(res.Output, "Bearer "+MaskedPlaceholder) ||
		!strings.Contains(res.Output, "--password "+MaskedPlaceholder) {
		t.Errorf("stored output = %q, want the masked shapes in the tail", res.Output)
	}
}

// A JWT whose JOSE header is spaced the way JSON allows is masked in the
// message (env and stdin) and in the stored output tail, while dotted prose
// next to it is untouched.
func TestSpawnMasksAWhitespaceHeaderJWTInEnvPayloadAndStoredOutput(t *testing.T) {
	path, dir := captureScript(t, `echo "out: $DECK_EVENT_MESSAGE"; echo "err: jwt `+testJWTNewline+` file.name.txt" >&2`)
	req := baseRequest(path)
	req.Event.Message = "token " + testJWTSpaced + " in file.name.txt"
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	env := envMap(read(t, filepath.Join(dir, "env")))
	var p struct{ Event struct{ Message string } }
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, "stdin"))), &p); err != nil {
		t.Fatal(err)
	}
	want := "token " + MaskedPlaceholder + " in file.name.txt"
	if env["DECK_EVENT_MESSAGE"] != want || p.Event.Message != want {
		t.Errorf("message env %q, stdin %q, want %q", env["DECK_EVENT_MESSAGE"], p.Event.Message, want)
	}
	for _, leak := range []string{testJWTSpaced, testJWTNewline, "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"} {
		if strings.Contains(res.Output, leak) {
			t.Errorf("stored output tail carries %q: %q", leak, res.Output)
		}
	}
	if !strings.Contains(res.Output, "jwt "+MaskedPlaceholder+" file.name.txt") {
		t.Errorf("stored output = %q, want the masked JWT and the prose kept", res.Output)
	}
}

// runLen (the one byte-class helper of the scan; the rest call the strings
// package directly, so that no Go loop or wrapper of ours pays a race-detector
// atomic per byte under the nightly lane's -race -covermode=atomic) must agree
// with a plain per-byte reference on every text, non-ASCII and invalid UTF-8
// included. The byte-search helpers are held to the strings function each
// replaced, on every position of the first hit.
func TestScanHelpersAgreeWithTheStringsFunctionsTheyReplace(t *testing.T) {
	texts := []string{"", "x", "  \tab=c  ", "key_1-2 = v", "a'b\"c", "\"a'", "'a\"", "Bearer b", "bB", "Bb", "xxBxxbxx", "xxbxxBxx", "none", "\\a\"b", "é=é", "k\xff=\xfev", "=", ":"}
	// Long texts put the first hit on either side of every doubling window of
	// indexByteFold, with only one case present or both in either order.
	for _, at := range []int{0, 1, 63, 64, 65, 127, 128, 129, 300, 1000} {
		for _, other := range []int{-1, 0, 70, 500, 999} {
			for _, cases := range [][2]string{{"b", "B"}, {"B", "b"}, {"B", "B"}, {"b", "b"}} {
				raw := []byte(strings.Repeat("x", 1100))
				raw[at] = cases[0][0]
				if other >= 0 && other != at {
					raw[other] = cases[1][0]
				}
				texts = append(texts, string(raw))
			}
		}
	}
	texts = append(texts, strings.Repeat("x", 4096))
	for _, text := range texts {
		for name, set := range map[string]string{"space": asciiSpace, "key": keyBytes, "token": tokenBytes, "sep": sepBytes} {
			lead := 0
			for lead < len(text) && strings.IndexByte(set, text[lead]) >= 0 {
				lead++
			}
			if got := runLen(text, set); got != lead {
				t.Errorf("%s runLen(%q) = %d, want %d", name, text, got, lead)
			}
		}
		if got, want := indexByteFold(text, 'b'), strings.IndexAny(text, "bB"); got != want {
			t.Errorf("indexByteFold(%q) = %d, want %d", text, got, want)
		}
		if got, want := indexQuote(text), strings.IndexAny(text, `"'`); got != want {
			t.Errorf("indexQuote(%q) = %d, want %d", text, got, want)
		}
		for _, quote := range []byte{'"', '\''} {
			if got, want := indexQuoteOrBackslash(text, quote), strings.IndexAny(text, `\`+string(quote)); got != want {
				t.Errorf("indexQuoteOrBackslash(%q, %q) = %d, want %d", text, quote, got, want)
			}
		}
	}
}

// A shape that runs out of spans leaves the merged walk: the shapes still
// holding spans keep being merged, and the last shape alone needs no merge.
// Each text below ends with a different number of shapes still alive, and
// every secret in it must be masked exactly once with its neighbours intact.
func TestMergedWalkMasksEveryShapeAsShapesRunOut(t *testing.T) {
	mask := MaskedPlaceholder
	cases := []struct{ name, in, want string }{
		{"one shape only", "a=b API_TOKEN=s1 c=d API_KEY=s2", "a=b API_TOKEN=" + mask + " c=d API_KEY=" + mask},
		{"bearer then pairs", "Authorization: Bearer abcdefghij then API_TOKEN=s1 end", "Authorization: Bearer " + mask + " then API_TOKEN=" + mask + " end"},
		{"pairs then bearer", "API_TOKEN=s1 then Bearer abcdefghij", "API_TOKEN=" + mask + " then Bearer " + mask},
		{"prefix inside a quoted value", `--password "ab sk-abcdefghij cd" after`, "--password " + mask + " after"},
		{"three shapes in turn", "sk-abcdefghij --token t1 API_KEY=s2 Bearer abcdefghij", mask + " --token " + mask + " API_KEY=" + mask + " Bearer " + mask},
		{"prose untouched", "see file.name.txt and task-x: done", "see file.name.txt and task-x: done"},
	}
	for _, tc := range cases {
		if got := Redact(tc.in, nil); got != tc.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

// A secret behind a backslash-escaped JSON key (the shape a JSON document
// takes once it is embedded in a JSON string) is masked on every surface the
// script sees: DECK_EVENT_MESSAGE, the stdin JSON and the stored output tail.
func TestSpawnMasksEscapedJSONKeyInEnvPayloadAndStoredOutput(t *testing.T) {
	const secret = "sk_live_abcdef123"
	path, dir := captureScript(t, `printf '%s\n' "out: $DECK_EVENT_MESSAGE"; printf '%s\n' 'err: {\"api_key\":\"sk_live_abcdef123\"}' >&2`)
	req := baseRequest(path)
	req.Event.Message = `got {\"api_key\":\"sk_live_abcdef123\"} done`
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	env := envMap(read(t, filepath.Join(dir, "env")))
	stdin := read(t, filepath.Join(dir, "stdin"))
	var p struct{ Event struct{ Message string } }
	if err := json.Unmarshal([]byte(stdin), &p); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(env["DECK_EVENT_MESSAGE"], secret) || strings.Contains(p.Event.Message, secret) ||
		strings.Contains(stdin, secret) || strings.Contains(res.Output, secret) {
		t.Errorf("a surface carries the secret: env %q, stdin %q, output %q", env["DECK_EVENT_MESSAGE"], stdin, res.Output)
	}
	if !strings.Contains(env["DECK_EVENT_MESSAGE"], MaskedPlaceholder) || !strings.Contains(p.Event.Message, MaskedPlaceholder) {
		t.Errorf("message env %q, stdin %q, want the placeholder", env["DECK_EVENT_MESSAGE"], p.Event.Message)
	}
	if strings.Count(res.Output, MaskedPlaceholder) < 2 {
		t.Errorf("stored output = %q, want the placeholder in both the out and err lines", res.Output)
	}
}

// jsonLevels serialises doc as JSON text and then as the inside of a JSON
// string, twice more: levels 1, 2 and 3 of escaping, with json.Marshal doing
// every escape.
func jsonLevels(t *testing.T, doc any) [3]string {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	levels := [3]string{string(raw)}
	for i := 1; i < len(levels); i++ {
		quoted, err := json.Marshal(levels[i-1])
		if err != nil {
			t.Fatal(err)
		}
		levels[i] = string(quoted[1 : len(quoted)-1])
	}
	return levels
}

// escapedSecretValues are secret values with whitespace, some ending in one
// or more backslashes, some holding quotes or backslash runs inside.
var escapedSecretValues = []string{
	`LEAKA one two\`, `LEAKB one two\\`, `LEAKC one two\\\`, `LEAKD one\ two\\ three`,
	`LEAKE a "quoted" b\`, `LEAKF tab\there \\"x\\" end\`, `LEAKG\ `, `LEAKH sp\ ace`,
}

// secretWords are the fragments of a secret value that must not survive
// redaction: its alphabetic runs of three or more letters.
func secretWords(value string) []string {
	return regexp.MustCompile(`[A-Za-z]{3,}`).FindAllString(value, -1)
}

// A value ending in backslashes is masked through its true closing quote at
// every serialisation level, and the text after it stays.
func TestRedactMasksJSONMarshalledSecretsWithTrailingBackslashes(t *testing.T) {
	for _, key := range []string{"api_key", "password", "client_secret"} {
		for _, value := range escapedSecretValues {
			doc := map[string]string{"1before": "KEEPBEFORE x", key: value, "3after": "KEEPAFTER y"}
			for level, in := range jsonLevels(t, doc) {
				got := Redact(in, nil)
				for _, word := range secretWords(value) {
					if strings.Contains(got, word) {
						t.Errorf("%s level %d value %q: fragment %q survives in %q", key, level+1, value, word, got)
					}
				}
				if strings.Count(got, MaskedPlaceholder) != 1 || !strings.Contains(got, "KEEPBEFORE x") || !strings.Contains(got, "KEEPAFTER y") {
					t.Errorf("%s level %d value %q: Redact = %q, want one mask with the neighbours kept", key, level+1, value, got)
				}
			}
		}
	}
}

// The same documents, at each level, through Spawn: DECK_EVENT_MESSAGE, the
// stdin JSON and the stored output tail carry no fragment of the secret.
func TestSpawnMasksJSONMarshalledSecretsWithTrailingBackslashesOnEverySurface(t *testing.T) {
	for i, value := range escapedSecretValues {
		doc := map[string]string{"api_key": value, "after": "KEEPAFTER"}
		for level, in := range jsonLevels(t, doc) {
			file := filepath.Join(t.TempDir(), "doc")
			if err := os.WriteFile(file, []byte("err: "+in+" tail\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			path, dir := captureScript(t, `echo "out: $DECK_EVENT_MESSAGE"; cat `+file+` >&2`)
			req := baseRequest(path)
			req.Event.Message = "got " + in + " finish"
			res, err := Spawn(context.Background(), req)
			if err != nil || res.Failed() {
				t.Fatalf("value %d level %d: Spawn = %+v, %v", i, level+1, res, err)
			}
			env := envMap(read(t, filepath.Join(dir, "env")))
			stdin := read(t, filepath.Join(dir, "stdin"))
			var p struct{ Event struct{ Message string } }
			if err := json.Unmarshal([]byte(stdin), &p); err != nil {
				t.Fatal(err)
			}
			for name, surface := range map[string]string{"env": env["DECK_EVENT_MESSAGE"], "payload": p.Event.Message, "output": res.Output} {
				for _, word := range secretWords(value) {
					if strings.Contains(surface, word) || strings.Contains(stdin, word) {
						t.Errorf("value %d level %d: %s %q carries %q", i, level+1, name, surface, word)
					}
				}
				if !strings.Contains(surface, MaskedPlaceholder) || !strings.Contains(surface, "KEEPAFTER") {
					t.Errorf("value %d level %d: %s %q, want a mask and KEEPAFTER", i, level+1, name, surface)
				}
			}
		}
	}
}

// Masking an escaped-JSON-shaped input stays linear: a 1 MiB run of
// backslashes and a 1 MiB run of `\"k\":` each cost about sixteen times what a
// sixteenth of the same run does.
func TestMaskSecretAssignmentsStaysLinearOnEscapedInputs(t *testing.T) {
	const size = 1 << 20
	for name, in := range map[string]string{
		"backslashes":  strings.Repeat(`\`, size),
		"escaped keys": strings.Repeat(`\"k\":`, size/len(`\"k\":`)+1)[:size],
	} {
		if got := requireMaskedLinearly(t, name, in, processCPU, maskSecretAssignments); len(got) > len(in)+len(MaskedPlaceholder) {
			t.Errorf("%s: output grew from %d to %d bytes", name, len(in), len(got))
		}
	}
}

// errorfer is the slice of testing.TB requireMaskedLinearly reports through,
// so the guard itself can be tested against a recorder.
type errorfer interface {
	Errorf(format string, args ...any)
}

const (
	// linearSample is the divisor of the smaller input: a sixteenth of in.
	linearSample = 16
	// maxLinearGrowth bounds cost(in) / cost(first sixteenth of in). Linear
	// masking measures about 16 and quadratic masking about 256, so the bound
	// is a factor of four from each. A CI phone needs that room: it has fast
	// and slow cores, and a pair whose halves ran on different ones measured
	// 2.8 times the linear ratio.
	maxLinearGrowth = 64
	// linearCostFloor is the least sample cost the ratio is taken
	// against, so a sample too cheap for the clock to resolve cannot turn
	// noise into a failure. A quadratic pass over 1 MiB costs far more than
	// maxLinearGrowth times this.
	linearCostFloor = 5 * time.Millisecond
)

// processCPU reports the user CPU time this process spends while f runs: the
// time its own code runs, which is the masker's work. Wall time stretches when
// the machine is busy with other work, which made the old one-second bound flake
// on a loaded CI agent running -race. System time is left out because it is the
// kernel's memory management, not the masker's: the whole input must grow the
// heap and takes hundreds of page faults where the sample, served from heap an
// earlier test left behind, takes about one. On a host where a fault is slow
// that charged the whole input 14x a quarter of it for a masker that is linear, in
// an extended build's Stability run.
func processCPU(f func()) time.Duration {
	used := func() time.Duration {
		var ru syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
			panic(err)
		}
		return time.Duration(ru.Utime.Nano())
	}
	before := used()
	f()
	return used() - before
}

// requireMaskedLinearly first runs mask once over all of in, unmeasured, so the
// memory the measured passes use has been touched before either of them. It
// then runs mask exactly once over the first sixteenth of in and exactly once
// over all of in, measuring each with cost, and reports a failure
// when the whole input costs more than maxLinearGrowth times the sixteenth
// (floored at linearCostFloor). It judges the growth rate, not an absolute time, so neither
// a -race build nor a loaded machine moves it, while a quadratic pass still
// fails it. There is no retry: the unmeasured pass comes before, and never
// depends on, the measured pair, and an over-bound pair is a failure whatever
// a later pair would measure. A collection runs before each
// invocation so earlier garbage is not charged to it. It returns the masked
// whole input.
func requireMaskedLinearly(t errorfer, name, in string, cost func(func()) time.Duration, mask func(string) string) string {
	sample := in[:len(in)/linearSample]
	// A collection cycle is charged to whichever invocation the allocation
	// crosses the heap goal in. The sample allocates too little to start one
	// and the whole input allocates enough to, so the whole input's cost would
	// carry concurrent mark work (on every idle P) that the sample's does not,
	// and the ratio would measure the collector rather than the masker. The
	// collector is off for both invocations; garbage is collected between them.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// The whole input must grow the heap by pages this process has never
	// touched, and the sample is served from pages an earlier test already
	// faulted in. On a virtualised host the first touch of a page is charged
	// to the touching code's user time (the hypervisor backs the page while
	// the guest instruction waits), so the whole input would pay a cost per
	// byte the sample does not, in the masker's own cost. One unmeasured pass
	// over the whole input, before either measurement and whatever they will
	// show, touches that memory first; both measured passes then reuse it.
	mask(in)
	runtime.GC()
	small := cost(func() { mask(sample) })
	runtime.GC()
	var got string
	full := cost(func() { got = mask(in) })
	if full > maxLinearGrowth*max(small, linearCostFloor) {
		t.Errorf("%s: masking %d bytes cost %v against %v for %d bytes (%.1fx), want at most %dx",
			name, len(in), full, small, len(sample), float64(full)/float64(max(small, 1)), maxLinearGrowth)
	}
	return got
}

type errorRecorder struct{ msgs []string }

func (r *errorRecorder) Errorf(format string, args ...any) {
	r.msgs = append(r.msgs, fmt.Sprintf(format, args...))
}

// sizeCost is a fake cost clock for the guard tests: it charges each masking
// invocation perByte(n) for an n-byte input, so a test can model a linear or a
// quadratic masker without burning real time. The returned masker counts its
// invocations.
func sizeCost(perByte func(n int) time.Duration) (cost func(func()) time.Duration, mask func(string) string, calls *int) {
	var last, n int
	mask = func(s string) string { n++; last = len(s); return s }
	cost = func(f func()) time.Duration { f(); return perByte(last) }
	return cost, mask, &n
}

// The linear-masking guard fails a quadratic masker on its single measured pair
// of invocations. Its one unmeasured pass over the whole input comes before the
// pair, and it never invokes the masker again after the pair to forgive it.
func TestMaskedLinearlyGuardFailsAQuadraticMaskerWithoutRetrying(t *testing.T) {
	cases := map[string]string{
		"backslashes":  strings.Repeat(`\`, 1<<12),
		"escaped keys": strings.Repeat(`\"k\":`, 1<<10),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			cost, mask, calls := sizeCost(func(n int) time.Duration { return time.Duration(n*n) * time.Microsecond })
			var measured, callsBeforeFirstMeasure int
			measuring := func(f func()) time.Duration {
				if measured == 0 {
					callsBeforeFirstMeasure = *calls
				}
				measured++
				return cost(f)
			}
			rec := &errorRecorder{}
			requireMaskedLinearly(rec, name, in, measuring, mask)
			if measured != 2 || *calls != 3 || callsBeforeFirstMeasure != 1 {
				t.Errorf("measured %d invocations, masker invoked %d times (%d before the first measurement), want 2 measured and 3 in all with only the unmeasured pass first",
					measured, *calls, callsBeforeFirstMeasure)
			}
			if len(rec.msgs) != 1 || !strings.Contains(rec.msgs[0], "want at most") {
				t.Errorf("quadratic masker reported %q, want one growth-rate failure", rec.msgs)
			}
		})
	}
}

// A linear masker passes however slow each byte is, and a sample too cheap to
// measure does not fail a cheap whole input.
func TestMaskedLinearlyGuardPassesLinearMaskers(t *testing.T) {
	in := strings.Repeat("a=b ", 1<<10)
	for name, perByte := range map[string]func(int) time.Duration{
		"slow linear": func(n int) time.Duration { return time.Duration(n) * time.Millisecond },
		"unmeasured sample": func(n int) time.Duration {
			if n < len(in) {
				return 0
			}
			return linearCostFloor
		},
	} {
		cost, mask, _ := sizeCost(perByte)
		rec := &errorRecorder{}
		if got := requireMaskedLinearly(rec, name, in, cost, mask); got != in {
			t.Errorf("%s: returned %d bytes, want the masked whole input", name, len(got))
		}
		if len(rec.msgs) != 0 {
			t.Errorf("%s: reported %q, want no failure", name, rec.msgs)
		}
	}
}

// The guard measures masking with the collector off, so no invocation
// is charged a concurrent collection cycle the other one does not start, and
// it restores the collector's setting afterwards.
func TestMaskedLinearlyGuardMeasuresWithTheCollectorOffAndRestoresIt(t *testing.T) {
	before := debug.SetGCPercent(100)
	defer debug.SetGCPercent(before)
	var seen []int
	mask := func(s string) string {
		// SetGCPercent returns the setting it replaces: -1 when the guard has
		// the collector off, 100 when it has not.
		p := debug.SetGCPercent(-1)
		seen = append(seen, p)
		return s
	}
	cost := func(f func()) time.Duration { f(); return time.Millisecond }
	requireMaskedLinearly(&errorRecorder{}, "gc probe", strings.Repeat("a=b ", 1<<8), cost, mask)
	if len(seen) != 3 || seen[0] != -1 || seen[1] != -1 || seen[2] != -1 {
		t.Errorf("collector setting during the three invocations = %v, want [-1 -1 -1]", seen)
	}
	if got := debug.SetGCPercent(100); got != 100 {
		t.Errorf("collector setting after the guard = %d, want the 100 it started with", got)
	}
}
