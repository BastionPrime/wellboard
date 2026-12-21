package profilecmd

import "testing"

func TestServicePIDs104(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      int
	}{
		{"nikki", `{}`, 0},
		{"nikki", `{"nikki":{"instances":{"nikki":{"running":true,"pid":42,"command":["/bin/sh","-c","/usr/bin/mihomo -d /etc/nikki/run"],"env":{"GOMAXPROCS":"2","WB_TEST_FLAG":"1"}}}}}`, 42},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"pid":123,"command":["/usr/bin/wellboard"],"env":{"WELLBOARD_PORT":"8090"}}}}}`, 123},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"PID":123,"command":["/usr/bin/wellboard"]}}}}`, -1},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"pid":123,"command":["/usr/bin/wellboard"],"env":{"A":"1","A":"2"}}}}}`, -1},
		{"wellboard", `{"wellboard":{"instances":{}}}`, 0},
		{"nikki", `{"nikki":{"instances":{"nikki":{"running":true,"pid":42,"command":["/bin/sh","-c","/usr/bin/mihomo -d /tmp/nikki >> /tmp/test.log 2>&1"],"respawn":{"threshold":5}}}}}`, 42},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"pid":123,"command":["/usr/bin/wellboard","--state","/etc/wellboard"]}}}}`, 123},
		{"nikki", `{"nikki":{"instances":{"nikki":{"running":false,"pid":42,"command":["/bin/sh","-c","/usr/bin/mihomo -d /tmp/test"]}}}}`, -1},
		{"nikki", `{"nikki":{"instances":{"other":{"running":true,"pid":42,"command":["/bin/sh","-c","/usr/bin/mihomo -d /tmp/test"]}}}}`, -1},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"pid":123,"command":["/usr/bin/other"]}}}}`, -1},
		{"wellboard", `{"wellboard":{"instances":{"wellboard":{"running":true,"pid":123,"pid":456,"command":["/usr/bin/wellboard"]}}}}`, -1},
		{"wellboard-core", `{"wellboard-core":{"instances":{"wellboard-core":{"running":true,"pid":42,"command":["/usr/bin/wellboard-core"]}}}}`, -1},
	} {
		pid, err := instancePID104(tc.name, []byte(tc.raw))
		if (err != nil) != (tc.want < 0) || err == nil && pid != tc.want {
			t.Errorf("%s: pid=%d err=%v want=%d", tc.name, pid, err, tc.want)
		}
	}
}

func TestServiceMatches104(t *testing.T) {
	for _, tc := range []struct {
		name string
		pid  int
		out  string
		want int
	}{
		{"nikki", 0, "", 0}, {"nikki", 42, "42\n", 42}, {"nikki", 42, "43\n", 43},
		{"nikki", 42, "44", -1}, {"nikki", 42, "42 43", -1}, {"nikki", 0, "42", -1},
		{"wellboard", 42, "42", 42}, {"wellboard", 42, "43", -1}, {"wellboard", 42, "", -1},
	} {
		got, err := serviceMatches104(tc.name, tc.pid, tc.out, func(pid int) int {
			if pid == 43 {
				return 42
			}
			return 1
		})
		if (err != nil) != (tc.want < 0) || err == nil && got != tc.want {
			t.Errorf("%s: pid=%d out=%q: got=%d err=%v", tc.name, tc.pid, tc.out, got, err)
		}
	}
}
