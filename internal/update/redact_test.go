package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

const sentinel = "unit-mirror-password-sentinel"

func credURL(srv *httptest.Server) string {
	return strings.Replace(srv.URL, "http://", "http://mirror-user:"+sentinel+"@", 1)
}

func TestRedactText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"GET http://u:" + sentinel + "@127.0.0.1:80/x: 500", "GET http://***@127.0.0.1:80/x: 500"},
		{"https://" + sentinel + "@host/a", "https://***@host/a"}, // a bare token user
		{"https://host/a?token=" + sentinel + "&x=1", "https://host/a?token=***&x=***"},
		{`Get "ftp://a:b@h/p": refused`, `Get "ftp://***@h/p": refused`},
		{"no url here, 5 @ 3", "no url here, 5 @ 3"},
		{"https://github.com/n-orlov/deck/releases", "https://github.com/n-orlov/deck/releases"},
	} {
		if got := RedactText(c.in); got != c.want {
			t.Errorf("RedactText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestRedactErrKeepsCause: the redacted error still unwraps to its cause.
func TestRedactErrKeepsCause(t *testing.T) {
	r := &Refusal{Reason: RefusedDev, Message: "see http://u:" + sentinel + "@h/"}
	err := redactErr(r, "")
	if strings.Contains(err.Error(), sentinel) || !IsRefusal(err) {
		t.Errorf("redactErr = %q, IsRefusal %v", err, IsRefusal(err))
	}
	plain := errors.New("plain")
	if !errors.Is(redactErr(plain, "https://u:pw-long@h/"), plain) || redactErr(nil, "") != nil {
		t.Error("a clean error was wrapped")
	}
}

// TestGetErrorsRedactURLCredentials covers the three failures get formats
// itself: HTTP status, body read and size limit.
func TestGetErrorsRedactURLCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			http.Error(w, "x", http.StatusInternalServerError)
		case "/short":
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte("abc"))
		default:
			_, _ = w.Write([]byte("0123456789"))
		}
	}))
	defer srv.Close()
	base := credURL(srv)
	for path, want := range map[string]string{"/500": "500 Internal Server Error", "/short": "unexpected EOF", "/big": "larger than 5 bytes"} {
		_, err := get(context.Background(), newClient(), base+path, 5)
		if err == nil || strings.Contains(err.Error(), sentinel) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("get %s: err = %v, want %q, the host and no password", path, err, want)
		}
	}
}

// TestRunAndCheckRedactEveryFailure drives the exported entry points against
// a credentialed mirror that fails in each way; the old binary stays put.
func TestRunAndCheckRedactEveryFailure(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := credURL(dead)
	dead.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/"+tagV, http.StatusFound)
			return
		}
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer srv.Close()
	exe := filepath.Join(t.TempDir(), "deck")
	if err := testexec.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	for name, base := range map[string]string{
		"status":      credURL(srv),
		"unreachable": deadURL,
		"scheme":      "ftp://u:" + sentinel + "@mirror.example/x",
		"https-host":  "https://u:" + sentinel + "@127.0.0.1:1",
		"unparsable":  "http://u:" + sentinel + "@[::1/x",
	} {
		_, err := Run(context.Background(), Options{BaseURL: base, Exe: exe, Current: "v0.0.1"})
		if err == nil || strings.Contains(err.Error(), sentinel) {
			t.Errorf("%s: Run err = %v", name, err)
		}
		_, err = Check(context.Background(), Options{BaseURL: base, Exe: exe, Current: "v0.0.1"})
		if err != nil && strings.Contains(err.Error(), sentinel) || err == nil && name != "status" {
			t.Errorf("%s: Check err = %v", name, err)
		}
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("binary = %q after failed updates", b)
	}
}

// oddPasswords are valid (or merely tolerated) URL passwords whose bytes a
// "safe character" regex misses: Go's url.Parse takes the userinfo up to the
// LAST '@' and accepts ' ( ) ! $ & * + , ; = ~ % in it. Each one holds the word
// "sentinel" in every piece a partial match could leave behind.
var oddPasswords = map[string]string{
	"apostrophe":  "independent'sentinel-password",
	"at sign":     "sentinel-left@sentinel-right",
	"sub-delims":  "sentinel(!$&*+,;=~)sentinel",
	"percent":     "sentinel%27quoted%40sentinel",
	"apostrophe@": "it's-sentinel@'sentinel'",
}

// TestRedactTextFollowsURLParse: the userinfo masked in free text is exactly
// what url.Parse would take as userinfo, whatever bytes the password holds,
// and the host after it survives.
func TestRedactTextFollowsURLParse(t *testing.T) {
	for name, pw := range oddPasswords {
		raw := "http://mirror:" + pw + "@127.0.0.1:8080/releases/latest"
		u, err := url.Parse(raw)
		if err != nil || u.Host != "127.0.0.1:8080" {
			t.Fatalf("%s: url.Parse(%q) = %v, %v; the row is not a valid URL", name, raw, u, err)
		}
		for _, msg := range []string{
			"GET " + raw + ": 503 Service Unavailable",
			`Get "` + raw + `": dial tcp: connection refused`,
			"GET " + raw + "?token=x: 500",
		} {
			got := RedactText(msg)
			if strings.Contains(got, "sentinel") || !strings.Contains(got, "http://***@127.0.0.1:8080/releases/latest") {
				t.Errorf("%s: RedactText(%q) = %q", name, msg, got)
			}
		}
	}
	for _, c := range []struct{ in, want string }{
		{"GET https://h/x?token=sentinel'quoted&a=1: 500", "GET https://h/x?token=***&a=*** 500"},
		{"GET https://h/x?k=sentinel(1)!$*: 500", "GET https://h/x?k=*** 500"},
		{"see http://h/a and mail me@example.com", "see http://h/a and mail me@example.com"},
	} {
		if got := RedactText(c.in); got != c.want {
			t.Errorf("RedactText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestRedactURLUnparsable: a configured URL url.Parse refuses (a space, a '/'
// or a control byte in the password, no "://") is still masked up to its
// last '@', and the host stays.
func TestRedactURLUnparsable(t *testing.T) {
	for _, raw := range []string{
		"http://u:sentinel pass@mirror.example/x",
		"http://u:sentinel/pass@mirror.example/x",
		"http://u:sentinel\x7fpass@mirror.example/x",
		"u:sentinel-pass@mirror.example/x",
		"https://u:sentinel@pass@mirror.example/x?t=sentinel'x",
	} {
		got := RedactURL(raw)
		if strings.Contains(got, "sentinel") || !strings.Contains(got, "***@mirror.example/x") {
			t.Errorf("RedactURL(%q) = %q", raw, got)
		}
	}
}

// TestRedactKnownCoversReencodedSecrets: a cause that quotes the configured
// password decoded or re-escaped, outside any URL shape, is masked too.
func TestRedactKnownCoversReencodedSecrets(t *testing.T) {
	odd := "sentinel%27pw%40x"
	configured := "https://mirror:" + odd + "@mirror.example/base?token=sentinel-token%21"
	for _, msg := range []string{
		"auth failed for password sentinel'pw@x",
		"auth failed for sentinel%27pw%40x",
		"token sentinel-token! rejected",
		`Get "https://mirror:***@mirror.example/base?token=sentinel-token%21/releases/latest": EOF`,
	} {
		got := RedactKnown(msg, configured)
		if strings.Contains(got, "sentinel") {
			t.Errorf("RedactKnown(%q) = %q", msg, got)
		}
	}
	if got := RedactKnown("mirror.example said 500", configured); got != "mirror.example said 500" {
		t.Errorf("a message with no secret changed: %q", got)
	}
}

// TestRunAndCheckRedactOddPasswords drives Run and Check against a loopback
// mirror answering 503 for every odd password: no piece of it reaches the
// error, the status and host do, and the binary is untouched.
func TestRunAndCheckRedactOddPasswords(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/"+tagV, http.StatusFound)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	exe := filepath.Join(t.TempDir(), "deck")
	if err := testexec.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	for name, pw := range oddPasswords {
		base := strings.Replace(srv.URL, "http://", "http://mirror:"+pw+"@", 1)
		_, err := Run(context.Background(), Options{BaseURL: base, Exe: exe, Current: "v0.0.1", Version: tagV})
		if err == nil || strings.Contains(err.Error(), "sentinel") || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: Run err = %v", name, err)
		}
		t.Setenv(EnvBaseURL, base)
		_, err = Run(context.Background(), Options{Exe: exe, Current: "v0.0.1"})
		if err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("%s: Run via %s err = %v", name, EnvBaseURL, err)
		}
		t.Setenv(EnvBaseURL, "")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("binary = %q after failed updates", b)
	}
}

// breakingSecrets are credentials holding a byte that ends a free-text match
// (a double quote, a backslash, angle brackets, whitespace), placed in the
// query and in the userinfo of a configured URL. Every piece a match cut at
// that byte could leave behind holds "sentinel".
var breakingSecrets = map[string]string{
	"query quote":        "?token=sentinel-left\"sentinel-tail",
	"query backslash":    "?token=sentinel-left\\sentinel-tail",
	"query angle":        "?token=sentinel-left<sentinel-mid>sentinel-tail",
	"query space":        "?k=1&token=sentinel-left sentinel-tail",
	"userinfo quote":     "mirror:sentinel-left\"sentinel-tail@",
	"userinfo backslash": "mirror:sentinel-left\\sentinel-tail@",
	"userinfo angle":     "mirror:sentinel-left<sentinel-tail>@",
}

// breakingURL puts a breakingSecrets entry into srvURL: a query after the
// host, a userinfo before it.
func breakingURL(srvURL, secret string) string {
	if strings.HasPrefix(secret, "?") {
		return srvURL + secret
	}
	return strings.Replace(srvURL, "http://", "http://"+secret, 1)
}

// TestRedactTextQuotedEscapes: inside a Go-quoted URL (a net/http *url.Error)
// a secret's '"' is written \" and its '\' is written \; the escape is part
// of the secret, not its end, and the closing quote still ends the match.
func TestRedactTextQuotedEscapes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`Get "https://h/x?token=sentinel-a\"sentinel-b": EOF`, `Get "https://h/x?token=***": EOF`},
		{`Get "https://h/x?token=sentinel-a\\sentinel-b&c=d": EOF`, `Get "https://h/x?token=***&c=***": EOF`},
		{`Get "https://u:sentinel-a\"sentinel-b@h/x": EOF`, `Get "https://***@h/x": EOF`},
		{`Get "https://u:sentinel-a\\sentinel-b@h/x": EOF`, `Get "https://***@h/x": EOF`},
	} {
		if got := RedactText(c.in); got != c.want {
			t.Errorf("RedactText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestRedactKnownAfterPartialRedaction: text an earlier pattern pass already
// cut at a breaking byte still loses every remaining piece of the configured
// secret, and a Go-quoted copy of it is masked whole.
func TestRedactKnownAfterPartialRedaction(t *testing.T) {
	configured := "http://127.0.0.1:1?token=sentinel-left\"sentinel-tail"
	for _, msg := range []string{
		`GET http://127.0.0.1:1?token=***"sentinel-tail/releases/download/v8.4.1/a.tar.gz: 503 Service Unavailable`,
		`Get "http://127.0.0.1:1?token=sentinel-left\"sentinel-tail/releases/latest": EOF`,
		"token sentinel-left%22sentinel-tail rejected",
	} {
		got := RedactKnown(msg, configured)
		if strings.Contains(got, "sentinel") || !strings.Contains(got, "127.0.0.1") && strings.Contains(msg, "127.0.0.1") {
			t.Errorf("RedactKnown(%q) = %q", msg, got)
		}
	}
}

// TestRunAndCheckRedactBreakingSecrets drives Run (pinned and latest) and
// Check against a loopback mirror answering 503, and Check against a dead
// one, for every breakingSecrets URL: no piece of the secret reaches the
// error, the pinned download's error still names the host, and the binary is
// untouched.
func TestRunAndCheckRedactBreakingSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/"+tagV, http.StatusFound)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	exe := filepath.Join(t.TempDir(), "deck")
	if err := testexec.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	for name, secret := range breakingSecrets {
		base := breakingURL(srv.URL, secret)
		for _, o := range []Options{
			{BaseURL: base, Exe: exe, Current: "v0.0.1", Version: tagV},
			{BaseURL: base, Exe: exe, Current: "v0.0.1"},
		} {
			_, err := Run(context.Background(), o)
			if err == nil || strings.Contains(err.Error(), "sentinel") || o.Version != "" && !strings.Contains(err.Error(), "127.0.0.1") {
				t.Errorf("%s: Run(version %q) err = %v", name, o.Version, err)
			}
		}
		for _, b := range []string{base, breakingURL(deadURL, secret)} {
			_, err := Check(context.Background(), Options{BaseURL: b, Exe: exe, Current: "v0.0.1"})
			if err != nil && strings.Contains(err.Error(), "sentinel") {
				t.Errorf("%s: Check(reachable %v) err = %v", name, b == base, err)
			}
		}
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("binary = %q after failed updates", b)
	}
}

// shortSecrets are credentials shorter than minKnownSecret, or whose pieces
// are, holding a byte that ends a free-text match. Each holds a one-byte tail
// ("Z", "W", "Y") that no diagnostic of a failed update contains.
var shortSecrets = map[string]string{
	"query angle":       "?t=K>Z",
	"query space":       "?t=K Z",
	"query quote":       "?t=K\"Z",
	"query backslash":   "?t=K\\Z",
	"query second pair": "?a=1&t=K>Z&b=2",
	"query one byte":    "?t=Z",
	"userinfo space":    "m:K Z@",
	"userinfo angle":    "m:K>Z@",
	"userinfo quote":    "m:K\"Z@",
	"userinfo one byte": "m:Z@",
}

// TestRedactShortBreakingSecrets: a configured credential of any length is
// masked whole, wherever a message quotes the URL, however an earlier pass cut it.
func TestRedactShortBreakingSecrets(t *testing.T) {
	for name, secret := range shortSecrets {
		cfg := breakingURL("http://127.0.0.1:9", secret)
		for _, msg := range []string{
			"GET " + cfg + "/releases/download/v1/a.tar.gz: 503 Service Unavailable",
			fmt.Sprintf("Get %q: dial tcp 127.0.0.1:9: connect: refused", cfg+"/releases/latest"),
			"GET " + RedactURL(cfg) + ": larger than 5 bytes",
		} {
			got := RedactKnown(msg, cfg)
			if strings.Contains(got, "Z") || !strings.Contains(got, "127.0.0.1") {
				t.Errorf("%s: RedactKnown(%q) = %q", name, msg, got)
			}
		}
		if got := RedactURL(cfg); strings.Contains(got, "Z") || !strings.Contains(got, "127.0.0.1:9") {
			t.Errorf("%s: RedactURL(%q) = %q", name, cfg, got)
		}
	}
	// Ordinary words are not rewritten because a credential is one byte long.
	if got := RedactKnown("Zebra crossing at ?x=1", "http://h/?t=Z"); got != "Zebra crossing at ?x=***" {
		t.Errorf("RedactKnown rewrote an ordinary word: %q", got)
	}
}

// TestRunAndCheckRedactShortSecrets drives Run (pinned and latest) and Check
// (reachable 503 and dead mirror) with every shortSecrets URL: no byte of the
// credential reaches the error, the pinned download's error still names the
// host, and the binary is untouched.
func TestRunAndCheckRedactShortSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" || strings.HasSuffix(r.URL.RawQuery, "/releases/latest") {
			http.Redirect(w, r, "/releases/tag/"+tagV, http.StatusFound)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	exe := filepath.Join(t.TempDir(), "deck")
	if err := testexec.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(exe)
	t.Setenv("PATH", t.TempDir())
	for name, secret := range shortSecrets {
		base := breakingURL(srv.URL, secret)
		for _, o := range []Options{
			{BaseURL: base, Exe: exe, Current: "v0.0.1", Version: tagV},
			{BaseURL: base, Exe: exe, Current: "v0.0.1"},
			{BaseURL: breakingURL(deadURL, secret), Exe: exe, Current: "v0.0.1", Version: tagV},
		} {
			_, err := Run(context.Background(), o)
			if err == nil || strings.Contains(err.Error(), "Z") || strings.Contains(err.Error(), "K") {
				t.Errorf("%s: Run(%q, version %q) err = %v", name, o.BaseURL, o.Version, err)
			}
			if err != nil && o.Version != "" && !strings.Contains(err.Error(), "127.0.0.1") {
				t.Errorf("%s: Run err %q lost the host", name, err)
			}
		}
		for _, b := range []string{base, breakingURL(deadURL, secret)} {
			_, err := Check(context.Background(), Options{BaseURL: b, Exe: exe, Current: "v0.0.1"})
			if err != nil && (strings.Contains(err.Error(), "Z") || strings.Contains(err.Error(), "K")) {
				t.Errorf("%s: Check(%q) err = %v", name, b, err)
			}
		}
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("binary = %q after failed updates", b)
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("directory holds %d entries after failed updates", len(es))
	}
}
