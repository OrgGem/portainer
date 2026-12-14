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
}

func TestBackendStats(t *testing.T) {
	stats := readStats(strings.NewReader("# pxname,svname,status,scur,stot,hrsp_5xx\ningress,FRONTEND,OPEN,0,0,0\nbe_a,node1,UP,3,4,0\nbe_a,node2,DOWN,0,0,0\nbe_a,BACKEND,UP,3,4,1\n"))
	b := stats["be_a"]
	if b.Healthy != 1 || b.Sessions != 3 || b.Total != 4 || b.Errors != 1 {
		t.Fatal(b)
	}
}
