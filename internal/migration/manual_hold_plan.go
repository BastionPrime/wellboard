package migration

import (
	"slices"
	"strings"
)

func manualHoldNames() []string {
	return []string{"curl", "kmod-dummy", "kmod-nf-socket", "kmod-nft-socket", "yq"}
}

func manualHoldPlanMatches(plan []byte, names []string, release bool) bool {
	allowed := manualHoldNames()
	if len(names) == 0 || len(names) > len(allowed) {
		return false
	}
	want := make(map[string]bool, len(names))
	for i, name := range names {
		if !slices.Contains(allowed, name) || (i > 0 && names[i-1] >= name) {
			return false
		}
		want[name] = true
	}

	text := string(plan)
	if release {
		const header = "World updated, but the following packages are not removed due to:\n"
		const deps = "nikki luci-app-nikki"
		const last = "luci-i18n-nikki-ru"
		if !strings.HasPrefix(text, header) || !strings.HasSuffix(text, "\n") {
			return false
		}
		text = text[len(header):]
		for len(want) > 0 {
			line, rest, ok := strings.Cut(text, "\n")
			if !ok {
				return false
			}
			text = rest
			name, _, _ := strings.Cut(strings.TrimPrefix(line, "  "), ": ")
			if !want[name] {
				return false
			}
			prefix := "  " + name + ": "
			if line == prefix+deps {
				wrapped := strings.Repeat(" ", len(prefix)) + last + "\n"
				if !strings.HasPrefix(text, wrapped) {
					return false
				}
				text = text[len(wrapped):]
			} else if line != prefix+deps+" "+last {
				return false
			}
			delete(want, name)
		}
		if !strings.HasPrefix(text, "\n") {
			return false
		}
		text = text[1:]
	}

	summary, ok := strings.CutPrefix(strings.TrimSuffix(text, "\n"), "OK: ")
	return ok && strings.TrimSpace(summary) != "" && !strings.ContainsAny(summary, "\n\r\x00")
}
