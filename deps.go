package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
)

// DepNode is one dependency in the resolved graph.
type DepNode struct {
	Coord      Coord
	Type       string
	Classifier string
	Scope      string // effective
	declScope  string // as declared, after management: what derivation starts from
	Optional   bool
	Depth      int // 1 for the project's own dependencies

	Requested     string // the version its parent asked for
	ManagedFrom   string // set when the project's management changed the version
	ScopeFrom     string // set when management or another path changed the scope
	RelocatedFrom string

	Parent   *DepNode
	Children []*DepNode
	// Omitted is why this occurrence isn't used ("" for the one that is):
	// another version is nearer, or it's the same one again.
	Omitted string
	Winner  *DepNode

	exclusions []Exclusion
	key        string // fixed when found (a relocation doesn't change it)
}

// Key is the dependency's groupId:artifactId:type:classifier, as first
// asked for.
func (n *DepNode) Key() string {
	if n.key != "" {
		return n.key
	}
	n.key = n.coordKey()
	return n.key
}

func (n *DepNode) coordKey() string {
	t := n.Type
	if t == "" {
		t = "jar"
	}
	return n.Coord.GroupID + ":" + n.Coord.ArtifactID + ":" + t + ":" + n.Classifier
}

// ID is the dependency as mvn dependency:list shows it.
func (n *DepNode) ID() string {
	t := n.Type
	if t == "" {
		t = "jar"
	}
	parts := []string{n.Coord.GroupID, n.Coord.ArtifactID, t}
	if n.Classifier != "" {
		parts = append(parts, n.Classifier)
	}
	return strings.Join(append(parts, n.Coord.Version, n.Scope), ":")
}

// Resolution is a project's resolved dependencies.
type Resolution struct {
	Root    *DepNode            // the project; Children are its dependencies
	Winners map[string]*DepNode // by key
	Order   []*DepNode          // winners, nearest first, as found
	All     []*DepNode          // every occurrence, winners and not
}

// excluded is whether an exclusion (with * wildcards) covers g:a.
func excluded(ex []Exclusion, g, a string) bool {
	for _, e := range ex {
		if (e.GroupID == "*" || e.GroupID == g) && (e.ArtifactID == "*" || e.ArtifactID == a) {
			return true
		}
	}
	return false
}

// deriveScope is a transitive dependency's scope from its parent's, as
// Maven's JavaScopeDeriver.
func deriveScope(parent, child string) string {
	switch {
	case child == "system" || child == "test":
		return child
	case parent == "" || parent == "compile":
		return child
	case parent == "test" || parent == "runtime":
		return parent
	case parent == "system" || parent == "provided":
		return "provided"
	}
	return "runtime"
}

// widest is the scope Maven keeps when one dependency is reached with
// several (JavaScopeSelector): compile, runtime, system, provided, test.
func widest(scopes map[string]bool) string {
	if len(scopes) > 1 {
		delete(scopes, "system")
	}
	if len(scopes) == 1 {
		for s := range scopes {
			return s
		}
	}
	for _, s := range []string{"compile", "runtime", "system", "provided", "test"} {
		if scopes[s] {
			return s
		}
	}
	return "compile"
}

// Resolve resolves the project's dependencies as Maven 3 does: breadth
// first; of several versions of one dependency the nearest wins, then the
// first declared; the project's dependency management overrides transitive
// versions and scopes; test and provided dependencies of dependencies, and
// optional ones, aren't followed; exclusions apply below where declared.
func (r *Resolver) Resolve(m *Model) *Resolution {
	res := &Resolution{Winners: map[string]*DepNode{}}
	packaging := m.Chain[0].POM.Packaging
	if packaging == "" {
		packaging = "jar"
	}
	root := &DepNode{Coord: m.Coord, Type: packaging}
	res.Root = root
	managed := map[string]Dep{}
	for _, d := range m.DepMgmt {
		managed[d.Key()] = d
	}
	rootKey := m.Coord.GroupID + ":" + m.Coord.ArtifactID

	queue := []*DepNode{}
	for _, d := range m.Deps {
		n := &DepNode{
			Coord: Coord{d.GroupID, d.ArtifactID, d.Version}, Type: d.Type, Classifier: d.Classifier,
			Scope: d.Scope, declScope: d.Scope, Optional: d.Optional == "true", Depth: 1,
			Requested: d.Version, Parent: root, exclusions: d.Exclusions,
		}
		r.pinRange(n, m.Repos)
		root.Children = append(root.Children, n)
		queue = append(queue, n)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		res.All = append(res.All, n)
		if w, ok := res.Winners[n.Key()]; ok {
			n.Winner = w
			if w.Coord.Version == n.Coord.Version {
				n.Omitted = "duplicate"
			} else {
				n.Omitted = "conflict with " + w.Coord.Version
			}
			continue
		}
		res.Winners[n.Key()] = n
		res.Order = append(res.Order, n)
		if n.Scope == "system" || n.Coord.Version == "" {
			continue
		}
		dm, ok := r.depModel(n, m.Repos)
		if !ok {
			continue
		}
		for _, d := range dm.Deps {
			if d.Scope == "test" || d.Scope == "provided" || d.Optional == "true" {
				continue
			}
			if excluded(n.allExclusions(), d.GroupID, d.ArtifactID) || d.GroupID+":"+d.ArtifactID == rootKey {
				continue
			}
			c := &DepNode{
				Coord: Coord{d.GroupID, d.ArtifactID, d.Version}, Type: d.Type, Classifier: d.Classifier,
				declScope: d.Scope, Depth: n.Depth + 1, Requested: d.Version, Parent: n, exclusions: d.Exclusions,
			}
			if md, ok := managed[d.Key()]; ok {
				if md.Version != "" && md.Version != d.Version {
					c.ManagedFrom = d.Version
					c.Coord.Version = md.Version
				}
				if md.Scope != "" && md.Scope != d.Scope {
					c.ScopeFrom = "managed from " + d.Scope
					c.declScope = md.Scope
				}
				c.exclusions = append(append([]Exclusion{}, c.exclusions...), md.Exclusions...)
			}
			c.Scope = deriveScope(n.Scope, c.declScope)
			r.pinRange(c, append(m.Repos, dm.Repos...))
			n.Children = append(n.Children, c)
			queue = append(queue, c)
		}
	}
	r.settleScopes(res)
	return res
}

func (n *DepNode) allExclusions() []Exclusion {
	var ex []Exclusion
	for p := n; p != nil; p = p.Parent {
		ex = append(ex, p.exclusions...)
	}
	return ex
}

// settleScopes gives each dependency reached more than once the scope Maven
// keeps (a direct one's, else the widest), then re-derives what's below it,
// until nothing changes.
func (r *Resolver) settleScopes(res *Resolution) {
	for pass := 0; pass < 10; pass++ {
		changed := false
		for _, n := range res.All {
			if n.Depth > 1 && n.Parent.Omitted == "" {
				if s := deriveScope(n.Parent.Scope, n.declScope); s != n.Scope {
					n.Scope, changed = s, true
				}
			}
		}
		groups := map[string][]*DepNode{}
		for _, n := range res.All {
			if n.Parent.Omitted == "" || n.Parent == res.Root {
				groups[n.Key()] = append(groups[n.Key()], n)
			}
		}
		for key, occ := range groups {
			w := res.Winners[key]
			scope := ""
			for _, o := range occ {
				if o.Depth == 1 {
					scope = o.Scope
					break
				}
			}
			if scope == "" {
				set := map[string]bool{}
				for _, o := range occ {
					set[o.Scope] = true
				}
				scope = widest(set)
			}
			if scope != w.Scope {
				if w.ScopeFrom == "" {
					w.ScopeFrom = "widened from " + w.Scope + " (reached again as " + scope + ")"
				}
				w.Scope, changed = scope, true
			}
		}
		if !changed {
			return
		}
	}
}

// depModel is a dependency's own effective model, following relocations;
// false (with a warning) when its POM can't be found, as Maven carries on
// without its dependencies.
func (r *Resolver) depModel(n *DepNode, repos []Repo) (*Model, bool) {
	for hops := 0; hops < 5; hops++ {
		dm, err := r.RepoModel(n.Coord, repos)
		if err != nil {
			r.warn("the POM for %s wasn't found, so its dependencies aren't known", n.Coord)
			return nil, false
		}
		rl := dm.Chain[0].POM.Relocation
		if rl == nil {
			return dm, true
		}
		to := n.Coord
		if rl.GroupID != "" {
			to.GroupID = rl.GroupID
		}
		if rl.ArtifactID != "" {
			to.ArtifactID = rl.ArtifactID
		}
		if rl.Version != "" {
			to.Version = rl.Version
		}
		if to == n.Coord {
			return dm, true
		}
		if n.RelocatedFrom == "" {
			n.RelocatedFrom = n.Coord.String()
		}
		n.Coord = to
	}
	return nil, false
}

// pinRange turns a version range into the highest version available.
func (r *Resolver) pinRange(n *DepNode, repos []Repo) {
	if !isRange(n.Coord.Version) {
		return
	}
	vs := r.availableVersions(n.Coord.GroupID, n.Coord.ArtifactID, repos)
	v, err := highestInRange(n.Coord.Version, vs)
	if err != nil {
		r.warn("%s:%s: %v", n.Coord.GroupID, n.Coord.ArtifactID, err)
		return
	}
	n.Coord.Version = v
}

// availableVersions are an artifact's versions, from the local repository's
// and every remote's maven-metadata.xml.
func (r *Resolver) availableVersions(g, a string, repos []Repo) []string {
	var md struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	seen := map[string]bool{}
	var out []string
	add := func(data []byte) {
		md.Versions = nil
		if xml.Unmarshal(data, &md) == nil {
			for _, v := range md.Versions {
				v = strings.TrimSpace(v)
				if !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	dir := filepath.Join(r.LocalRepo, strings.ReplaceAll(g, ".", "/"), a)
	files, _ := filepath.Glob(filepath.Join(dir, "maven-metadata*.xml"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil {
			add(data)
		}
	}
	if !r.Offline {
		for _, rp := range r.remoteRepos(repos) {
			if data, err := r.get(rp.base+"/"+strings.ReplaceAll(g, ".", "/")+"/"+a+"/maven-metadata.xml", rp.serverID); err == nil {
				add(data)
			}
		}
	}
	return out
}
