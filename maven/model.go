package maven

import (
	"path/filepath"
	"strings"
)

// Model is a project's effective model: what Maven builds from the chain,
// its active profiles and its imported BOMs, as far as dependencies go.
type Model struct {
	Coord    Coord
	Chain    Chain
	Profiles []string          // "id (in g:a:v)"
	Props    map[string]string // merged, before interpolation
	PropFrom map[string]Coord  // the POM each property came from
	Deps     []Dep             // with management applied, interpolated
	DepMgmt  []Dep             // own and imported, interpolated, no import entries
	MgmtFrom map[string]string // a management entry's key → where it was declared
	// DepVersionFrom says where each direct dependency\'s version came from.
	DepVersionFrom map[string]string
	Repos          []Repo
	Env            *Env
}

// Lookup resolves ${...} as Maven does for the project: -D, the project's
// built-ins, env.*, then its merged properties.
func (m *Model) Lookup(k string) (string, bool) {
	if v, ok := m.Env.Props[k]; ok {
		return v, true
	}
	c := m.Coord
	switch strings.TrimPrefix(k, "pom.") {
	case "project.groupId", "groupId":
		return c.GroupID, true
	case "project.artifactId", "artifactId":
		return c.ArtifactID, true
	case "project.version", "version":
		return c.Version, true
	}
	if p := m.Chain[0].POM.Parent; p != nil {
		switch k {
		case "project.parent.groupId":
			return p.GroupID, true
		case "project.parent.artifactId":
			return p.ArtifactID, true
		case "project.parent.version":
			return p.Version, true
		}
	}
	if f := m.Chain[0].File; f != "" && (k == "basedir" || k == "project.basedir") {
		abs, _ := filepath.Abs(filepath.Dir(f))
		return abs, true
	}
	if name, ok := strings.CutPrefix(k, "env."); ok {
		return m.Env.getenv(name)
	}
	if v, ok := m.Props[k]; ok {
		return v, true
	}
	switch k {
	case "user.home":
		return m.Env.Home, m.Env.Home != ""
	case "os.name":
		return m.Env.OS.Name, true
	case "os.arch":
		return m.Env.OS.Arch, true
	}
	return "", false
}

// Expand is s with the project's properties filled in.
func (m *Model) Expand(s string) string { return interpolate(s, m.Lookup) }

func (m *Model) expandDep(d Dep) Dep {
	d.GroupID, d.ArtifactID, d.Version = m.Expand(d.GroupID), m.Expand(d.ArtifactID), m.Expand(d.Version)
	d.Type, d.Classifier, d.Scope, d.Optional = m.Expand(d.Type), m.Expand(d.Classifier), m.Expand(d.Scope), m.Expand(d.Optional)
	ex := make([]Exclusion, len(d.Exclusions))
	for i, e := range d.Exclusions {
		ex[i] = Exclusion{m.Expand(e.GroupID), m.Expand(e.ArtifactID)}
	}
	d.Exclusions = ex
	return d
}

// mergeDeps is inheritance's merge: the child's entries first, the parent's
// after; one entry per key, the child's, with what it leaves out taken from
// the parent's.
func mergeDeps(child, parent []Dep) []Dep {
	out := append([]Dep{}, child...)
	at := map[string]int{}
	for i, d := range out {
		at[d.Key()] = i
	}
	for _, p := range parent {
		i, ok := at[p.Key()]
		if !ok {
			at[p.Key()] = len(out)
			out = append(out, p)
			continue
		}
		out[i] = fillDep(out[i], p)
	}
	return out
}

// fillDep is d with what it leaves out taken from from, and both's
// exclusions.
func fillDep(d, from Dep) Dep {
	if d.Version == "" {
		d.Version = from.Version
	}
	if d.Scope == "" {
		d.Scope = from.Scope
	}
	if d.Optional == "" {
		d.Optional = from.Optional
	}
	have := map[Exclusion]bool{}
	for _, e := range d.Exclusions {
		have[e] = true
	}
	ex := append([]Exclusion{}, d.Exclusions...)
	for _, e := range from.Exclusions {
		if !have[e] {
			ex = append(ex, e)
		}
	}
	d.Exclusions = ex
	return d
}

// withProfile is a POM's list with an active profile's merged in: the POM's
// entries first, in place (the profile's version of one winning), then the
// profile's new ones, as Maven's profile injection.
func withProfile(own, prof []Dep) []Dep {
	out := append([]Dep{}, own...)
	at := map[string]int{}
	for i, d := range out {
		at[d.Key()] = i
	}
	for _, p := range prof {
		if i, ok := at[p.Key()]; ok {
			out[i] = fillDep(p, out[i])
			continue
		}
		at[p.Key()] = len(out)
		out = append(out, p)
	}
	return out
}

// ModelFor is the effective model of the chain's first POM.
func (r *Resolver) ModelFor(ch Chain) *Model {
	m := &Model{Coord: ch[0].Coord, Chain: ch, Props: map[string]string{}, PropFrom: map[string]Coord{}, MgmtFrom: map[string]string{}, Env: r.Env}
	var deps, mgmt []Dep
	mgmtWhere := map[string]Coord{}
	// Root first, so each child overrides.
	for i := len(ch) - 1; i >= 0; i-- {
		n := ch[i]
		ownDeps, ownMgmt := n.POM.Deps, n.POM.DepMgmt
		for k, v := range n.POM.props {
			m.Props[k], m.PropFrom[k] = v, n.Coord
		}
		repos := append([]Repo{}, n.POM.Repos...)
		for _, p := range r.activeProfiles(n) {
			m.Profiles = append(m.Profiles, p.ID+" (in "+n.Coord.String()+")")
			for k, v := range p.props {
				m.Props[k], m.PropFrom[k] = v, n.Coord
			}
			ownDeps = withProfile(ownDeps, p.Deps)
			ownMgmt = withProfile(ownMgmt, p.DepMgmt)
			repos = append(repos, p.Repos...)
		}
		for _, d := range ownMgmt {
			mgmtWhere[d.Key()] = n.Coord // nearer POMs come later and win
		}
		deps = mergeDeps(ownDeps, deps)
		mgmt = mergeDeps(ownMgmt, mgmt)
		m.Repos = append(repos, m.Repos...)
	}
	for i := range m.Repos {
		m.Repos[i].URL = m.Expand(m.Repos[i].URL)
	}

	// Management: own entries, then each imported BOM's, in order, for keys
	// not yet managed.
	seen := map[string]bool{}
	for _, d := range mgmt {
		d = m.expandDep(d)
		if d.Scope == "import" && (d.Type == "pom") {
			continue
		}
		if !seen[d.Key()] {
			seen[d.Key()] = true
			m.DepMgmt = append(m.DepMgmt, d)
			m.MgmtFrom[d.Key()] = "dependencyManagement in " + mgmtWhere[d.Key()].String()
		}
	}
	for _, raw := range mgmt {
		d := m.expandDep(raw)
		if d.Scope != "import" || d.Type != "pom" {
			continue
		}
		c := Coord{d.GroupID, d.ArtifactID, d.Version}
		bom := r.bomModel(c, m.Repos)
		if bom == nil {
			continue
		}
		for _, bd := range bom.DepMgmt {
			if !seen[bd.Key()] {
				seen[bd.Key()] = true
				m.DepMgmt = append(m.DepMgmt, bd)
				from := bom.MgmtFrom[bd.Key()]
				m.MgmtFrom[bd.Key()] = from + ", imported through " + c.String()
			}
		}
	}

	managed := map[string]Dep{}
	for _, d := range m.DepMgmt {
		managed[d.Key()] = d
	}
	m.DepVersionFrom = map[string]string{}
	for _, raw := range deps {
		d := m.expandDep(raw)
		if d.Version != "" {
			m.DepVersionFrom[d.Key()] = "declared with the dependency (" + raw.Version + ")"
		} else if _, ok := managed[d.Key()]; ok {
			m.DepVersionFrom[d.Key()] = "the project's " + m.MgmtFrom[d.Key()]
		}
		if md, ok := managed[d.Key()]; ok {
			d = fillDep(d, md)
		}
		if d.Scope == "" {
			d.Scope = "compile"
		}
		m.Deps = append(m.Deps, d)
	}
	return m
}

// bomModel is an imported BOM's effective model (cached), or nil with a
// warning when it can't be read.
func (r *Resolver) bomModel(c Coord, repos []Repo) *Model {
	if unresolved(c.String()) {
		r.warn("an imported BOM's coordinates have an unset property: %s; skipped", c)
		return nil
	}
	if r.importing == nil {
		r.importing = map[Coord]bool{}
	}
	if r.importing[c] {
		r.warn("BOM %s imports itself (through others); skipped the second time", c)
		return nil
	}
	r.importing[c] = true
	defer delete(r.importing, c)
	m, err := r.RepoModel(c, repos)
	if err != nil {
		r.warn("couldn't read the imported BOM %s: %v", c, err)
		return nil
	}
	return m
}

// RepoModel is the effective model of an artifact in a repository, cached.
func (r *Resolver) RepoModel(c Coord, repos []Repo) (*Model, error) {
	if r.models == nil {
		r.models = map[Coord]*Model{}
	}
	if m, ok := r.models[c]; ok {
		return m, nil
	}
	ch, err := r.FromCoord(c, repos)
	if err != nil && len(ch) == 0 {
		return nil, err
	}
	if err != nil {
		r.warn("%s: %v; its model lacks what that parent would add", c, err)
	}
	m := r.ModelFor(ch)
	r.models[c] = m
	return m, nil
}
