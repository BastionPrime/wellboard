package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateOffline(t *testing.T) {
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	if Run([]string{"validate"}, bytes.NewReader(b), &out, "") != 0 {
		t.Fatal(out.String())
	}
	if Run([]string{"validate"}, bytes.NewReader(append([]byte(`{"revision":1,`), b[1:]...)), &out, "") == 0 {
		t.Fatal("duplicate accepted")
	}
}

func TestExportRejectsLegacyDirectTarget(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]json.RawMessage
	if json.Unmarshal(raw, &p) != nil {
		t.Fatal("fixture")
	}
	p["default_action"] = json.RawMessage(`{"kind":"DIRECT","target_id":"edge"}`)
	bad, _ := json.Marshal(p)
	for i, body := range [][]byte{raw, bad} {
		sock := filepath.Join(t.TempDir(), "manager.sock")
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			defer conn.Close()
			var q Call
			if json.NewDecoder(conn).Decode(&q) == nil {
				json.NewEncoder(conn).Encode(map[string]json.RawMessage{"data": body})
			}
		}()
		var out bytes.Buffer
		code := Run([]string{"export"}, bytes.NewBufferString("{}"), &out, sock)
		l.Close()
		if code != i || (i == 1 && bytes.Contains(out.Bytes(), []byte("target_id"))) {
			t.Fatal("unexpected export result", i, code)
		}
	}
}

func TestAsyncExport(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if err != nil {
		t.Fatal(err)
	}
	const running = `{"data":{"id":"job","method":"backup.export","state":"running"}}`
	const prefix = `{"data":{"id":"job","method":"backup.export","state":"done","result":`
	for i, tc := range []struct {
		method, body string
		valid        bool
	}{
		{"backup.export", running, true}, {"tasks.get", running, true},
		{"tasks.get", prefix + string(raw) + `}}`, true},
		{"tasks.get", prefix + `{"url":"private"}}}`, false},
		{"backup.export", `{"data":{"id":"job","method":"config.apply","state":"running"}}`, false},
		{"tasks.get", `{"data":{"id":"job","method":"config.apply","state":"done","result":{"revision":2}}}`, true},
		{"tasks.get", `{"data":{"id":"job","method":"backup.export","state":"failed","error":{"code":"busy"}}}`, true},
		{"backup.export", `{"data":{"id":"job","method":"backup.export","state":"running","result":{"private":true}}}`, false},
	} {
		if validExportReply(tc.method, []byte(tc.body)) != tc.valid {
			t.Errorf("case %d", i)
		}
	}
}
