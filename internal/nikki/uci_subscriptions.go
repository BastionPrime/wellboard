package nikki

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const uciLimit = 4 << 20

var errUCI = errors.New("Nikki subscription settings unavailable")

type SubscriptionEntry struct {
	URL  string `json:"-"`
	Name string
}

// Read via the native UCI parser; never pass subscription values in argv or logs.
func UCISubscriptionEntries(ctx context.Context) ([]SubscriptionEntry, error) {
	const path = "/etc/config/nikki"
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > uciLimit {
		return nil, errUCI
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return nil, errUCI
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ubus", "-t", "1", "call", "uci", "get", `{"config":"nikki","type":"subscription"}`)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errUCI
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, uciLimit+1))
	pipe.Close()
	if cmd.Wait() != nil || readErr != nil || len(data) > uciLimit {
		return nil, errUCI
	}
	return subscriptionEntries(data)
}

func UCISubscriptions(ctx context.Context) ([]string, error) {
	entries, err := UCISubscriptionEntries(ctx)
	return entryURLs(entries), err
}

func entryURLs(entries []SubscriptionEntry) []string {
	urls := make([]string, 0, len(entries))
	for _, entry := range entries {
		urls = append(urls, entry.URL)
	}
	return urls
}

func subscriptionValues(data []byte) ([]string, error) {
	entries, err := subscriptionEntries(data)
	return entryURLs(entries), err
}

func subscriptionEntries(data []byte) ([]SubscriptionEntry, error) {
	var reply struct {
		Values json.RawMessage `json:"values"`
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &reply) != nil {
		return nil, errUCI
	}
	dec := json.NewDecoder(bytes.NewReader(reply.Values))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errUCI
	}
	type section struct {
		Type  string          `json:".type"`
		Index *int            `json:".index"`
		URL   json.RawMessage `json:"url"`
		Name  json.RawMessage `json:"name"`
	}
	var sections []section
	seen := make(map[string]bool)
	indexed := 0
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return nil, errUCI
		}
		seen[name] = true
		var row section
		if dec.Decode(&row) != nil {
			return nil, errUCI
		}
		if row.Type != "subscription" {
			continue
		}
		if row.Index != nil {
			if *row.Index < 0 {
				return nil, errUCI
			}
			indexed++
		}
		sections = append(sections, row)
	}
	// Some rpcd versions omit .index. Preserve UCI's wire order in that case.
	if indexed == len(sections) {
		slices.SortStableFunc(sections, func(a, b section) int { return *a.Index - *b.Index })
	}
	var entries []SubscriptionEntry
	private := make(map[string]bool)
	words := make(map[string]string)
	positions := make(map[string]int)
	var skipped error
	for _, row := range sections {
		var raw, label string
		if json.Unmarshal(row.URL, &raw) != nil || len(raw) > 8192 || strings.ContainsAny(raw, " \t\r\n") {
			skipped = errUCI
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			skipped = errUCI
			continue
		}
		private[strings.ToLower(u.Hostname())] = true
		for _, part := range strings.Split(u.Path, "/") {
			if len(part) < 4 {
				continue
			}
			if strings.TrimSuffix(u.EscapedPath(), "/mihomo") == "/"+part && len(part) <= 7 && strings.Trim(part, "abcdefghijklmnopqrstuvwxyz") == "" {
				if owner, ok := words[part]; ok && owner != raw {
					private[part] = true
				}
				words[part] = raw
			} else {
				private[strings.ToLower(part)] = true
			}
		}
		for _, values := range u.Query() {
			for _, v := range values {
				if len(v) >= 4 {
					private[strings.ToLower(v)] = true
				}
			}
		}
		if json.Unmarshal(row.Name, &label) != nil {
			label = ""
		}
		entries = append(entries, SubscriptionEntry{URL: raw, Name: label})
	}
	out := entries[:0]
	for _, entry := range entries {
		if !publicSubscriptionLabel(entry, private, words) {
			entry.Name = ""
		}
		if i, ok := positions[entry.URL]; ok {
			if out[i].Name == "" {
				out[i].Name = entry.Name
			}
			continue
		}
		positions[entry.URL] = len(out)
		out = append(out, entry)
	}
	return out, skipped
}

func publicSubscriptionLabel(entry SubscriptionEntry, private map[string]bool, words map[string]string) bool {
	label := entry.Name
	if strings.TrimSpace(label) == "" || len(label) > 128 || strings.ContainsAny(label, "/:?&=@\\#<>") {
		return false
	}
	if strings.IndexFunc(label, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 {
		return false
	}
	lower := strings.ToLower(label)
	for i := range lower {
		for j := i + 4; j <= len(lower); j++ {
			part := lower[i:j]
			if private[part] {
				return false
			}
			if owner, ok := words[part]; ok {
				if owner != entry.URL || i != 0 || j == len(lower) || lower[j] != ' ' || strings.TrimSpace(lower[j:]) == "" {
					return false
				}
			}
		}
	}
	return true
}
