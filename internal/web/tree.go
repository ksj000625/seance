package web

import (
	"sort"
	"strings"
)

// treeNode is one entry of the cwd tree in the list view.
type treeNode struct {
	Label   string // path segments joined with "/"; several when single-child chains are merged
	CWD     string // the full cwd, set only when IsCWD
	IsCWD   bool   // some session started exactly here
	Open    bool   // the selected cwd is this node or below it
	Current bool   // this node is the selected cwd
	Deleted bool   // links keep the deleted=1 filter
	Count   int    // sessions in this node's subtree
	// Children is sorted by Label.
	Children []*treeNode
	kids     map[string]*treeNode
}

// buildTree turns cwd → session count into a path tree. A node that is not a cwd and has one
// child is merged into it, so the labels of a root-to-node path joined by "/" give back the cwd.
// The empty cwd is left out; the list shows it separately.
func buildTree(counts map[string]int, selected string, deleted bool) []*treeNode {
	root := &treeNode{}
	for cwd, n := range counts {
		if cwd == "" {
			continue
		}
		// "/a/b" → ["/a", "b"]: strings.Join(segs, "/") == cwd, so distinct cwds get distinct nodes.
		segs := strings.Split(strings.TrimPrefix(cwd, "/"), "/")
		if strings.HasPrefix(cwd, "/") {
			segs[0] = "/" + segs[0]
		}
		cur := root
		for _, s := range segs {
			next := cur.kids[s]
			if next == nil {
				next = &treeNode{Label: s, Deleted: deleted}
				if cur.kids == nil {
					cur.kids = map[string]*treeNode{}
				}
				cur.kids[s] = next
			}
			cur = next
		}
		cur.IsCWD, cur.CWD, cur.Count = true, cwd, n
	}
	return finish(root, selected, false).Children
}

// finish converts kids to sorted Children, sums counts, sets Open, and, when merge is set
// (everywhere but the unlabeled root), merges a single-child chain into one node.
func finish(n *treeNode, selected string, merge bool) *treeNode {
	n.Current = n.IsCWD && n.CWD == selected
	n.Open = n.Current
	for _, k := range n.kids {
		c := finish(k, selected, true)
		n.Children = append(n.Children, c)
		n.Count += c.Count
		n.Open = n.Open || c.Open
	}
	n.kids = nil
	sort.Slice(n.Children, func(i, j int) bool { return n.Children[i].Label < n.Children[j].Label })
	if merge && !n.IsCWD && len(n.Children) == 1 {
		c := n.Children[0]
		c.Label = n.Label + "/" + c.Label
		return c
	}
	return n
}
