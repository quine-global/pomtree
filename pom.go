package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Coord is a Maven artifact's coordinates.
type Coord struct{ GroupID, ArtifactID, Version string }

func (c Coord) String() string { return c.GroupID + ":" + c.ArtifactID + ":" + c.Version }

// GA is groupId:artifactId, without the version.
func (c Coord) GA() string { return c.GroupID + ":" + c.ArtifactID }

// Dep is a <dependency>, in <dependencies> or <dependencyManagement>.
type Dep struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Type       string `xml:"type"`
	Scope      string `xml:"scope"`
}

// Plugin is a <plugin>, in <plugins> or <pluginManagement>.
type Plugin struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

// Repo is a remote repository.
type Repo struct {
	ID  string `xml:"id"`
	URL string `xml:"url"`
}

// ParentRef is a POM's <parent>. RelativePath is nil when the element is
// absent (Maven's default, ../pom.xml) and "" when it's empty (don't look
// on disk).
type ParentRef struct {
	GroupID      string  `xml:"groupId"`
	ArtifactID   string  `xml:"artifactId"`
	Version      string  `xml:"version"`
	RelativePath *string `xml:"relativePath"`
}

type property struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

// POM is the part of a pom.xml this tool reads.
type POM struct {
	GroupID    string     `xml:"groupId"`
	ArtifactID string     `xml:"artifactId"`
	Version    string     `xml:"version"`
	Packaging  string     `xml:"packaging"`
	Parent     *ParentRef `xml:"parent"`
	RawProps   struct {
		Items []property `xml:",any"`
	} `xml:"properties"`
	DepMgmt    []Dep    `xml:"dependencyManagement>dependencies>dependency"`
	Deps       []Dep    `xml:"dependencies>dependency"`
	Plugins    []Plugin `xml:"build>plugins>plugin"`
	PluginMgmt []Plugin `xml:"build>pluginManagement>plugins>plugin"`
	Repos      []Repo   `xml:"repositories>repository"`

	props map[string]string
}

func parsePOM(data []byte) (*POM, error) {
	var p POM
	if err := xml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("not a readable POM: %w", err)
	}
	trim := func(s *string) { *s = strings.TrimSpace(*s) }
	trim(&p.GroupID)
	trim(&p.ArtifactID)
	trim(&p.Version)
	if p.Parent != nil {
		trim(&p.Parent.GroupID)
		trim(&p.Parent.ArtifactID)
		trim(&p.Parent.Version)
	}
	for _, list := range [][]Dep{p.DepMgmt, p.Deps} {
		for i := range list {
			trim(&list[i].GroupID)
			trim(&list[i].ArtifactID)
			trim(&list[i].Version)
			trim(&list[i].Type)
			trim(&list[i].Scope)
		}
	}
	for _, list := range [][]Plugin{p.Plugins, p.PluginMgmt} {
		for i := range list {
			trim(&list[i].GroupID)
			trim(&list[i].ArtifactID)
			trim(&list[i].Version)
			if list[i].GroupID == "" {
				list[i].GroupID = "org.apache.maven.plugins"
			}
		}
	}
	for i := range p.Repos {
		trim(&p.Repos[i].ID)
		trim(&p.Repos[i].URL)
	}
	p.props = map[string]string{}
	for _, it := range p.RawProps.Items {
		p.props[it.XMLName.Local] = strings.TrimSpace(it.Value)
	}
	if p.ArtifactID == "" {
		return nil, fmt.Errorf("not a POM: no <artifactId>")
	}
	return &p, nil
}

func readPOM(path string) (*POM, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parsePOM(data)
}

// Prop is one of the POM's own <properties>.
func (p *POM) Prop(k string) (string, bool) {
	v, ok := p.props[k]
	return v, ok
}

// Declared is the POM's coordinates as written: groupId and version
// inherited from <parent> when it leaves them out.
func (p *POM) Declared() Coord {
	c := Coord{p.GroupID, p.ArtifactID, p.Version}
	if p.Parent != nil {
		if c.GroupID == "" {
			c.GroupID = p.Parent.GroupID
		}
		if c.Version == "" {
			c.Version = p.Parent.Version
		}
	}
	return c
}

// Imports are the BOMs the POM imports: <dependencyManagement> entries of
// scope import.
func (p *POM) Imports() []Dep {
	var out []Dep
	for _, d := range p.DepMgmt {
		if d.Scope == "import" {
			out = append(out, d)
		}
	}
	return out
}

var propRef = regexp.MustCompile(`\$\{([^}]+)\}`)

// interpolate replaces ${...} with lookup's values, repeatedly (a property
// may refer to another), leaving unknown ones as they are.
func interpolate(s string, lookup func(string) (string, bool)) string {
	for i := 0; i < 16 && strings.Contains(s, "${"); i++ {
		n := propRef.ReplaceAllStringFunc(s, func(m string) string {
			if v, ok := lookup(m[2 : len(m)-1]); ok {
				return v
			}
			return m
		})
		if n == s {
			break
		}
		s = n
	}
	return s
}

func unresolved(s string) bool { return strings.Contains(s, "${") }
