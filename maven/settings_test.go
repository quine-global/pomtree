package maven

import "testing"

func TestMirrorOf(t *testing.T) {
	ms := []Mirror{{ID: "a", MirrorOf: "*,!internal"}, {ID: "b", MirrorOf: "internal"}}
	if m := MirrorFor(Repo{ID: "central", URL: "https://x"}, ms); m == nil || m.ID != "a" {
		t.Errorf("central: %v", m)
	}
	if m := MirrorFor(Repo{ID: "internal", URL: "https://y"}, ms); m == nil || m.ID != "b" {
		t.Errorf("internal: %v", m)
	}
	if m := MirrorFor(Repo{ID: "local", URL: "file:///r"}, []Mirror{{ID: "e", MirrorOf: "external:*"}}); m != nil {
		t.Errorf("file repo mirrored by external:*")
	}
}
