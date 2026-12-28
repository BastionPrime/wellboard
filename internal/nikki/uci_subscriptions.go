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

	"golang.org/x/sys/unix"
)

const uciLimit = 4 << 20

var errUCI = errors.New("Nikki subscription settings unavailable")

type SubscriptionEntry struct {
	URL      string `json:"-"`
	Name     string
	Prefer   string   `json:"-"`
	Sections []string `json:"-"`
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
	return readSubscriptionCommand(cmd, nil)
}

// A bare package name also loads pending changes from /tmp/.uci.
const offlineSubscriptionCursor = `
let cursor = require("uci").cursor("/proc/self/fd");
if (!cursor.load("/proc/self/fd/3")) exit(1);`

const offlineSubscriptions = offlineSubscriptionCursor + `
let values = {};
let count = 0;
let ok = cursor.foreach("3", "subscription", function(row) {
 values[sprintf("section%d", count++)] = { ".type": "subscription", ".index": row[".index"], section: row[".name"], name: row.name, url: row.url, prefer: row.prefer ?? "remote" };
});
if (!ok || !count) exit(1);
print(sprintf("%J", { values: values }));`

func OfflineSubscriptionEntries(ctx context.Context, dir string) ([]SubscriptionEntry, int, error) {
	entries, count, _, err := offlineSubscriptionEntries(ctx, dir, false)
	return entries, count, err
}

func offlineSubscriptionEntries(ctx context.Context, dir string, manual bool) ([]SubscriptionEntry, int, bool, error) {
	if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) || dir == "/etc/config" {
		return nil, 0, false, errUCI
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, filepath.Join(dir, "nikki"), &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, 0, false, errUCI
	}
	file := os.NewFile(uintptr(fd), "nikki")
	defer file.Close()
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG || before.Mode&0022 != 0 || before.Nlink != 1 || before.Uid != uint32(os.Geteuid()) || before.Size < 1 || before.Size > uciLimit {
		return nil, 0, false, errUCI
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	script := offlineSubscriptions
	if manual {
		script = manualOfflineSubscriptions
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/ucode", "-e", script)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = []*os.File{file}
	data, err := subscriptionCommandData(cmd)
	defer clear(data)
	if err != nil {
		return nil, 0, false, errUCI
	}
	var omitted bool
	if manual {
		var reply struct {
			Omitted *bool `json:"omitted"`
		}
		if json.Unmarshal(data, &reply) != nil || reply.Omitted == nil {
			return nil, 0, false, errUCI
		}
		omitted = *reply.Omitted
	}
	var count int
	entries, err := parseSubscriptionEntries(data, &count)
	if err != nil || len(entries) == 0 || (omitted && !verifyFactorySourceText(file, before.Size, entries)) ||
		unix.Fstat(fd, &after) != nil || before.Ctim != after.Ctim {
		return nil, 0, false, errUCI
	}
	return entries, count, omitted, nil
}

func readSubscriptionCommand(cmd *exec.Cmd, count *int) ([]SubscriptionEntry, error) {
	data, err := subscriptionCommandData(cmd)
	defer clear(data)
	if err != nil {
		return nil, err
	}
	return parseSubscriptionEntries(data, count)
}

func subscriptionCommandData(cmd *exec.Cmd) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errUCI
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, uciLimit+1))
	pipe.Close()
	if cmd.Wait() != nil || readErr != nil || len(data) > uciLimit {
		clear(data)
		return nil, errUCI
	}
	return data, nil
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
	return parseSubscriptionEntries(data, nil)
}

func parseSubscriptionEntries(data []byte, count *int) ([]SubscriptionEntry, error) {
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
		Type    string          `json:".type"`
		Index   *int            `json:".index"`
		URL     json.RawMessage `json:"url"`
		Name    json.RawMessage `json:"name"`
		Prefer  json.RawMessage `json:"prefer"`
		Section string          `json:"section"`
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
		collectLabelParts(raw, u, private, words)
		if json.Unmarshal(row.Name, &label) != nil {
			label = ""
		}
		var prefer string
		if count != nil {
			prefer = "remote"
			if row.Prefer != nil && (json.Unmarshal(row.Prefer, &prefer) != nil || (prefer != "local" && prefer != "remote")) {
				return nil, errUCI
			}
		}
		entry := SubscriptionEntry{URL: raw, Name: label, Prefer: prefer}
		if count != nil {
			if row.Section == "" {
				return nil, errUCI
			}
			entry.Sections = []string{row.Section}
		}
		entries = append(entries, entry)
	}
	out := entries[:0]
	for _, entry := range entries {
		if !publicSubscriptionLabel(entry, private, words) {
			entry.Name = ""
		}
		if i, ok := positions[entry.URL]; ok {
			if out[i].Prefer != entry.Prefer {
				return nil, errUCI
			}
			out[i].Sections = append(out[i].Sections, entry.Sections...)
			if out[i].Name == "" {
				out[i].Name = entry.Name
			}
			continue
		}
		positions[entry.URL] = len(out)
		out = append(out, entry)
	}
	if count != nil && skipped == nil {
		*count = len(sections)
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

func collectLabelParts(raw string, u *url.URL, private map[string]bool, words map[string]string) {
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
}

// Validate imported names and stable IDs against all feeds, including legacy ones.
func SafeSubscriptionLabels(labels []SubscriptionEntry) bool {
	private := make(map[string]bool)
	words := make(map[string]string)
	seen := make(map[string]bool)
	for _, entry := range labels {
		if seen[entry.URL] {
			continue
		}
		seen[entry.URL] = true
		u, err := url.Parse(entry.URL)
		if err != nil || u.Hostname() == "" {
			return false
		}
		if _, err := url.ParseQuery(u.RawQuery); err != nil {
			return false
		}
		collectLabelParts(entry.URL, u, private, words)
	}
	for _, entry := range labels {
		if !publicSubscriptionLabel(entry, private, words) {
			return false
		}
	}
	return true
}

// Rule operands may contain CIDR separators and IPv6 colons, unlike labels.
func PublicRuleFilter(urls []string) (func(string) bool, error) {
	private := make(map[string]bool)
	words := make(map[string]string)
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return nil, errUCI
		}
		if _, err := url.ParseQuery(u.RawQuery); err != nil {
			return nil, errUCI
		}
		collectLabelParts(raw, u, private, words)
	}
	for word := range words {
		private[word] = true
	}
	sizes := make(map[int]bool)
	for part := range private {
		if len(part) >= 4 && len(part) <= 253 {
			sizes[len(part)] = true
		}
	}
	return func(value string) bool {
		if len(value) > 253 || strings.Contains(value, "://") {
			return false
		}
		lower := strings.ToLower(value)
		for size := range sizes {
			for i := 0; i+size <= len(lower); i++ {
				if private[lower[i:i+size]] {
					return false
				}
			}
		}
		return true
	}, nil
}
