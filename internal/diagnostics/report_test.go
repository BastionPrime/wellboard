package diagnostics

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/netip"
	"testing"
	"time"
)

func TestEvidence(t *testing.T) {
	f := Flow{netip.MustParseAddrPort("192.0.2.1:99"), netip.MustParseAddrPort("192.0.2.2:53"), "udp", 1}
	d := Decision{Flow: f, At: time.Now(), RuleID: "actual"}
	o := Observation{Flow: f, At: d.At}
	if Correlate(d, []Observation{o}).System == nil || Correlate(d, []Observation{o, o}).System != nil {
		t.Fatal("ambiguous evidence")
	}
	var b bytes.Buffer
	if e := Archive(&b, Report{Events: make([]Event, 200)}); e != nil {
		t.Fatal(e)
	}
	z, e := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if e != nil {
		t.Fatal(e)
	}
	r, e := z.File[0].Open()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	var v Report
	if json.NewDecoder(r).Decode(&v) != nil || len(v.Events) != 100 {
		t.Fatal("archive")
	}
}
