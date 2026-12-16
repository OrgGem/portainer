package main

import (
	"strings"
	"testing"
)

func TestCanonical(t *testing.T) {
	before := "defaults\n  mode http\n  timeout server 30s\nfrontend test\n  use_backend a if foo\n  use_backend b if bar\n"
	after := "# _version=2\ndefaults unnamed_defaults_1\n  timeout server 30s\n  mode http\nfrontend test\n  use_backend a if foo\n  use_backend b if bar\n"
	if canonical(before) != canonical(after) {
		t.Fatal("unexpected formatting drift")
	}
	changed := strings.Replace(after, "use_backend a if foo\n  use_backend b if bar", "use_backend b if bar\n  use_backend a if foo", 1)
	if canonical(before) == canonical(changed) {
		t.Fatal("changed route priority was missed")
	}
	tcpBefore := "frontend sni\n  mode tcp\n  tcp-request content accept if { req.ssl_hello_type 1 }\n  tcp-request content reject if { req.len gt 0 }\n"
	tcpChanged := "frontend sni\n  mode tcp\n  tcp-request content reject if { req.len gt 0 }\n  tcp-request content accept if { req.ssl_hello_type 1 }\n"
	if canonical(tcpBefore) == canonical(tcpChanged) {
		t.Fatal("reordered tcp-request rules were missed")
	}
}

func TestBackendStats(t *testing.T) {
	stats := readStats(strings.NewReader("# pxname,svname,status,scur,stot,hrsp_5xx,econ,eresp\ningress,FRONTEND,OPEN,0,0,0,0,0\nbe_a,node1,UP,3,4,0,0,0\nbe_a,node2,UP 1/2,0,0,0,0,0\nbe_a,node3,DOWN,0,0,0,0,0\nbe_a,BACKEND,UP,3,4,1,0,0\nbe_px_tcp,node1,UP,2,9,0,0,0\nbe_px_tcp,BACKEND,UP,2,9,0,2,1\n"))
	b := stats["be_a"]
	if b.Healthy != 2 || b.Sessions != 3 || b.Total != 4 || b.Errors != 1 {
		t.Fatal(b)
	}
	tcp := stats["be_px_tcp"]
	if tcp.Healthy != 1 || tcp.Sessions != 2 || tcp.Total != 9 || tcp.Errors != 3 {
		t.Fatal(tcp)
	}
}
