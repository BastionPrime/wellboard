package migration

import (
	"bufio"
	"bytes"
	"slices"
	"strings"
)

// Derive the request only from the signed-off package inventory, never from
// the current world file: it may already be partway through a rollback.
func manualHoldFor(state manualState) (string, error) {
	allowed := manualHoldNames()
	installed := make(map[string]bool, len(allowed))
	sc := bufio.NewScanner(bytes.NewReader(state.db))
	sc.Buffer(make([]byte, 4096), 1<<20)
	for sc.Scan() {
		if !bytes.HasPrefix(sc.Bytes(), []byte("P:")) {
			continue
		}
		name := sc.Text()[2:]
		if slices.Contains(allowed, name) {
			if installed[name] {
				return "", ErrAPKInventory
			}
			installed[name] = true
		}
	}
	if sc.Err() != nil || len(state.world) == 0 || state.world[len(state.world)-1] != '\n' || bytes.ContainsAny(state.world, "\x00\r") {
		return "", ErrAPKInventory
	}
	lines := strings.Split(string(state.world[:len(state.world)-1]), "\n")
	for _, line := range lines {
		name := strings.TrimPrefix(line, "!")
		if i := strings.IndexAny(name, "@<>=~"); i >= 0 {
			name = name[:i]
		}
		if installed[name] && strings.HasPrefix(line, "!") {
			return "", ErrAPKInventory
		}
		delete(installed, name)
	}
	if len(installed) == 0 {
		return "", nil
	}
	for i, line := range lines {
		if line == "" || (i > 0 && lines[i-1] >= line) {
			return "", ErrAPKInventory
		}
	}
	var hold []string
	for _, name := range allowed {
		if installed[name] {
			hold = append(hold, name)
		}
	}
	return strings.Join(hold, " "), nil
}

func manualHoldArgs(args []string, verb string) bool {
	if len(args) < 2 || args[0] != verb || (verb != "add" && verb != "del") {
		return false
	}
	allowed := manualHoldNames()
	if len(args)-1 > len(allowed) {
		return false
	}
	for i, name := range args[1:] {
		if !slices.Contains(allowed, name) || (i > 0 && args[i] >= name) {
			return false
		}
	}
	return true
}

func manualHeldState(baseline manualState) (manualState, []string, error) {
	if baseline.hold == "" {
		return baseline, nil, nil
	}
	want, err := manualHoldFor(baseline)
	if err != nil || want != baseline.hold {
		return manualState{}, nil, ErrAPKInventory
	}
	names := strings.Split(want, " ")
	lines := strings.Split(string(baseline.world[:len(baseline.world)-1]), "\n")
	lines = append(lines, names...)
	slices.Sort(lines)
	held := baseline
	held.world = []byte(strings.Join(lines, "\n") + "\n")
	if len(held.world) > 1<<20 {
		return manualState{}, nil, ErrAPKInventory
	}
	return held, names, nil
}
