package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
)

// Settings is the part of Maven's settings.xml this tool reads.
type Settings struct {
	LocalRepository string    `xml:"localRepository"`
	Offline         bool      `xml:"offline"`
	Mirrors         []Mirror  `xml:"mirrors>mirror"`
	Servers         []Server  `xml:"servers>server"`
	Profiles        []Profile `xml:"profiles>profile"`
	ActiveProfiles  []string  `xml:"activeProfiles>activeProfile"`
}

// Mirror stands in for the repositories its mirrorOf matches.
type Mirror struct {
	ID       string `xml:"id"`
	URL      string `xml:"url"`
	MirrorOf string `xml:"mirrorOf"`
}

// Server holds the credentials for a repository or mirror of the same id.
type Server struct {
	ID       string `xml:"id"`
	Username string `xml:"username"`
	Password string `xml:"password"`
}

// Profile is a settings profile; only its repositories matter here.
type Profile struct {
	ID              string `xml:"id"`
	ActiveByDefault bool   `xml:"activation>activeByDefault"`
	Repos           []Repo `xml:"repositories>repository"`
}

// loadSettings reads path, or ~/.m2/settings.xml when path is "". A missing
// default file is no settings; a missing named one is an error.
func loadSettings(path string) (*Settings, error) {
	explicit := path != ""
	if !explicit {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".m2", "settings.xml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !explicit && os.IsNotExist(err) {
			return &Settings{}, nil
		}
		return nil, err
	}
	var s Settings
	if err := xml.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	s.LocalRepository = expandSettings(strings.TrimSpace(s.LocalRepository))
	for i := range s.Mirrors {
		m := &s.Mirrors[i]
		m.ID, m.URL, m.MirrorOf = strings.TrimSpace(m.ID), expandSettings(strings.TrimSpace(m.URL)), strings.TrimSpace(m.MirrorOf)
	}
	for i := range s.Servers {
		v := &s.Servers[i]
		v.ID, v.Username, v.Password = strings.TrimSpace(v.ID), expandSettings(strings.TrimSpace(v.Username)), expandSettings(strings.TrimSpace(v.Password))
	}
	return &s, nil
}

// expandSettings fills in ${env.X} and ${user.home}, as Maven does in
// settings.xml.
func expandSettings(s string) string {
	return interpolate(s, func(k string) (string, bool) {
		if k == "user.home" {
			h, err := os.UserHomeDir()
			return h, err == nil
		}
		if name, ok := strings.CutPrefix(k, "env."); ok {
			return os.LookupEnv(name)
		}
		return "", false
	})
}

// ProfileRepos are the repositories of the active profiles.
func (s *Settings) ProfileRepos() []Repo {
	active := map[string]bool{}
	for _, id := range s.ActiveProfiles {
		active[strings.TrimSpace(id)] = true
	}
	var out []Repo
	for _, p := range s.Profiles {
		if active[strings.TrimSpace(p.ID)] || p.ActiveByDefault {
			for _, r := range p.Repos {
				out = append(out, Repo{strings.TrimSpace(r.ID), expandSettings(strings.TrimSpace(r.URL))})
			}
		}
	}
	return out
}

// mirrorFor is the mirror standing in for repo, if any: the first whose
// mirrorOf matches (*, external:*, external:http:*, an id, a list of these,
// and !id to exclude one).
func mirrorFor(repo Repo, mirrors []Mirror) *Mirror {
	for i, m := range mirrors {
		matched := false
		for _, p := range strings.Split(m.MirrorOf, ",") {
			p = strings.TrimSpace(p)
			switch {
			case strings.HasPrefix(p, "!"):
				if p[1:] == repo.ID {
					matched = false
					goto next
				}
			case p == "*", p == repo.ID:
				matched = true
			case p == "external:*":
				matched = matched || !isLocalURL(repo.URL)
			case p == "external:http:*":
				matched = matched || (strings.HasPrefix(repo.URL, "http://") && !isLocalURL(repo.URL))
			}
		}
		if matched {
			return &mirrors[i]
		}
	next:
	}
	return nil
}

func isLocalURL(u string) bool {
	return strings.HasPrefix(u, "file:") || strings.Contains(u, "://localhost") || strings.Contains(u, "://127.0.0.1")
}
