package main

// What pomtree prints: the parent chain, the dependency tree and list, and
// the answers to why.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/quine-global/pomtree/maven"
)

func notes(n *maven.DepNode) string {
	var ns []string
	if n.ManagedFrom != "" {
		ns = append(ns, "version managed from "+n.ManagedFrom)
	}
	if n.ScopeFrom != "" {
		ns = append(ns, "scope "+n.ScopeFrom)
	}
	if n.RelocatedFrom != "" {
		ns = append(ns, "relocated from "+n.RelocatedFrom)
	}
	if n.Optional {
		ns = append(ns, "optional")
	}
	if len(ns) == 0 {
		return ""
	}
	return " (" + strings.Join(ns, "; ") + ")"
}

func printDepTree(w io.Writer, res *maven.Resolution, scope string, verbose bool) {
	r := res.Root
	fmt.Fprintf(w, "%s:%s:%s:%s\n", r.Coord.GroupID, r.Coord.ArtifactID, r.Type, r.Coord.Version)
	var walk func(n *maven.DepNode, prefix string)
	walk = func(n *maven.DepNode, prefix string) {
		var kids []*maven.DepNode
		for _, c := range n.Children {
			if !maven.OnClasspath(scope, c.Scope) || (c.Omitted != "" && !verbose) {
				continue
			}
			kids = append(kids, c)
		}
		for i, c := range kids {
			branch, next := "├─ ", "│  "
			if i == len(kids)-1 {
				branch, next = "└─ ", "   "
			}
			if c.Omitted != "" {
				fmt.Fprintf(w, "%s%s(%s - omitted: %s)\n", prefix, branch, c.ID(), c.Omitted)
				continue
			}
			fmt.Fprintf(w, "%s%s%s%s\n", prefix, branch, c.ID(), notes(c))
			walk(c, prefix+next)
		}
	}
	walk(res.Root, "")
}

func printFlat(w io.Writer, res *maven.Resolution, scope string) {
	var ids []string
	for _, n := range res.Order {
		if maven.OnClasspath(scope, n.Scope) {
			ids = append(ids, n.ID())
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintln(w, id)
	}
}

func depPath(n *maven.DepNode) string {
	var parts []string
	for p := n; p != nil && p.Parent != nil; p = p.Parent {
		parts = append([]string{p.Coord.GroupID + ":" + p.Coord.ArtifactID + ":" + p.Coord.Version}, parts...)
	}
	return strings.Join(parts, " → ")
}

func printWhyDep(w io.Writer, r *maven.Resolver, ch maven.Chain, m *maven.Model, g, a string) int {
	res := r.Resolve(m)
	var occ []*maven.DepNode
	for _, n := range res.All {
		if n.Coord.GroupID == g && n.Coord.ArtifactID == a {
			occ = append(occ, n)
		}
	}
	if len(occ) == 0 {
		fmt.Fprintf(w, "%s:%s isn't among %s's dependencies (any scope).\n\n", g, a, m.Coord)
		// Perhaps a plugin, or only managed: the POMs' declarations.
		return printWhyArtifact(w, r, ch, g, a)
	}
	for _, win := range occ {
		if win.Omitted != "" {
			continue
		}
		fmt.Fprintf(w, "%s:%s → %s, scope %s\n", g, a, win.Coord.Version, win.Scope)
		switch {
		case win.Depth == 1:
			if win.Requested == "" {
				fmt.Fprintln(w, "  version: none declared or managed (Maven stops here: \"version is missing\")")
			} else if from, ok := m.DepVersionFrom[win.Key()]; ok {
				fmt.Fprintf(w, "  version: %s\n", from)
			}
		case win.ManagedFrom != "":
			fmt.Fprintf(w, "  version: the project's %s (asked for %s)\n", m.MgmtFrom[win.Key()], win.ManagedFrom)
		default:
			fmt.Fprintf(w, "  version: the nearest one (depth %d) wins; it asks for %s\n", win.Depth, win.Requested)
		}
		if win.RelocatedFrom != "" {
			fmt.Fprintf(w, "  relocated from %s\n", win.RelocatedFrom)
		}
		if win.Depth == 1 {
			fmt.Fprintf(w, "  scope: declared directly, %s\n", win.Scope)
		} else if win.ScopeFrom != "" {
			fmt.Fprintf(w, "  scope: %s\n", win.ScopeFrom)
		}
		fmt.Fprintln(w, "  reached by:")
		for _, o := range occ {
			if o.Key() != win.Key() {
				continue
			}
			mark := "used"
			if o.Omitted != "" {
				mark = "not used: " + o.Omitted
				if o.Omitted != "duplicate" {
					mark += " (nearer, or declared first)"
				}
			}
			asked := o.Requested
			if asked == "" {
				asked = "(managed)"
			}
			fmt.Fprintf(w, "    %s  [asks %s, %s]\n", depPath(o), asked, mark)
		}
	}
	return 0
}

func printWhyModelProperty(w io.Writer, m *maven.Model, k string) int {
	if v, ok := m.Env.Props[k]; ok {
		fmt.Fprintf(w, "${%s} = %s, from -D or .mvn/maven.config (which beat the POMs)\n", k, v)
		return 0
	}
	v, ok := m.Lookup(k)
	if !ok {
		fmt.Fprintf(w, "${%s} isn't set by these POMs, their active profiles, -D or .mvn/maven.config\n", k)
		return 1
	}
	if from, ok := m.PropFrom[k]; ok {
		fmt.Fprintf(w, "${%s} = %s\n  from %s (%s)\n", k, m.Expand(v), from, m.Props[k])
	} else {
		fmt.Fprintf(w, "${%s} = %s (built in)\n", k, v)
	}
	var others []string
	for _, n := range m.Chain {
		if pv, ok := n.POM.Prop(k); ok && n.Coord != m.PropFrom[k] {
			others = append(others, fmt.Sprintf("%s in %s", pv, n.Coord))
		}
	}
	for _, o := range others {
		fmt.Fprintf(w, "  overridden: %s\n", o)
	}
	if len(m.Profiles) > 0 {
		fmt.Fprintf(w, "  active profiles: %s\n", strings.Join(m.Profiles, ", "))
	}
	return 0
}

// show is a path relative to the working directory when it's under it,
// else with ~ for home; URLs as they are.
func show(p string) string {
	if strings.Contains(p, "://") {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		if wd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(wd, abs); err == nil && !strings.HasPrefix(rel, "..") {
				return rel
			}
		}
		if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(abs, home+string(filepath.Separator)) {
			return "~" + abs[len(home):]
		}
		return abs
	}
	return p
}

func indent(depth int) string {
	if depth == 0 {
		return ""
	}
	return strings.Repeat("   ", depth-1) + "└─ "
}

func printChain(w io.Writer, r *maven.Resolver, ch maven.Chain, imports bool) {
	bw := bufio.NewWriter(w)
	defer bw.Flush()
	for i, n := range ch {
		how := show(n.Source)
		if i > 0 && n.File != "" {
			how += " (relativePath)"
		}
		fmt.Fprintf(bw, "%s%s  %s\n", indent(i), n.Coord, how)
		if imports {
			for _, d := range n.POM.Imports() {
				c := maven.Coord{GroupID: ch.Expand(d.GroupID, r.Env), ArtifactID: ch.Expand(d.ArtifactID, r.Env), Version: ch.Expand(d.Version, r.Env)}
				fmt.Fprintf(bw, "%s   imports %s\n", strings.Repeat("   ", i), c)
			}
		}
	}
}

func printError(w io.Writer, ch maven.Chain, err error) {
	depth := len(ch)
	var nf *maven.NotFound
	if errors.As(err, &nf) {
		fmt.Fprintf(w, "%s%s  ✗ NOT FOUND\n", indent(depth), nf.Coord)
		fmt.Fprintf(w, "\n%s's parent couldn't be found. Looked in:\n", nf.Child)
		for _, a := range nf.Attempts {
			fmt.Fprintf(w, "  %s: %s\n", show(a.Where), a.Result)
		}
		return
	}
	fmt.Fprintf(w, "\n✗ %v\n", err)
}

func printWhyProperty(w io.Writer, r *maven.Resolver, ch maven.Chain, k string) int {
	defs := r.WhyProperty(ch, k)
	cli, fromCLI := r.Env.Props[k]
	if len(defs) == 0 && !fromCLI {
		if v, ok := ch.Lookup(r.Env)(k); ok {
			fmt.Fprintf(w, "${%s} = %s (built in)\n", k, v)
			return 0
		}
		fmt.Fprintf(w, "${%s} isn't set by any of these POMs, -D or .mvn/maven.config\n", k)
		return 1
	}
	if fromCLI {
		fmt.Fprintf(w, "${%s} = %s, from -D or .mvn/maven.config (which beat the POMs)\n", k, ch.Expand(cli, r.Env))
	} else {
		fmt.Fprintf(w, "${%s} = %s\n", k, ch.Expand(defs[0].Value, r.Env))
	}
	for i, d := range defs {
		mark := "  overridden: "
		if i == 0 && !fromCLI {
			mark = "  in effect:  "
		}
		fmt.Fprintf(w, "%s%s in %s (%s)\n", mark, d.Value, d.In.Coord, show(d.In.Source))
	}
	return 0
}

func printWhyArtifact(w io.Writer, r *maven.Resolver, ch maven.Chain, g, a string) int {
	all, win := r.WhyArtifact(ch, g, a)
	ga := g + ":" + a
	if win == nil {
		if len(all) == 0 {
			fmt.Fprintf(w, "%s isn't declared in these POMs or their imported BOMs\n", ga)
			if g == "org.apache.maven.plugins" {
				fmt.Fprintln(w, "(Maven's own plugins get a default version from Maven itself.)")
			}
			return 1
		}
		fmt.Fprintf(w, "%s: declared, but no version in these POMs or their imported BOMs\n", ga)
	} else {
		v := win.Version
		if win.Raw != win.Version {
			v += "  (" + win.Raw + ")"
		}
		fmt.Fprintf(w, "%s: version %s\n  from %s in %s (%s)\n", ga, v, win.Kind, win.In.Coord, show(win.In.Source))
		if len(win.Via) > 0 {
			parts := make([]string, len(win.Via))
			for i, c := range win.Via {
				parts[i] = c.String()
			}
			fmt.Fprintf(w, "  imported through %s\n", strings.Join(parts, " → "))
		}
	}
	for _, f := range all {
		if win != nil && f.In.Coord == win.In.Coord && f.Kind == win.Kind && len(f.Via) == len(win.Via) {
			continue
		}
		v := "no version"
		if f.Raw != "" {
			v = "version " + f.Version
			if f.Raw != f.Version {
				v += " (" + f.Raw + ")"
			}
		}
		fmt.Fprintf(w, "  also: %s in %s, %s\n", f.Kind, f.In.Coord, v)
	}
	return 0
}
