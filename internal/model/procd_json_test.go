package model

import "testing"

func TestProcdJSONScope(t *testing.T) {
	var dst any
	data := []byte(`{"nikki":{"instances":{"nikki":{"env":{"GOMAXPROCS":"2"}}}}}`)
	if !ProcdJSON(data, &dst) || StrictJSON(data, &dst) {
		t.Fatal("wrong case handling")
	}
	for _, s := range []string{`{"env":{"UPPER":"x"}}`, `{"nikki":{"other":{"nikki":{"env":{"UPPER":"x"}}}}}`, `{"nikki":{"instances":{"nikki":{"limits":{"UPPER":"x"}}}}}`, `{"nikki":{"instances":{"nikki":{"env":{"A":"x","A":"y"}}}}}`, `{"nikki":{"instances":{"nikki":{"env":{"A":{"UPPER":1}}}}}}`} {
		if ProcdJSON([]byte(s), &dst) {
			t.Fatal("out of scope", s)
		}
	}
}
