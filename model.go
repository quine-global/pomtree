package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// Env is what profile activation looks at: the JDK, the OS, -D and -P.
type Env struct {
	Profiles map[string]bool // -P: true to activate, false to deactivate

	javaOnce    sync.Once
	javaVersion string
}

// JavaVersion is java.version: -Djava.version, else $JAVA_HOME's, else the
// java on PATH's.
func (r *Resolver) JavaVersion() string {
	if v, ok := r.CLI["java.version"]; ok {
		return v
	}
	r.Env.javaOnce.Do(func() {
		if home := os.Getenv("JAVA_HOME"); home != "" {
			if data, err := os.ReadFile(filepath.Join(home, "release")); err == nil {
				if m := regexp.MustCompile(`(?m)^JAVA_VERSION="([^"]+)"`).FindSubmatch(data); m != nil {
					r.Env.javaVersion = string(m[1])
					return
				}
			}
		}
		out, err := exec.Command("java", "-XshowSettings:properties", "-version").CombinedOutput()
		if err == nil {
			if m := regexp.MustCompile(`(?m)^\s*java\.version = (\S+)`).FindSubmatch(out); m != nil {
				r.Env.javaVersion = string(m[1])
			}
		}
		if r.Env.javaVersion == "" {
			r.warn("couldn't tell the JDK's version (no JAVA_HOME or java): profiles activated by <jdk> are off; set -Djava.version")
		}
	})
	return r.Env.javaVersion
}

// osInfo is os.name, os.arch and the families, as a JVM here reports them.
func osInfo() (name, arch string, families []string) {
	switch runtime.GOOS {
	case "darwin":
		name, families = "Mac OS X", []string{"mac", "unix"}
	case "windows":
		name, families = "Windows", []string{"windows", "dos"}
	default:
		name, families = strings.ToUpper(runtime.GOOS[:1])+runtime.GOOS[1:], []string{"unix"}
	}
	switch runtime.GOARCH {
	case "arm64":
		arch = "aarch64"
	case "amd64":
		arch = "amd64"
		if runtime.GOOS == "darwin" {
			arch = "x86_64"
		}
	case "386":
		arch = "x86"
	default:
		arch = runtime.GOARCH
	}
	return
}

func negated(s string) (string, bool) {
	if v, ok := strings.CutPrefix(s, "!"); ok {
		return v, true
	}
	return s, false
}

// activeProfiles are the profiles of n's POM that are on: -P, else their
// conditions; activeByDefault ones only when no other of that POM is on.
func (r *Resolver) activeProfiles(n Node) []POMProfile {
	var on, byDefault []POMProfile
	for _, p := range n.POM.Profiles {
		if want, ok := r.Env.Profiles[p.ID]; ok {
			if want {
				on = append(on, p)
			}
			continue
		}
		a := p.Activation
		if a == nil {
			continue
		}
		if strings.TrimSpace(a.ActiveByDefault) == "true" {
			byDefault = append(byDefault, p)
			continue
		}
		if r.conditionsHold(a, n) {
			on = append(on, p)
		}
	}
	if len(on) == 0 {
		return byDefault
	}
	return on
}

func (r *Resolver) conditionsHold(a *Activation, n Node) bool {
	any := false
	if jdk := strings.TrimSpace(a.JDK); jdk != "" {
		any = true
		jv := r.JavaVersion()
		if jv == "" {
			return false
		}
		var ok bool
		if isRange(jdk) {
			rs, err := parseRange(jdk)
			if err != nil {
				return false
			}
			for _, rr := range rs {
				ok = ok || rr.contains(jv)
			}
		} else {
			v, neg := negated(jdk)
			ok = strings.HasPrefix(jv, v) != neg
		}
		if !ok {
			return false
		}
	}
	if o := a.OS; o != nil {
		any = true
		name, arch, fams := osInfo()
		check := func(want, have string) bool {
			want = strings.TrimSpace(want)
			if want == "" {
				return true
			}
			v, neg := negated(want)
			return strings.EqualFold(v, have) != neg
		}
		if !check(o.Name, name) || !check(o.Arch, arch) {
			return false
		}
		if f := strings.TrimSpace(o.Family); f != "" {
			v, neg := negated(f)
			in := false
			for _, x := range fams {
				in = in || strings.EqualFold(x, v)
			}
			if in == neg {
				return false
			}
		}
		if strings.TrimSpace(o.Version) != "" {
			r.warn("a profile in %s is activated by OS version, which this tool doesn't check: taken as off", n.Coord)
			return false
		}
	}
	if p := a.Property; p != nil {
		any = true
		name, negName := negated(strings.TrimSpace(p.Name))
		val, has := r.CLI[name]
		want := strings.TrimSpace(p.Value)
		var ok bool
		switch {
		case want == "":
			ok = has != negName
		default:
			v, negVal := negated(want)
			ok = has && (val == v) != negVal
		}
		if !ok {
			return false
		}
	}
	if f := a.File; f != nil {
		any = true
		if n.File == "" {
			return false // a POM from a repository has no directory
		}
		dir := filepath.Dir(n.File)
		expand := func(p string) string {
			p = interpolate(strings.TrimSpace(p), func(k string) (string, bool) {
				switch k {
				case "basedir", "project.basedir":
					return dir, true
				}
				return r.CLI[k], r.CLI[k] != ""
			})
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			return p
		}
		if e := strings.TrimSpace(f.Exists); e != "" {
			if _, err := os.Stat(expand(e)); err != nil {
				return false
			}
		}
		if m := strings.TrimSpace(f.Missing); m != "" {
			if _, err := os.Stat(expand(m)); err == nil {
				return false
			}
		}
	}
	return any
}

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
	CLI            map[string]string
}

// Lookup resolves ${...} as Maven does for the project: -D, the project's
// built-ins, env.*, then its merged properties.
func (m *Model) Lookup(k string) (string, bool) {
	if v, ok := m.CLI[k]; ok {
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
		return os.LookupEnv(name)
	}
	if v, ok := m.Props[k]; ok {
		return v, true
	}
	switch k {
	case "user.home":
		h, err := os.UserHomeDir()
		return h, err == nil
	case "os.name":
		n, _, _ := osInfo()
		return n, true
	case "os.arch":
		_, a, _ := osInfo()
		return a, true
	}
	return "", false
}

func (m *Model) expand(s string) string { return interpolate(s, m.Lookup) }

func (m *Model) expandDep(d Dep) Dep {
	d.GroupID, d.ArtifactID, d.Version = m.expand(d.GroupID), m.expand(d.ArtifactID), m.expand(d.Version)
	d.Type, d.Classifier, d.Scope, d.Optional = m.expand(d.Type), m.expand(d.Classifier), m.expand(d.Scope), m.expand(d.Optional)
	ex := make([]Exclusion, len(d.Exclusions))
	for i, e := range d.Exclusions {
		ex[i] = Exclusion{m.expand(e.GroupID), m.expand(e.ArtifactID)}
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
	m := &Model{Coord: ch[0].Coord, Chain: ch, Props: map[string]string{}, PropFrom: map[string]Coord{}, MgmtFrom: map[string]string{}, CLI: r.CLI}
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
		m.Repos[i].URL = m.expand(m.Repos[i].URL)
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
