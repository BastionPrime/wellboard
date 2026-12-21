package migration

import (
	"fmt"
	"strings"
	"testing"
)

func TestCandidateRemovalPlan104(t *testing.T) {
	pkgs := []package104{
		{name: "luci-app-wellboard", version: "1.0.5-r1"},
		{name: "wellboard", version: "1.0.5-r1"},
		{name: "wellboard-core", version: "1.0.5-r1"},
	}
	lines := make([]string, 0, len(pkgs))
	for i, p := range pkgs {
		lines = append(lines, fmt.Sprintf("(%d/3) Purging %s (%s)", i+1, p.name, p.version))
	}
	plan := strings.Join(lines, "\n") + "\nOK: 54.6 MiB in 3 packages\n"
	if !validateAPKPlan104([]byte(plan), pkgs, removeCandidate104) {
		t.Fatal("expected three removals")
	}
	add := strings.ReplaceAll(plan, "Purging", "Installing")
	if !validateAPKPlan104([]byte(add), pkgs, installCandidate104) || validateAPKPlan104([]byte(plan), pkgs, installCandidate104) || validateAPKPlan104([]byte(add), pkgs, removeCandidate104) {
		t.Fatal("install/removal plan confusion")
	}
	for name, bad := range map[string]string{
		"extra":     strings.Replace(plan, "OK:", "(4/4) Purging firewall4 (1-r1)\nOK:", 1),
		"other":     strings.Replace(plan, "wellboard-core", "firewall4", 1),
		"version":   strings.Replace(plan, pkgs[0].version, "1.0.5-r999", 1),
		"duplicate": strings.Replace(plan, "wellboard-core", "wellboard", 1),
		"missing":   strings.Replace(plan, lines[1]+"\n", "", 1),
		"operation": strings.Replace(plan, "Purging", "Installing", 1),
		"failed":    strings.Replace(plan, "OK:", "ERROR:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if validateAPKPlan104([]byte(bad), pkgs, removeCandidate104) {
				t.Fatal("unexpected removal accepted")
			}
		})
	}
}

func TestUnboundRecoveryRefused104(t *testing.T) {
	if len(candidatePackages104) != 0 || len(candidateRecords104) != 0 {
		t.Skip("post-package recovery build")
	}
	called := false
	err := PrepareRecovery104("", "", func() (ServicePIDs104, error) {
		called = true
		return ServicePIDs104{}, nil
	})
	if err != ErrAPKKit || called {
		t.Fatal("unbound program must not prepare migration")
	}
	if err := candidateTransition104("", "", recoveryRecord104{}, nil, ""); err != ErrAPKKit {
		t.Fatal("unbound program accepted a transition")
	}
}
