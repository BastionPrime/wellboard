package convert

import "testing"

func TestStrictHy2(t *testing.T) {
	link := "hy2://p%40ss@[2001:db8::1]:443?sni=h.example&obfs=salamander&obfs-password=x#unit"
	p, e := StrictLinks([]byte(link))
	if e != nil || p[0]["password"] != "p@ss" || p[0]["server"] != "2001:db8::1" || p[0]["obfs"] != "salamander" {
		t.Fatal(e)
	}
	if _, e = StrictLinks([]byte(link + "\nbroken")); e == nil {
		t.Fatal("partial list")
	}
}
