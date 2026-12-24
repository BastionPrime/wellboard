package profilecmd

import (
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualKeepSelectedExit(t *testing.T) {
	h, _ := fixture(t)
	p := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}}
	for _, name := range []string{"north", "south"} {
		p.Subscriptions = append(p.Subscriptions, model.Subscription{ID: name, Name: name, URLRef: "url-" + name, Enabled: true})
		p.Servers = append(p.Servers, model.ProfileServer{ID: "proxy-" + name, Name: name, Type: "ss", SubscriptionID: name, SecretRef: "ref-" + name})
	}
	for i, port := range []string{"19091", "19094", "443"} {
		a := model.RouteAction{Kind: "DIRECT"}
		if i == 0 {
			a = model.RouteAction{Kind: "SERVER", TargetID: "proxy-south"}
		}
		p.Rules = append(p.Rules, model.Rule{ID: "r-" + port, Name: "port-" + port, Enabled: true, Priority: i + 1, Condition: &model.Condition{Op: "port", Value: port}, Action: a, Failure: model.FailurePolicy{Kind: "BLOCK"}})
	}
	acceptanceSources(t, h, encode(t, p))
	var capture trialCapture
	_, err := h.profileFiles(setupPreview{LAN: "wb-lan", WAN: "wan", Port: 7893, IPv6: true, tables: [2]int{11, 12}}, p, &capture)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("subscriptions=%d servers=%d selected=%d south=%t north=%t", len(p.Subscriptions), len(p.Servers), len(capture.pins), capture.pins["proxy-south"] != "", capture.pins["proxy-north"] != "")
	if len(capture.pins) != 1 || len(capture.pins["proxy-south"]) != 64 {
		t.Fatal("wrong active pin set")
	}
	p.Rules[0].Action.TargetID = "proxy-north"
	_, err = h.profileFiles(setupPreview{LAN: "wb-lan", WAN: "wan", Port: 7893, IPv6: true, tables: [2]int{11, 12}}, p, &capture)
	if err != nil || len(capture.pins) != 1 || len(capture.pins["proxy-north"]) != 64 {
		t.Fatal("second source unavailable", err)
	}
}
