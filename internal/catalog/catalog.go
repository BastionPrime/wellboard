// Package catalog exposes service definitions and editable list expressions.
package catalog

import (
	"fmt"
	r "github.com/wellboard/wellboard/internal/routing"
	"slices"
	"strings"
)

type Service struct {
	ID, Category, Source, Updated string
	SharedCDN                     bool
	Match                         r.Expr
}

func Builtins() []Service {
	var out []Service
	add := func(id, category string, cdn bool, domains ...string) {
		var e []r.Expr
		for _, d := range domains {
			e = append(e, r.Is("suffix", d))
		}
		out = append(out, Service{id, category, "wellboard-builtin", "2026-12-14", cdn, r.Or(e...)})
	}
	add("youtube", "video", true, "youtube.com", "youtu.be", "googlevideo.com", "ytimg.com", "youtube-nocookie.com")
	add("netflix", "streaming", true, "netflix.com", "nflxvideo.net", "nflximg.net", "nflxso.net", "nflxext.com")
	add("ads", "ads-trackers", false, "doubleclick.net", "google-analytics.com")
	add("openai", "ai", true, "chatgpt.com", "openai.com")
	add("telegram", "messengers", false, "telegram.org", "t.me")
	add("reddit", "social", false, "reddit.com", "redd.it")
	add("steam", "games", true, "steampowered.com", "steamcommunity.com")
	add("dropbox", "cloud", true, "dropbox.com", "dropboxusercontent.com")
	return out
}
func Services() map[string]r.Expr {
	out := map[string]r.Expr{}
	for _, s := range Builtins() {
		out[s.ID] = s.Match
	}
	return out
}

type List []r.Expr

func Parse(text string) (List, error) {
	var out List
	seen := map[string]bool{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		op, v, ok := strings.Cut(strings.ToLower(line), ",")
		if !ok {
			op = "domain"
			v = line
			if r.ValidateEntry("ip", v) == nil {
				op = "ip"
			} else if strings.ContainsAny(v, "/:") {
				return nil, fmt.Errorf("invalid IP on line %d", i+1)
			}
		}
		if op != "ip" && op != "cidr_no_resolve" {
			v = strings.TrimSuffix(strings.ToLower(v), ".")
		}
		if err := r.ValidateEntry(op, v); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		key := op + "," + v
		if !seen[key] {
			seen[key] = true
			out = append(out, r.Is(op, v))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty list")
	}
	return out, nil
}
func (l List) Export() string {
	var b strings.Builder
	for _, x := range l {
		fmt.Fprintln(&b, x.Op+","+x.Value)
	}
	return b.String()
}
func (l List) Search(s string) List {
	var out List
	for _, x := range l {
		if strings.Contains(x.Value, strings.ToLower(s)) {
			out = append(out, x)
		}
	}
	return out
}
func (l List) Expression() r.Expr { return r.Or(slices.Clone(l)...) }
func Usage(id string, p r.Profile, s r.Sources) []string {
	var uses []string
	for _, rule := range p.Rules {
		seen := map[string]bool{}
		var visit func(r.Expr) bool
		visit = func(e r.Expr) bool {
			if e.Op == "list" && e.Value == id {
				return true
			}
			if e.Op == "service" || e.Op == "list" {
				key := e.Op + ":" + e.Value
				if seen[key] {
					return false
				}
				seen[key] = true
				if e.Op == "service" {
					return visit(s.Services[e.Value])
				}
				return visit(s.Lists[e.Value])
			}
			for _, x := range e.Children {
				if visit(x) {
					return true
				}
			}
			return false
		}
		if visit(rule.When) {
			uses = append(uses, rule.ID)
		}
	}
	slices.Sort(uses)
	return uses
}
func Delete(id string, p r.Profile, s r.Sources) error {
	if refs := Usage(id, p, s); len(refs) > 0 {
		return fmt.Errorf("list in use: %v", refs)
	}
	delete(s.Lists, id)
	return nil
}
