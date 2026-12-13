package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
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

var central = Repo{ID: "central", URL: "https://repo.maven.apache.org/maven2"}

// Resolver finds POMs as Maven would.
type Resolver struct {
	LocalRepo string
	Remotes   []Repo // before the POMs' own and central: --repo, settings profiles
	Mirrors   []Mirror
	Servers   map[string]Server
	Offline   bool
	CLI       map[string]string // -D and .mvn/maven.config
	Client    *http.Client
	Warn      func(string)
	Env       Env

	cache     map[Coord]fetched
	models    map[Coord]*Model
	importing map[Coord]bool
}

type fetched struct {
	pom      *POM
	source   string
	attempts []Attempt
}

func (r *Resolver) warn(format string, a ...any) {
	if r.Warn != nil {
		r.Warn(fmt.Sprintf(format, a...))
	}
}

// Lookup resolves ${...} in the context of the chain's first POM, as Maven
// does for that project: -D first, then the project's built-ins, then
// properties, nearest POM first.
func (ch Chain) Lookup(cli map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		if v, ok := cli[k]; ok {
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
			return os.LookupEnv(name)
		}
		for _, n := range ch {
			if v, ok := n.POM.Prop(k); ok {
				return v, true
			}
		}
		if k == "user.home" {
			h, err := os.UserHomeDir()
			return h, err == nil
		}
		return "", false
	}
}

// Expand is s with the chain's properties filled in.
func (ch Chain) Expand(s string, cli map[string]string) string {
	return interpolate(s, ch.Lookup(cli))
}

// Repos are the remote repositories the chain's POMs declare, nearest first.
func (ch Chain) Repos(cli map[string]string) []Repo {
	var out []Repo
	for _, n := range ch {
		for _, r := range n.POM.Repos {
			out = append(out, Repo{r.ID, ch.Expand(r.URL, cli)})
		}
	}
	return out
}

// FromFile is the chain starting at a pom.xml (or a directory holding one).
func (r *Resolver) FromFile(p string) (Chain, error) {
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		p = filepath.Join(p, "pom.xml")
	}
	pom, err := readPOM(p)
	if err != nil {
		return nil, err
	}
	n := Node{POM: pom, Source: p, File: p}
	n.Coord = r.fileCoord(pom)
	return r.extend(Chain{n})
}

// FromCoord is the chain starting at an artifact in a repository (an
// imported BOM, say).
func (r *Resolver) FromCoord(c Coord, repos []Repo) (Chain, error) {
	f := r.fetch(c, repos)
	if f.pom == nil {
		return nil, &NotFound{Coord: c, Attempts: f.attempts}
	}
	return r.extend(Chain{{POM: f.pom, Coord: c, Source: f.source}})
}

// fileCoord is a POM's own coordinates, its version's properties filled in
// from itself and -D (as ${revision}).
func (r *Resolver) fileCoord(pom *POM) Coord {
	c := pom.Declared()
	look := func(k string) (string, bool) {
		if v, ok := r.CLI[k]; ok {
			return v, true
		}
		return pom.Prop(k)
	}
	c.GroupID = interpolate(c.GroupID, look)
	c.Version = interpolate(c.Version, look)
	return c
}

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
			if v, ok := r.CLI[k]; ok {
				return v, true
			}
			return cur.POM.Prop(k)
		}
		pc := Coord{interpolate(ref.GroupID, look), interpolate(ref.ArtifactID, look), interpolate(ref.Version, look)}
		if unresolved(pc.String()) {
			return ch, fmt.Errorf("%s's parent is %s, and that property isn't set: give it with -D", cur.Coord, pc)
		}
		if strings.ContainsAny(pc.Version, "[(") {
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
				if st, err := os.Stat(cand); err == nil && st.IsDir() {
					cand = filepath.Join(cand, "pom.xml")
				}
				pom, err := readPOM(cand)
				switch {
				case err == nil:
					n := Node{POM: pom, Source: cand, File: cand}
					n.Coord = r.fileCoord(pom)
					if n.Coord == pc {
						ch = append(ch, n)
						continue
					}
					attempts = append(attempts, Attempt{cand, "is " + n.Coord.String() + ", not the parent"})
				case os.IsNotExist(err):
					attempts = append(attempts, Attempt{cand, "no such file"})
				default:
					attempts = append(attempts, Attempt{cand, err.Error()})
				}
			}
		}
		f := r.fetch(pc, ch.Repos(r.CLI))
		attempts = append(attempts, f.attempts...)
		if f.pom == nil {
			return ch, &NotFound{Coord: pc, Child: cur.Coord, Attempts: attempts}
		}
		ch = append(ch, Node{POM: f.pom, Coord: pc, Source: f.source})
	}
}

// fetch finds an artifact's POM: the local repository, then each remote
// (through its mirror, if one matches).
func (r *Resolver) fetch(c Coord, pomRepos []Repo) fetched {
	if r.cache == nil {
		r.cache = map[Coord]fetched{}
	}
	if f, ok := r.cache[c]; ok {
		return f
	}
	f := r.fetchUncached(c, pomRepos)
	r.cache[c] = f
	return f
}

func artifactDir(c Coord) string {
	return path.Join(strings.ReplaceAll(c.GroupID, ".", "/"), c.ArtifactID, c.Version)
}

func (r *Resolver) fetchUncached(c Coord, pomRepos []Repo) fetched {
	var f fetched
	local := filepath.Join(r.LocalRepo, filepath.FromSlash(artifactDir(c)), c.ArtifactID+"-"+c.Version+".pom")
	if pom, err := readPOM(local); err == nil {
		return fetched{pom: pom, source: local}
	} else if os.IsNotExist(err) {
		f.attempts = append(f.attempts, Attempt{local, "not there"})
	} else {
		f.attempts = append(f.attempts, Attempt{local, err.Error()})
	}
	if r.Offline {
		f.attempts = append(f.attempts, Attempt{"remote repositories", "not tried: offline"})
		return f
	}

	for _, rp := range r.remoteRepos(pomRepos) {
		base, serverID, label := rp.base, rp.serverID, rp.label
		file := c.ArtifactID + "-" + c.Version + ".pom"
		if strings.HasSuffix(c.Version, "-SNAPSHOT") {
			snap, err := r.snapshotName(base, serverID, c)
			if err != nil {
				f.attempts = append(f.attempts, Attempt{label, "snapshot metadata: " + err.Error()})
				continue
			}
			file = snap
		}
		u := base + "/" + artifactDir(c) + "/" + file
		data, err := r.get(u, serverID)
		if err != nil {
			f.attempts = append(f.attempts, Attempt{u, err.Error()})
			continue
		}
		pom, err := parsePOM(data)
		if err != nil {
			f.attempts = append(f.attempts, Attempt{u, err.Error()})
			continue
		}
		return fetched{pom: pom, source: u, attempts: f.attempts}
	}
	return f
}

type remote struct{ base, serverID, label string }

// remoteRepos are the repositories to try, in Maven's order (settings
// profiles', the POMs' own, then central; one per id, the first wins),
// each through its mirror, once per URL.
func (r *Resolver) remoteRepos(pomRepos []Repo) []remote {
	var out []remote
	ids := map[string]bool{}
	tried := map[string]bool{}
	for _, list := range [][]Repo{r.Remotes, pomRepos, {central}} {
		for _, rp := range list {
			if rp.URL == "" || ids[rp.ID] && rp.ID != "" {
				continue
			}
			ids[rp.ID] = true
			x := remote{rp.URL, rp.ID, rp.URL}
			if m := mirrorFor(rp, r.Mirrors); m != nil {
				x = remote{m.URL, m.ID, m.URL + " (mirror " + m.ID + " of " + rp.ID + ")"}
			}
			x.base = strings.TrimRight(x.base, "/")
			if tried[x.base] {
				continue
			}
			tried[x.base] = true
			out = append(out, x)
		}
	}
	return out
}

// snapshotName is a -SNAPSHOT POM's file name in a remote repository,
// which stores it timestamped (maven-metadata.xml says which).
func (r *Resolver) snapshotName(base, serverID string, c Coord) (string, error) {
	data, err := r.get(base+"/"+artifactDir(c)+"/maven-metadata.xml", serverID)
	if err != nil {
		return "", err
	}
	var md struct {
		Timestamp   string `xml:"versioning>snapshot>timestamp"`
		BuildNumber string `xml:"versioning>snapshot>buildNumber"`
		Versions    []struct {
			Extension  string `xml:"extension"`
			Classifier string `xml:"classifier"`
			Value      string `xml:"value"`
		} `xml:"versioning>snapshotVersions>snapshotVersion"`
	}
	if err := xml.Unmarshal(data, &md); err != nil {
		return "", err
	}
	for _, v := range md.Versions {
		if strings.TrimSpace(v.Extension) == "pom" && strings.TrimSpace(v.Classifier) == "" {
			return c.ArtifactID + "-" + strings.TrimSpace(v.Value) + ".pom", nil
		}
	}
	ts, bn := strings.TrimSpace(md.Timestamp), strings.TrimSpace(md.BuildNumber)
	if ts == "" || bn == "" {
		// A repository holding plain (non-timestamped) snapshots.
		return c.ArtifactID + "-" + c.Version + ".pom", nil
	}
	return c.ArtifactID + "-" + strings.TrimSuffix(c.Version, "-SNAPSHOT") + "-" + ts + "-" + bn + ".pom", nil
}

func (r *Resolver) get(u, serverID string) ([]byte, error) {
	if strings.HasPrefix(u, "file:") {
		p := strings.TrimPrefix(strings.TrimPrefix(u, "file://"), "file:")
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("not there")
		}
		return data, err
	}
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "pomtree")
	if s, ok := r.Servers[serverID]; ok && s.Username != "" {
		if strings.HasPrefix(s.Password, "{") && strings.HasSuffix(s.Password, "}") {
			r.warn("server %s's password is encrypted (settings-security.xml), which this tool can't read: trying without it", serverID)
		} else {
			req.SetBasicAuth(s.Username, s.Password)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 404:
		return nil, fmt.Errorf("404, not there")
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, fmt.Errorf("%s: needs credentials (a <server> with id %q in settings.xml)", resp.Status, serverID)
	case resp.StatusCode != 200:
		return nil, fmt.Errorf("%s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}
