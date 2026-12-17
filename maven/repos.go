package maven

import (
	"encoding/xml"
	"path"
	"strings"
)

// Central is Maven Central, the repository every build has.
var Central = Repo{ID: "central", URL: "https://repo.maven.apache.org/maven2"}

// Remote is one repository to try: its URL (a mirror's, when one stands in
// for it), the id of the <server> holding its credentials, and how to
// name it.
type Remote struct{ URL, ServerID, Label string }

// Remotes are the repositories to try, in Maven's order (settings
// profiles' and the command line's, the POMs' own, then central; one per
// id, the first wins), each through its mirror, once per URL.
func Remotes(first, pomRepos []Repo, mirrors []Mirror) []Remote {
	var out []Remote
	ids := map[string]bool{}
	tried := map[string]bool{}
	for _, list := range [][]Repo{first, pomRepos, {Central}} {
		for _, rp := range list {
			if rp.URL == "" || ids[rp.ID] && rp.ID != "" {
				continue
			}
			ids[rp.ID] = true
			x := Remote{rp.URL, rp.ID, rp.URL}
			if m := MirrorFor(rp, mirrors); m != nil {
				x = Remote{m.URL, m.ID, m.URL + " (mirror " + m.ID + " of " + rp.ID + ")"}
			}
			x.URL = strings.TrimRight(x.URL, "/")
			if tried[x.URL] {
				continue
			}
			tried[x.URL] = true
			out = append(out, x)
		}
	}
	return out
}

// ArtifactDir is where an artifact's files are in a repository:
// group/with/slashes/artifactId/version.
func ArtifactDir(c Coord) string {
	return path.Join(strings.ReplaceAll(c.GroupID, ".", "/"), c.ArtifactID, c.Version)
}

// MetadataDir is where an artifact's maven-metadata.xml (its versions) is.
func MetadataDir(groupID, artifactID string) string {
	return path.Join(strings.ReplaceAll(groupID, ".", "/"), artifactID)
}

// POMName is the POM's file name, as a local repository holds it.
func POMName(c Coord) string { return c.ArtifactID + "-" + c.Version + ".pom" }

// IsSnapshot is whether a remote repository stores the version
// timestamped, its maven-metadata.xml saying which file is the latest.
func IsSnapshot(v string) bool { return strings.HasSuffix(v, "-SNAPSHOT") }

// SnapshotPOMName is a -SNAPSHOT POM's file name in a remote repository,
// from the maven-metadata.xml in its ArtifactDir.
func SnapshotPOMName(c Coord, metadata []byte) (string, error) {
	var md struct {
		Timestamp   string `xml:"versioning>snapshot>timestamp"`
		BuildNumber string `xml:"versioning>snapshot>buildNumber"`
		Versions    []struct {
			Extension  string `xml:"extension"`
			Classifier string `xml:"classifier"`
			Value      string `xml:"value"`
		} `xml:"versioning>snapshotVersions>snapshotVersion"`
	}
	if err := xml.Unmarshal(metadata, &md); err != nil {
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
		return POMName(c), nil
	}
	return c.ArtifactID + "-" + strings.TrimSuffix(c.Version, "-SNAPSHOT") + "-" + ts + "-" + bn + ".pom", nil
}

// MetadataVersions are the versions a maven-metadata.xml lists; none when
// it can't be read.
func MetadataVersions(metadata []byte) []string {
	var md struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	if xml.Unmarshal(metadata, &md) != nil {
		return nil
	}
	out := make([]string, len(md.Versions))
	for i, v := range md.Versions {
		out[i] = strings.TrimSpace(v)
	}
	return out
}

// MavenConfigProps are the -D settings in a .mvn/maven.config.
func MavenConfigProps(data []byte) map[string]string {
	out := map[string]string{}
	fields := strings.Fields(string(data))
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "-D" && i+1 < len(fields) {
			i++
			f = "-D" + fields[i]
		}
		if kv, ok := strings.CutPrefix(f, "-D"); ok {
			k, v, _ := strings.Cut(kv, "=")
			out[k] = v
		}
	}
	return out
}
