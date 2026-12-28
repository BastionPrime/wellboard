package profilecmd

import "testing"

func TestParseManualBackupArgs(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const flag = "--refresh-cache=" + id
	for _, tc := range []struct {
		name string
		args []string
		want string
		ok   bool
	}{
		{"retry", nil, "", true},
		{"refresh", []string{flag}, id, true},
		{"empty argument", []string{""}, "", false},
		{"bare id", []string{id}, "", false},
		{"unknown flag", []string{"--refresh=" + id}, "", false},
		{"missing equals", []string{"--refresh-cache"}, "", false},
		{"missing id", []string{"--refresh-cache="}, "", false},
		{"split", []string{"--refresh-cache", id}, "", false},
		{"short", []string{flag[:len(flag)-1]}, "", false},
		{"long", []string{flag + "0"}, "", false},
		{"uppercase", []string{flag[:len(flag)-1] + "F"}, "", false},
		{"nonhex", []string{flag[:len(flag)-1] + "g"}, "", false},
		{"whitespace", []string{flag + " "}, "", false},
		{"duplicate", []string{flag, flag}, "", false},
		{"extra", []string{flag, "extra"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseManualBackupArgs(tc.args)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("parseManualBackupArgs(%q) = (%q, %t), want (%q, %t)", tc.args, got, ok, tc.want, tc.ok)
			}
		})
	}
}
