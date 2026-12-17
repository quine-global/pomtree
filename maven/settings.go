package maven

import (
	"encoding/xml"
	"strings"
)

// Settings is the part of Maven's settings.xml that finding POMs needs.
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

// ParseSettings reads a settings.xml, filling in ${env.X} and
// ${user.home} as Maven does there.
func ParseSettings(data []byte, env *Env) (*Settings, error) {
	var s Settings
	if err := xml.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	x := func(v string) string { return env.expandSettings(strings.TrimSpace(v)) }
	s.LocalRepository = x(s.LocalRepository)
	for i := range s.Mirrors {
		m := &s.Mirrors[i]
		m.ID, m.URL, m.MirrorOf = strings.TrimSpace(m.ID), x(m.URL), strings.TrimSpace(m.MirrorOf)
	}
	for i := range s.Servers {
		v := &s.Servers[i]
		v.ID, v.Username, v.Password = strings.TrimSpace(v.ID), x(v.Username), x(v.Password)
	}
	for i := range s.Profiles {
		for j := range s.Profiles[i].Repos {
			rp := &s.Profiles[i].Repos[j]
			rp.ID, rp.URL = strings.TrimSpace(rp.ID), x(rp.URL)
		}
	}
	return &s, nil
}

func (e *Env) expandSettings(s string) string {
	return interpolate(s, func(k string) (string, bool) {
		if k == "user.home" {
			return e.Home, e.Home != ""
		}
		if name, ok := strings.CutPrefix(k, "env."); ok {
			return e.getenv(name)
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
			out = append(out, p.Repos...)
		}
	}
	return out
}

// MirrorFor is the mirror standing in for repo, if any: the first whose
// mirrorOf matches (*, external:*, external:http:*, an id, a list of these,
// and !id to exclude one).
func MirrorFor(repo Repo, mirrors []Mirror) *Mirror {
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
