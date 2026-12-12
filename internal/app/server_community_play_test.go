package app

import "testing"

func TestCommunityPlayRequiresHTTPSOrigin(t *testing.T) {
	a := &App{}
	if _, err := a.GetCommunityServerStatus("http://localhost"); err == nil {
		t.Fatal("accepted non-HTTPS server")
	}
	if _, err := a.GetCommunityMapProgress("example.org/api"); err == nil {
		t.Fatal("accepted path")
	}
}
