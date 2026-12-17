package maven

// Finding is one place a dependency or plugin is declared.
type Finding struct {
	Kind    string // dependency, dependencyManagement, plugin, pluginManagement
	In      Node
	Raw     string  // the version as written
	Version string  // with properties filled in
	Via     []Coord // the BOM imports it came through, outermost first
}

// WhyArtifact is every declaration of groupId:artifactId in the chain, and
// the one whose version is used: a version on the dependency or plugin
// itself (nearest POM first), else its management (nearest first), else
// the first imported BOM that manages it (in declaration order, nearest
// POM first, depth first), as Maven picks.
func (r *Resolver) WhyArtifact(ch Chain, g, a string) (all []Finding, winner *Finding) {
	var direct, managed []Finding
	for _, n := range ch {
		add := func(kind, v string, into *[]Finding) {
			f := Finding{Kind: kind, In: n, Raw: v, Version: ch.Expand(v, r.Env)}
			all = append(all, f)
			if v != "" {
				*into = append(*into, f)
			}
		}
		for _, d := range n.POM.Deps {
			if ch.Expand(d.GroupID, r.Env) == g && d.ArtifactID == a {
				add("dependency", d.Version, &direct)
			}
		}
		for _, p := range n.POM.Plugins {
			if ch.Expand(p.GroupID, r.Env) == g && p.ArtifactID == a {
				add("plugin", p.Version, &direct)
			}
		}
		for _, d := range n.POM.DepMgmt {
			if d.Scope != "import" && ch.Expand(d.GroupID, r.Env) == g && d.ArtifactID == a {
				add("dependencyManagement", d.Version, &managed)
			}
		}
		for _, p := range n.POM.PluginMgmt {
			if ch.Expand(p.GroupID, r.Env) == g && p.ArtifactID == a {
				add("pluginManagement", p.Version, &managed)
			}
		}
	}
	switch {
	case len(direct) > 0:
		winner = &direct[0]
	case len(managed) > 0:
		winner = &managed[0]
	default:
		winner = r.searchImports(ch, g, a, nil, map[Coord]bool{})
		if winner != nil {
			all = append(all, *winner)
		}
	}
	return all, winner
}

func (r *Resolver) searchImports(ch Chain, g, a string, via []Coord, seen map[Coord]bool) *Finding {
	for _, n := range ch {
		for _, d := range n.POM.Imports() {
			c := Coord{ch.Expand(d.GroupID, r.Env), ch.Expand(d.ArtifactID, r.Env), ch.Expand(d.Version, r.Env)}
			if seen[c] {
				continue
			}
			seen[c] = true
			if unresolved(c.String()) {
				r.warn("%s imports %s, and that property isn't set: skipped", n.Coord, c)
				continue
			}
			bch, err := r.FromCoord(c, ch.Repos(r.Env))
			if err != nil {
				r.warn("couldn't read all of the imported BOM %s: %v", c, err)
				if len(bch) == 0 {
					continue
				}
			}
			path := append(append([]Coord{}, via...), c)
			// The BOM is its own project: its properties, not ours.
			for _, bn := range bch {
				for _, bd := range bn.POM.DepMgmt {
					if bd.Scope != "import" && bd.Version != "" && bch.Expand(bd.GroupID, r.Env) == g && bd.ArtifactID == a {
						return &Finding{Kind: "dependencyManagement", In: bn, Raw: bd.Version, Version: bch.Expand(bd.Version, r.Env), Via: path}
					}
				}
			}
			if f := r.searchImports(bch, g, a, path, seen); f != nil {
				return f
			}
		}
	}
	return nil
}

// PropDef is one POM's definition of a property.
type PropDef struct {
	In    Node
	Value string
}

// WhyProperty is every POM in the chain defining k, nearest first (the
// first is the one in effect, unless -D sets it).
func (r *Resolver) WhyProperty(ch Chain, k string) []PropDef {
	var out []PropDef
	for _, n := range ch {
		if v, ok := n.POM.Prop(k); ok {
			out = append(out, PropDef{n, v})
		}
	}
	return out
}
