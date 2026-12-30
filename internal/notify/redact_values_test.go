package notify

import (
	"strings"
	"testing"
)

// SPEC §10.1: env values never appear. KEY=VALUE masking changes a text that
// holds one, so a value looked for only afterwards is no longer found and the
// rest of it stays readable. Each text must come out with no part of the value
// and with one placeholder for each merged span.
func TestRedactMasksAnEnvValueWholeThatThePairMaskingWouldChange(t *testing.T) {
	const mask = MaskedPlaceholder
	const (
		multiLine  = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkq\nhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----"
		dsn        = "host=db.internal user=app password=s3cr3t-pw dbname=prod sslmode=require"
		urlDSN     = "postgres://db.internal/prod?password=s3cr3t-pw&sslmode=require"
		jsonConfig = `{"user":"app","api_key":"k-123456","host":"db.internal"}`
	)
	for name, tc := range map[string]struct {
		env      map[string]string
		in, want string
	}{
		"several lines": {
			env:  map[string]string{"PRIVATE_KEY": multiLine},
			in:   "PRIVATE_KEY=" + multiLine + "\nHOME=/home/u",
			want: "PRIVATE_KEY=" + mask + "\nHOME=/home/u",
		},
		"connection string": {
			env:  map[string]string{"DATABASE_DSN": dsn},
			in:   "dial failed: dsn " + dsn + " (timeout)",
			want: "dial failed: dsn " + mask + " (timeout)",
		},
		"connection URL": {
			env:  map[string]string{"DATABASE_URL": urlDSN},
			in:   "dial " + urlDSN + " failed",
			want: "dial " + mask + " failed",
		},
		"JSON value": {
			env:  map[string]string{"SERVICE_CONFIG": jsonConfig},
			in:   "config " + jsonConfig + " rejected",
			want: "config " + mask + " rejected",
		},
		"two values that overlap": {
			env:  map[string]string{"A": "abcdef", "B": "defghi"},
			in:   "got abcdefghi end",
			want: "got " + mask + " end",
		},
		"a chain of three values": {
			env:  map[string]string{"A": "abcd", "B": "cdef", "C": "efgh"},
			in:   "abcdefgh abcd",
			want: mask + " " + mask,
		},
		"a value that overlaps itself": {
			env:  map[string]string{"A": "abab"},
			in:   "got abababab end",
			want: "got " + mask + " end",
		},
		"a value that overlaps a pair's value": {
			env:  map[string]string{"A": "v1 and the rest"},
			in:   "API_TOKEN=pre-v1 and the rest, done",
			want: "API_TOKEN=" + mask + ", done",
		},
		"a value holding a whole secret shape": {
			env:  map[string]string{"A": "run --password hunter2 --host db"},
			in:   "cmd: run --password hunter2 --host db; exit 1",
			want: "cmd: " + mask + "; exit 1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Redact(tc.in, tc.env); got != tc.want {
				t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// A value is also looked for in the text as the pair masking leaves it. What is
// found there is masked in one with the span it reaches into, never a second
// time over the placeholder.
func TestRedactFindsValuesAfterThePairMaskingToo(t *testing.T) {
	const mask = MaskedPlaceholder
	for name, tc := range map[string]struct {
		value, in, want string
	}{
		"value of the placeholder's own byte": {"*", "API_TOKEN=abc ok * API_KEY=d", "API_TOKEN=" + mask + " ok " + mask + " API_KEY=" + mask},
		"value that ends in a placeholder":    {"token=" + mask, "sent token=abc123 ok", "sent " + mask + " ok"},
		"value that starts in a placeholder":  {mask + " tail", "API_KEY=abc123 tail ok", "API_KEY=" + mask + " ok"},
		"value across two placeholders":       {mask + " Bearer " + mask, "Bearer one Bearer two end", "Bearer " + mask + " end"},
		"value after the last placeholder":    {"ok", "API_TOKEN=a API_KEY=b ok", "API_TOKEN=" + mask + " API_KEY=" + mask + " " + mask},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Redact(tc.in, map[string]string{"A": tc.value}); got != tc.want {
				t.Errorf("Redact(%q) with %q = %q, want %q", tc.in, tc.value, got, tc.want)
			}
		})
	}
}

// The identity fields are masked by value alone, and overlapping values leave
// no remainder there either.
func TestScrubMasksOverlappingValuesAsOneSpan(t *testing.T) {
	env := map[string]string{"A": "abcdef", "B": "defghi"}
	if got, want := scrub("/srv/abcdefghi/x", env), "/srv/"+MaskedPlaceholder+"/x"; got != want {
		t.Errorf("scrub = %q, want %q", got, want)
	}
}

// Redact with env values stays linear: a megabyte that holds every value many
// times, overlapping values and secret shapes, and a megabyte that is one long
// run of a value that repeats itself, each cost about sixteen times what their
// first sixteenth does.
func TestRedactWithEnvValuesStaysLinearOnAVeryLongText(t *testing.T) {
	const size = 1 << 20
	multiLine := "-----BEGIN KEY-----\nbody-LEAK\n-----END KEY-----"
	env := map[string]string{
		"PRIVATE_KEY": multiLine,
		"DSN":         "host=db password=pw-LEAK name=LEAK",
		"A":           "abcdef-LE",
		"B":           "-LEAK-ghi",
		"ABSENT":      "not in the text",
		"RUN":         strings.Repeat("z", 1<<10),
	}
	unit := "PRIVATE_KEY=" + multiLine + " " + env["DSN"] + " abcdef-LEAK-ghi --token tok-LEAK zz "
	for name, in := range map[string]string{
		"many values":  strings.Repeat(unit, size/len(unit)),
		"one long run": strings.Repeat("z", size),
	} {
		got := requireMaskedLinearly(t, name, in, processCPU, func(s string) string { return Redact(s, env) })
		if strings.Contains(got, "LEAK") || strings.Contains(got, env["RUN"]) {
			t.Errorf("%s: an env value survived in a %d-byte text", name, len(in))
		}
		if name == "one long run" && got != MaskedPlaceholder {
			t.Errorf("%s: got %d bytes, want one placeholder", name, len(got))
		}
	}
}
