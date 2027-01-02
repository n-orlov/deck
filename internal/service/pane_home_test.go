package service

import "testing"

func TestPasswdHome(t *testing.T) {
	const entries = "root:x:0:0:root:/root:/bin/sh\nbroken:x:1000\nme:x:1000:1000::/home/me:/bin/sh\n"
	for uid, want := range map[string]string{"0": "/root", "1000": "/home/me", "100": ""} {
		if got := passwdHome(entries, uid); got != want {
			t.Errorf("home of %s = %q, want %q", uid, got, want)
		}
	}
}
