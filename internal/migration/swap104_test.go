package migration

import (
	"errors"
	"testing"
	"time"
)

func TestCheckSwapKits104(t *testing.T) {
	candidateErr := errors.New("candidate check failed")
	legacyErr := errors.New("legacy check failed")
	for _, tc := range []struct {
		name                    string
		candidate, legacy, want error
		blockCandidate          bool
	}{
		{"candidate fails first", candidateErr, legacyErr, candidateErr, false},
		{"legacy fails first", candidateErr, legacyErr, candidateErr, true},
		{"legacy alone fails", nil, legacyErr, legacyErr, true},
		{"both pass", nil, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidateStarted, legacyStarted := make(chan struct{}), make(chan struct{})
			release := make(chan struct{})
			defer func() {
				if release != nil {
					close(release)
				}
			}()
			gate := release
			done := make(chan error, 1)
			go func() {
				done <- checkSwapKits104(func() error {
					close(candidateStarted)
					if tc.blockCandidate {
						<-gate
					}
					return tc.candidate
				}, func() error {
					close(legacyStarted)
					if !tc.blockCandidate {
						<-gate
					}
					return tc.legacy
				})
			}()
			for _, started := range []<-chan struct{}{candidateStarted, legacyStarted} {
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("both checks must start before either blocked check is released")
				}
			}
			select {
			case err := <-done:
				t.Fatalf("returned before the blocked check finished: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			close(release)
			release = nil
			select {
			case err := <-done:
				if err != tc.want {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("did not return after both checks finished")
			}
		})
	}
}
