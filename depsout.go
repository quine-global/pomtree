package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// inScope is whether a dependency of this scope is on the classpath asked
// for ("" is every one).
func inScope(classpath, scope string) bool {
	switch classpath {
	case "compile":
		return scope == "compile" || scope == "provided" || scope == "system"
	case "runtime":
		return scope == "compile" || scope == "runtime"
	}
	return true
}

func notes(n *DepNode) string {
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

func printDepTree(w io.Writer, res *Resolution, scope string, verbose bool) {
	r := res.Root
	fmt.Fprintf(w, "%s:%s:%s:%s\n", r.Coord.GroupID, r.Coord.ArtifactID, r.Type, r.Coord.Version)
	var walk func(n *DepNode, prefix string)
	walk = func(n *DepNode, prefix string) {
		var kids []*DepNode
		for _, c := range n.Children {
			if !inScope(scope, c.Scope) || (c.Omitted != "" && !verbose) {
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

func printFlat(w io.Writer, res *Resolution, scope string) {
	var ids []string
	for _, n := range res.Order {
		if inScope(scope, n.Scope) {
			ids = append(ids, n.ID())
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintln(w, id)
	}
}

func depPath(n *DepNode) string {
	var parts []string
	for p := n; p != nil && p.Parent != nil; p = p.Parent {
		parts = append([]string{p.Coord.GroupID + ":" + p.Coord.ArtifactID + ":" + p.Coord.Version}, parts...)
	}
	return strings.Join(parts, " → ")
}

func printWhyDep(w io.Writer, r *Resolver, ch Chain, m *Model, g, a string) int {
	res := r.Resolve(m)
	var occ []*DepNode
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

func printWhyModelProperty(w io.Writer, m *Model, k string) int {
	if v, ok := m.CLI[k]; ok {
		fmt.Fprintf(w, "${%s} = %s, from -D or .mvn/maven.config (which beat the POMs)\n", k, v)
		return 0
	}
	v, ok := m.Lookup(k)
	if !ok {
		fmt.Fprintf(w, "${%s} isn't set by these POMs, their active profiles, -D or .mvn/maven.config\n", k)
		return 1
	}
	if from, ok := m.PropFrom[k]; ok {
		fmt.Fprintf(w, "${%s} = %s\n  from %s (%s)\n", k, m.expand(v), from, m.Props[k])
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
