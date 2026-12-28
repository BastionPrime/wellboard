package nikki

import (
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"strings"
)

const factorySourceSection = "subscription"
const factorySourceURL = "http://example.com/default.yaml"

const manualOfflineSubscriptions = offlineSubscriptionCursor + `
let values = {};
let count = 0;
let omitted = false;
let ok = cursor.foreach("3", "subscription", function(row) {
 if (row[".name"] === "` + factorySourceSection + `" && row[".anonymous"] === false &&
     row.name === "default" && row.url === "` + factorySourceURL + `" &&
     row.user_agent === "clash" && row.prefer === "remote") {
  if (omitted) exit(1);
  omitted = true;
 } else {
  values[sprintf("section%d", count++)] = { ".type": "subscription", ".index": row[".index"], section: row[".name"], name: row.name, url: row.url, prefer: row.prefer ?? "remote" };
 }
});
if (!ok || !count) exit(1);
print(sprintf("%J", { values: values, omitted: omitted }));`

// ReadManualSubscriptionEntries is for manual offline import only. If a factory
// source is omitted, the caller must verify the absence of its offline cache.
func ReadManualSubscriptionEntries(ctx context.Context, dir string) ([]SubscriptionEntry, int, bool, error) {
	return offlineSubscriptionEntries(ctx, dir, true)
}

var factorySourceReference = regexp.MustCompile(`(^|[^a-zA-Z0-9_])subscription([^a-zA-Z0-9_]|$)`)

func verifyFactorySourceText(file *os.File, size int64, entries []SubscriptionEntry) bool {
	data := make([]byte, int(size))
	defer clear(data)
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, size), data); err != nil {
		return false
	}
	return unambiguousFactorySource(data, entries)
}

// The native parser can collapse repeated declarations and overwritten options.
// Authorize the omission only if those cannot hide a modification or reference.
func unambiguousFactorySource(data []byte, entries []SubscriptionEntry) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	otherProfiles := make(map[string]bool)
	otherURLs := make(map[string]bool)
	for _, entry := range entries {
		if strings.HasPrefix(entry.URL, "https://") {
			otherURLs[entry.URL] = true
			for _, section := range entry.Sections {
				otherProfiles["subscription:"+section] = true
			}
		}
	}
	expected := map[string]string{"name": "default", "url": factorySourceURL, "user_agent": "clash", "prefer": "remote"}
	found, inFactory := false, false
	var sectionType string
	// Accept only unambiguous UCI statements when proving the exception. The
	// ordinary import continues to use the native parser without this guard.
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		for len(line) != 0 {
			words, rest, ok := factorySourceStatement(line)
			if !ok {
				return false
			}
			line = rest
			if len(words) == 0 {
				continue
			}
			switch words[0] {
			case "config":
				if len(words) < 2 || len(words) > 3 {
					return false
				}
				sectionType = words[1]
				inFactory = len(words) == 3 && words[2] == factorySourceSection
				if inFactory {
					if found || words[1] != "subscription" {
						return false
					}
					found = true
				}
			case "option", "list":
				if len(words) != 3 {
					return false
				}
				key, value := words[1], words[2]
				if inFactory {
					want, exists := expected[key]
					if words[0] != "option" || !exists || value != want {
						return false
					}
					delete(expected, key)
				} else if factorySourceReference.MatchString(value) {
					otherProfile := words[0] == "option" && sectionType == "config" && key == "profile" && otherProfiles[value]
					otherURL := words[0] == "option" && sectionType == "subscription" && key == "url" && otherURLs[value]
					if !otherProfile && !otherURL {
						return false
					}
				}
			default:
				return false
			}
		}
	}
	return found && len(expected) == 0
}

func factorySourceStatement(line []byte) ([]string, []byte, bool) {
	var words []string
	for i := 0; i < len(line); {
		switch line[i] {
		case ' ', '\t', '\r':
			i++
			continue
		case '#':
			return words, nil, true
		case ';':
			return words, line[i+1:], true
		}
		if len(words) == 3 {
			return nil, nil, false
		}
		var word []byte
		for i < len(line) && !strings.ContainsRune(" \t\r;", rune(line[i])) {
			c := line[i]
			i++
			switch c {
			case '\'', '"':
				for i < len(line) && line[i] != c {
					if line[i] == '\\' && c == '"' {
						return nil, nil, false
					}
					word = append(word, line[i])
					i++
				}
				if i == len(line) {
					return nil, nil, false
				}
				i++
			case '\\':
				// The UCI exporter writes a literal apostrophe as '\''.
				if i == len(line) || line[i] != '\'' {
					return nil, nil, false
				}
				word = append(word, line[i])
				i++
			case '#', '\v', '\f':
				return nil, nil, false
			default:
				word = append(word, c)
			}
		}
		words = append(words, string(word))
		clear(word)
	}
	return words, nil, true
}
