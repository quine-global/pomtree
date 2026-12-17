package maven

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// Node is one POM in a chain, and where it was found.
type Node struct {
	POM    *POM
	Coord  Coord
	Source string // a file path or a URL
	File   string // set when the POM is a file on disk (relativePath starts there)
}

// Chain is a POM and its parents, child first.
type Chain []Node

// Attempt is one place a POM was looked for, and why it wasn't used.
type Attempt struct{ Where, Result string }

// NotFound is a parent that couldn't be resolved, with every place tried.
type NotFound struct {
	Coord    Coord
	Child    Coord
	Attempts []Attempt
}

func (e *NotFound) Error() string {
	return fmt.Sprintf("%s's parent %s wasn't found", e.Child, e.Coord)
}

// Source is where POMs come from: files on disk and repositories. It does
// the reading; what's read, in what order, is this package's.
type Source interface {
	// File is the POM at path, or in path/pom.xml when path is a
	// directory; an error satisfying errors.Is(err, fs.ErrNotExist) when
	// there's none.
	File(path string) (pom *POM, at string, err error)
	// Fetch is an artifact's POM from the repositories: the local one,
	// then the remotes (Remotes gives the order), the POMs' own repos
	// among them. Every place tried and not used is in tried.
	Fetch(c Coord, repos []Repo) (pom *POM, at string, tried []Attempt)
	// Versions are an artifact's available versions, from each
	// repository's maven-metadata.xml.
	Versions(groupID, artifactID string, repos []Repo) []string
}

// Resolver works out what Maven would, reading through Src.
type Resolver struct {
	Src  Source
	Env  *Env
	Warn func(string) // what can't be done as Maven would, and what's done instead

	models    map[Coord]*Model
	importing map[Coord]bool
}

func (r *Resolver) warn(format string, a ...any) {
	if r.Warn != nil {
		r.Warn(fmt.Sprintf(format, a...))
	}
}

// Lookup resolves ${...} in the context of the chain's first POM, as Maven
// does for that project: -D first, then the project's built-ins, then
// properties, nearest POM first.
func (ch Chain) Lookup(env *Env) func(string) (string, bool) {
	return func(k string) (string, bool) {
		if v, ok := env.Props[k]; ok {
			return v, true
		}
		if len(ch) > 0 {
			p := ch[0]
			switch strings.TrimPrefix(k, "pom.") {
			case "project.groupId", "groupId":
				return p.Coord.GroupID, true
			case "project.artifactId", "artifactId":
				return p.Coord.ArtifactID, true
			case "project.version", "version":
				return p.Coord.Version, true
			}
			if p.POM.Parent != nil {
				switch k {
				case "project.parent.groupId":
					return p.POM.Parent.GroupID, true
				case "project.parent.artifactId":
					return p.POM.Parent.ArtifactID, true
				case "project.parent.version":
					return p.POM.Parent.Version, true
				}
			}
		}
		if name, ok := strings.CutPrefix(k, "env."); ok {
			return env.getenv(name)
		}
		for _, n := range ch {
			if v, ok := n.POM.Prop(k); ok {
				return v, true
			}
		}
		if k == "user.home" {
			return env.Home, env.Home != ""
		}
		return "", false
	}
}

// Expand is s with the chain's properties filled in.
func (ch Chain) Expand(s string, env *Env) string {
	return interpolate(s, ch.Lookup(env))
}

// Repos are the remote repositories the chain's POMs declare, nearest first.
func (ch Chain) Repos(env *Env) []Repo {
	var out []Repo
	for _, n := range ch {
		for _, r := range n.POM.Repos {
			out = append(out, Repo{r.ID, ch.Expand(r.URL, env)})
		}
	}
	return out
}

// FromFile is the chain starting at a pom.xml (or a directory holding one).
func (r *Resolver) FromFile(p string) (Chain, error) {
	pom, at, err := r.Src.File(p)
	if err != nil {
		return nil, err
	}
	n := Node{POM: pom, Source: at, File: at}
	n.Coord = r.fileCoord(pom)
	return r.extend(Chain{n})
}

// FromCoord is the chain starting at an artifact in a repository (an
// imported BOM, say).
func (r *Resolver) FromCoord(c Coord, repos []Repo) (Chain, error) {
	pom, at, tried := r.Src.Fetch(c, repos)
	if pom == nil {
		return nil, &NotFound{Coord: c, Attempts: tried}
	}
	return r.extend(Chain{{POM: pom, Coord: c, Source: at}})
}

// fileCoord is a POM's own coordinates, its version's properties filled in
// from itself and -D (as ${revision}).
func (r *Resolver) fileCoord(pom *POM) Coord {
	c := pom.Declared()
	look := func(k string) (string, bool) {
		if v, ok := r.Env.Props[k]; ok {
			return v, true
		}
		return pom.Prop(k)
	}
	c.GroupID = interpolate(c.GroupID, look)
	c.Version = interpolate(c.Version, look)
	return c
}

// extend adds the parents, as Maven finds them: relativePath (default
// ../pom.xml) when it holds the very parent, else the repositories.
func (r *Resolver) extend(ch Chain) (Chain, error) {
	seen := map[Coord]bool{ch[0].Coord: true}
	for {
		cur := ch[len(ch)-1]
		ref := cur.POM.Parent
		if ref == nil {
			return ch, nil
		}
		// Parent coordinates take only -D and the child's own properties
		// (Maven reads them before inheritance; CI-friendly versions).
		look := func(k string) (string, bool) {
			if v, ok := r.Env.Props[k]; ok {
				return v, true
			}
			return cur.POM.Prop(k)
		}
		pc := Coord{interpolate(ref.GroupID, look), interpolate(ref.ArtifactID, look), interpolate(ref.Version, look)}
		if unresolved(pc.String()) {
			return ch, fmt.Errorf("%s's parent is %s, and that property isn't set: give it with -D", cur.Coord, pc)
		}
		if IsRange(pc.Version) {
			return ch, fmt.Errorf("%s's parent version is a range (%s), which this tool doesn't resolve", cur.Coord, pc.Version)
		}
		if seen[pc] {
			return ch, fmt.Errorf("%s's parent is %s again: the parents form a loop", cur.Coord, pc)
		}
		seen[pc] = true

		var attempts []Attempt
		if cur.File != "" {
			rel := "../pom.xml"
			if ref.RelativePath != nil {
				rel = strings.TrimSpace(*ref.RelativePath)
			}
			if rel == "" {
				attempts = append(attempts, Attempt{"relativePath", "empty: not looked for on disk"})
			} else {
				cand := filepath.Join(filepath.Dir(cur.File), filepath.FromSlash(rel))
				pom, at, err := r.Src.File(cand)
				switch {
				case err == nil:
					n := Node{POM: pom, Source: at, File: at}
					n.Coord = r.fileCoord(pom)
					if n.Coord == pc {
						ch = append(ch, n)
						continue
					}
					attempts = append(attempts, Attempt{at, "is " + n.Coord.String() + ", not the parent"})
				case errors.Is(err, fs.ErrNotExist):
					attempts = append(attempts, Attempt{at, "no such file"})
				default:
					attempts = append(attempts, Attempt{at, err.Error()})
				}
			}
		}
		pom, at, tried := r.Src.Fetch(pc, ch.Repos(r.Env))
		attempts = append(attempts, tried...)
		if pom == nil {
			return ch, &NotFound{Coord: pc, Child: cur.Coord, Attempts: attempts}
		}
		ch = append(ch, Node{POM: pom, Coord: pc, Source: at})
	}
}
