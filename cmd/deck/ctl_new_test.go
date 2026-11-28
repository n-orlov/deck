package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCtlNewArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    ctlNewArgs
		wantErr string
	}{
		{name: "no arguments", args: nil},
		{name: "options and a message", args: []string{"--agent", "claude", "--name=n", "--cwd", "/w", "--permission", "yolo", "do X"},
			want: ctlNewArgs{create: newCreateArgs{agent: "claude", name: "n", cwd: "/w", permission: "yolo"}, message: "do X"}},
		{name: "message before options", args: []string{"do X", "--agent", "pi"},
			want: ctlNewArgs{create: newCreateArgs{agent: "pi"}, message: "do X"}},
		{name: "a message after -- may start with a dash", args: []string{"--agent", "pi", "--", "-fix it"},
			want: ctlNewArgs{create: newCreateArgs{agent: "pi"}, message: "-fix it"}},
		{name: "an option after -- is message text", args: []string{"--", "--agent"}, want: ctlNewArgs{message: "--agent"}},
		{name: "unknown option", args: []string{"--bogus"}, wantErr: "unknown option --bogus"},
		{name: "a leading-dash message needs --", args: []string{"-fix it"}, wantErr: "unknown option -fix it"},
		{name: "option without a value", args: []string{"--agent"}, wantErr: "--agent needs a value"},
		{name: "two messages", args: []string{"a", "b"}, wantErr: "new takes one message"},
		{name: "two messages across --", args: []string{"a", "--", "b"}, wantErr: "new takes one message"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCtlNewArgs(tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCtlNewArgs(%q) = %+v, %v; want %+v", tc.args, got, err, tc.want)
			}
		})
	}
}
