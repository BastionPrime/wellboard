package config

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestManagedXHTTPFields(t *testing.T) {
	const input = `{"type":"vless","network":"xhttp","port":443,"tls":true,"xhttp-opts":{"x-padding-bytes":128,"path":"/","session-length":"16-24","uplink-chunk-size":1000,"headers":{"x-padding-bytes":"keep"},"reuse-settings":{"max-connections":0,"h-keep-alive-period":12},"download-settings":{"port":444,"reuse-settings":{"c-max-reuse-times":321}}}}`
	const want = `{"type":"vless","network":"xhttp","port":443,"tls":true,"xhttp-opts":{"x-padding-bytes":"128","path":"/","session-length":"16-24","uplink-chunk-size":"1000","headers":{"x-padding-bytes":"keep"},"reuse-settings":{"max-connections":"0","h-keep-alive-period":12},"download-settings":{"port":444,"reuse-settings":{"c-max-reuse-times":"321"}}}}`
	var p, expected map[string]any
	if json.Unmarshal([]byte(input), &p) != nil || json.Unmarshal([]byte(want), &expected) != nil {
		t.Fatal("bad fixture")
	}
	if !managedXHTTP(p) || !reflect.DeepEqual(p, expected) || !managedXHTTP(p) || !reflect.DeepEqual(p, expected) {
		t.Fatal("unexpected field conversion")
	}
	for _, tc := range [][2]string{{"vless", "grpc"}, {"vmess", "xhttp"}} {
		opts := map[string]any{"sc-min-posts-interval-ms": float64(30)}
		if !managedXHTTP(map[string]any{"type": tc[0], "network": tc[1], "xhttp-opts": opts}) || opts["sc-min-posts-interval-ms"] != float64(30) {
			t.Fatal("modified a different transport")
		}
	}
}
