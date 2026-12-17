package maven

import (
	"path/filepath"
	"strings"
)

// Env is what Maven looks at besides the POMs: -D, -P, the JDK, the OS,
// the environment and the files profile activation asks about.
type Env struct {
	Props    map[string]string // -D and .mvn/maven.config
	Profiles map[string]bool   // -P: true to activate, false to deactivate

	// JDK is the running JDK's version, "" when unknown; asked only when a
	// profile's activation needs it and -Djava.version doesn't say.
	JDK func() string
	OS  OS
	// Getenv is ${env.X}; Home is ${user.home}.
	Getenv func(string) (string, bool)
	Home   string
	// Exists is whether a file is there, for <activation><file>.
	Exists func(path string) bool
}

// OS is os.name, os.arch and the families, as a JVM reports them.
type OS struct {
	Name, Arch string
	Families   []string
}

// JavaVersion is java.version: -Djava.version, else the JDK's.
func (e *Env) JavaVersion() string {
	if v, ok := e.Props["java.version"]; ok {
		return v
	}
	if e.JDK != nil {
		return e.JDK()
	}
	return ""
}

func (e *Env) getenv(name string) (string, bool) {
	if e.Getenv == nil {
		return "", false
	}
	return e.Getenv(name)
}

func (e *Env) exists(p string) bool { return e.Exists != nil && e.Exists(p) }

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

// conditionsHold is whether all of an activation's conditions hold (Maven
// 3.2.2 on); false when it gives none.
func (r *Resolver) conditionsHold(a *Activation, n Node) bool {
	any := false
	if jdk := strings.TrimSpace(a.JDK); jdk != "" {
		any = true
		jv := r.Env.JavaVersion()
		if jv == "" {
			return false
		}
		var ok bool
		if IsRange(jdk) {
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
		host := r.Env.OS
		check := func(want, have string) bool {
			want = strings.TrimSpace(want)
			if want == "" {
				return true
			}
			v, neg := negated(want)
			return strings.EqualFold(v, have) != neg
		}
		if !check(o.Name, host.Name) || !check(o.Arch, host.Arch) {
			return false
		}
		if f := strings.TrimSpace(o.Family); f != "" {
			v, neg := negated(f)
			in := false
			for _, x := range host.Families {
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
		val, has := r.Env.Props[name]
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
				return r.Env.Props[k], r.Env.Props[k] != ""
			})
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			return p
		}
		if e := strings.TrimSpace(f.Exists); e != "" && !r.Env.exists(expand(e)) {
			return false
		}
		if m := strings.TrimSpace(f.Missing); m != "" && r.Env.exists(expand(m)) {
			return false
		}
	}
	return any
}
