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
	GroupID    string      `xml:"groupId"`
	ArtifactID string      `xml:"artifactId"`
	Version    string      `xml:"version"`
	Type       string      `xml:"type"`
	Classifier string      `xml:"classifier"`
	Scope      string      `xml:"scope"`
	Optional   string      `xml:"optional"`
	Exclusions []Exclusion `xml:"exclusions>exclusion"`
}

// Exclusion is a dependency's <exclusion>; either part may be "*".
type Exclusion struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
}

// Key is how Maven tells dependencies apart: groupId, artifactId, type
// (default jar) and classifier.
func (d Dep) Key() string {
	t := d.Type
	if t == "" {
		t = "jar"
	}
	return d.GroupID + ":" + d.ArtifactID + ":" + t + ":" + d.Classifier
}

// Activation is a POM profile's <activation>. All the conditions given must
// hold (Maven 3.2.2 on).
type Activation struct {
	ActiveByDefault string `xml:"activeByDefault"`
	JDK             string `xml:"jdk"`
	OS              *struct {
		Name    string `xml:"name"`
		Family  string `xml:"family"`
		Arch    string `xml:"arch"`
		Version string `xml:"version"`
	} `xml:"os"`
	Property *struct {
		Name  string `xml:"name"`
		Value string `xml:"value"`
	} `xml:"property"`
	File *struct {
		Exists  string `xml:"exists"`
		Missing string `xml:"missing"`
	} `xml:"file"`
}

// Profile is a POM's <profile>: the parts that change dependencies.
type POMProfile struct {
	ID         string      `xml:"id"`
	Activation *Activation `xml:"activation"`
	RawProps   propList    `xml:"properties"`
	DepMgmt    []Dep       `xml:"dependencyManagement>dependencies>dependency"`
	Deps       []Dep       `xml:"dependencies>dependency"`
	Repos      []Repo      `xml:"repositories>repository"`

	props map[string]string
}

type propList struct {
	Items []property `xml:",any"`
}

func (l propList) toMap() map[string]string {
	m := map[string]string{}
	for _, it := range l.Items {
		m[it.XMLName.Local] = strings.TrimSpace(it.Value)
	}
	return m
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
	GroupID    string       `xml:"groupId"`
	ArtifactID string       `xml:"artifactId"`
	Version    string       `xml:"version"`
	Packaging  string       `xml:"packaging"`
	Parent     *ParentRef   `xml:"parent"`
	RawProps   propList     `xml:"properties"`
	DepMgmt    []Dep        `xml:"dependencyManagement>dependencies>dependency"`
	Deps       []Dep        `xml:"dependencies>dependency"`
	Plugins    []Plugin     `xml:"build>plugins>plugin"`
	PluginMgmt []Plugin     `xml:"build>pluginManagement>plugins>plugin"`
	Repos      []Repo       `xml:"repositories>repository"`
	Profiles   []POMProfile `xml:"profiles>profile"`
	Relocation *struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"distributionManagement>relocation"`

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
	trimDeps := func(list []Dep) {
		for i := range list {
			d := &list[i]
			for _, f := range []*string{&d.GroupID, &d.ArtifactID, &d.Version, &d.Type, &d.Classifier, &d.Scope, &d.Optional} {
				trim(f)
			}
			for j := range d.Exclusions {
				trim(&d.Exclusions[j].GroupID)
				trim(&d.Exclusions[j].ArtifactID)
			}
		}
	}
	trimDeps(p.DepMgmt)
	trimDeps(p.Deps)
	for i := range p.Profiles {
		pr := &p.Profiles[i]
		trim(&pr.ID)
		trimDeps(pr.DepMgmt)
		trimDeps(pr.Deps)
		for j := range pr.Repos {
			trim(&pr.Repos[j].ID)
			trim(&pr.Repos[j].URL)
		}
		pr.props = pr.RawProps.toMap()
	}
	if rl := p.Relocation; rl != nil {
		trim(&rl.GroupID)
		trim(&rl.ArtifactID)
		trim(&rl.Version)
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
	p.props = p.RawProps.toMap()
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
