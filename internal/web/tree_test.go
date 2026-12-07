package web

import "testing"

func labels(ns []*treeNode) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Label)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBuildTree_CompressesAndSums(t *testing.T) {
	got := buildTree(map[string]int{"/Users/me/app": 2, "/Users/me/infra": 3, "": 4}, "", false)
	if len(got) != 1 {
		t.Fatalf("roots = %v", labels(got))
	}
	r := got[0]
	if r.Label != "/Users/me" || r.Count != 5 || r.IsCWD {
		t.Errorf("root = %+v", *r)
	}
	if !eq(labels(r.Children), []string{"app", "infra"}) {
		t.Fatalf("children = %v", labels(r.Children))
	}
	if a := r.Children[0]; !a.IsCWD || a.CWD != "/Users/me/app" || a.Count != 2 {
		t.Errorf("app = %+v", *a)
	}
}

func TestBuildTree_NestedCWD(t *testing.T) {
	got := buildTree(map[string]int{"/a": 1, "/a/b/c": 2, "/a/d": 4}, "", false)
	if len(got) != 1 {
		t.Fatalf("roots = %v", labels(got))
	}
	r := got[0]
	if r.Label != "/a" || !r.IsCWD || r.CWD != "/a" || r.Count != 7 {
		t.Errorf("root = %+v", *r)
	}
	if !eq(labels(r.Children), []string{"b/c", "d"}) {
		t.Errorf("children = %v", labels(r.Children))
	}
	if c := r.Children[0]; !c.IsCWD || c.CWD != "/a/b/c" || c.Count != 2 {
		t.Errorf("b/c = %+v", *c)
	}
}

func TestBuildTree_OpenAlongSelection(t *testing.T) {
	got := buildTree(map[string]int{"/a/x/1": 1, "/a/x/2": 1, "/a/y": 1, "/b/1": 1, "/b/2": 1}, "/a/x/2", false)
	if !eq(labels(got), []string{"/a", "/b"}) {
		t.Fatalf("roots = %v", labels(got))
	}
	a, b := got[0], got[1]
	if !a.Open || b.Open {
		t.Errorf("open: /a %v, /b %v", a.Open, b.Open)
	}
	if x, y := a.Children[0], a.Children[1]; !x.Open || y.Open || x.Children[0].Open {
		t.Errorf("open: x %v, y %v, x/1 %v", x.Open, y.Open, x.Children[0].Open)
	}
	if none := buildTree(map[string]int{"/a/1": 1, "/a/2": 1}, "", false); none[0].Open {
		t.Error("open without selection")
	}
}

// Every cwd string, however odd, appears exactly once as a cwd node and no count is lost.
func TestBuildTree_OddCWDs(t *testing.T) {
	in := map[string]int{"rel/x": 1, "rel": 1, "/a/": 1, "/a": 1, "/": 1, "//x": 1, "a//b": 1, "/x/./../y": 1, "~": 1}
	got := buildTree(in, "/a/", true)
	seen, total := map[string]int{}, 0
	var walk func([]*treeNode)
	walk = func(ns []*treeNode) {
		for _, n := range ns {
			if !n.Deleted {
				t.Errorf("%q: Deleted not set", n.Label)
			}
			if n.IsCWD {
				seen[n.CWD]++
			}
			walk(n.Children)
		}
	}
	walk(got)
	for _, n := range got {
		total += n.Count
	}
	if total != len(in) {
		t.Errorf("total = %d, want %d", total, len(in))
	}
	for cwd := range in {
		if seen[cwd] != 1 {
			t.Errorf("%q seen %d times", cwd, seen[cwd])
		}
	}
}
