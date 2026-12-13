package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// pom is a pom.xml: coordinates, an optional <parent> block, and anything
// else (properties, dependencyManagement...).
func pom(gav, parent, rest string) string {
	p := strings.Split(gav, ":")
	return `<?xml version="1.0"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  ` + parent + `
  <groupId>` + p[0] + `</groupId><artifactId>` + p[1] + `</artifactId><version>` + p[2] + `</version>
  <packaging>pom</packaging>
  ` + rest + `
</project>`
}

func parent(gav, extra string) string {
	p := strings.Split(gav, ":")
	return `<parent><groupId>` + p[0] + `</groupId><artifactId>` + p[1] + `</artifactId><version>` + p[2] + `</version>` + extra + `</parent>`
}

func repoPath(root, gav string) string {
	p := strings.Split(gav, ":")
	return filepath.Join(root, strings.ReplaceAll(p[0], ".", "/"), p[1], p[2], p[1]+"-"+p[2]+".pom")
}

// pomtree runs the tool with an empty settings file and an isolated local
// repository unless args give their own.
func pomtree(t *testing.T, home string, args ...string) (string, string, int) {
	t.Helper()
	settings := filepath.Join(home, "settings.xml")
	if _, err := os.Stat(settings); err != nil {
		write(t, settings, "<settings/>")
	}
	base := []string{"-s", settings, "-local-repo", filepath.Join(home, "m2")}
	var out, errb bytes.Buffer
	code := run(append(base, args...), &out, &errb)
	return out.String(), errb.String(), code
}

func TestRelativePathChain(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:root:1", "", ""))
	write(t, filepath.Join(d, "mid", "pom.xml"), pom("com.ex:mid:1", parent("com.ex:root:1", ""), ""))
	write(t, filepath.Join(d, "mid", "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:mid:1", ""), ""))
	out, errs, code := pomtree(t, d, filepath.Join(d, "mid", "app"))
	if code != 0 {
		t.Fatalf("code %d: %s%s", code, out, errs)
	}
	for _, want := range []string{"com.ex:app:1", "└─ com.ex:mid:1", "   └─ com.ex:root:1", "(relativePath)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLocalRepoAfterMismatchedRelativePath(t *testing.T) {
	d := t.TempDir()
	// ../pom.xml is some other project, so the parent comes from ~/.m2.
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:aggregator:1", "", ""))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("org.corp:corp-parent:7", ""), ""))
	write(t, repoPath(filepath.Join(d, "m2"), "org.corp:corp-parent:7"), pom("org.corp:corp-parent:7", "", ""))
	out, _, code := pomtree(t, d, filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, "org.corp:corp-parent:7") || !strings.Contains(out, "corp-parent-7.pom") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestNotFoundShowsChainAndAttempts(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("org.corp:corp-parent:7", "<relativePath/>"), ""))
	out, _, code := pomtree(t, d, "-o", filepath.Join(d, "app"))
	if code != 1 {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{"com.ex:app:1", "org.corp:corp-parent:7  ✗ NOT FOUND", "relativePath: empty", "corp-parent-7.pom: not there", "offline"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestRemoteThroughMirrorWithCredentials(t *testing.T) {
	d := t.TempDir()
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/maven/org/corp/corp-parent/7/corp-parent-7.pom":
			w.Write([]byte(pom("org.corp:corp-parent:7", "", "")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	write(t, filepath.Join(d, "settings.xml"), `<settings>
  <mirrors><mirror><id>corp</id><mirrorOf>*</mirrorOf><url>`+srv.URL+`/maven</url></mirror></mirrors>
  <servers><server><id>corp</id><username>u</username><password>p</password></server></servers>
</settings>`)
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("org.corp:corp-parent:7", "<relativePath/>"), ""))
	out, errs, code := pomtree(t, d, filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, srv.URL+"/maven/org/corp/corp-parent/7/corp-parent-7.pom") {
		t.Fatalf("code %d:\n%s%s", code, out, errs)
	}
	if auth == "" {
		t.Error("no credentials sent to the mirror")
	}
}

func TestRemoteSnapshot(t *testing.T) {
	d := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/org/corp/p/2-SNAPSHOT/maven-metadata.xml":
			w.Write([]byte(`<metadata><versioning><snapshotVersions>
<snapshotVersion><extension>jar</extension><value>2-20260101.120000-3</value></snapshotVersion>
<snapshotVersion><extension>pom</extension><value>2-20260101.120000-3</value></snapshotVersion>
</snapshotVersions></versioning></metadata>`))
		case "/org/corp/p/2-SNAPSHOT/p-2-20260101.120000-3.pom":
			w.Write([]byte(pom("org.corp:p:2-SNAPSHOT", "", "")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("org.corp:p:2-SNAPSHOT", "<relativePath/>"), ""))
	out, errs, code := pomtree(t, d, "-repo", srv.URL, filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, "p-2-20260101.120000-3.pom") {
		t.Fatalf("code %d:\n%s%s", code, out, errs)
	}
}

func TestRevisionFromMavenConfig(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, ".mvn", "maven.config"), "-Drevision=3.1 -B")
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:root:${revision}", "", ""))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:${revision}", parent("com.ex:root:${revision}", ""), ""))
	out, errs, code := pomtree(t, d, filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, "com.ex:app:3.1") || !strings.Contains(out, "com.ex:root:3.1") {
		t.Fatalf("code %d:\n%s%s", code, out, errs)
	}
	// -D beats maven.config.
	out, _, _ = pomtree(t, d, "-Drevision=4", filepath.Join(d, "app"))
	if !strings.Contains(out, "com.ex:root:4") {
		t.Errorf("-D didn't win:\n%s", out)
	}
}

func TestUnsetParentProperty(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:root:${revision}", ""), ""))
	out, _, code := pomtree(t, d, "-o", filepath.Join(d, "app"))
	if code != 1 || !strings.Contains(out, "give it with -D") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestLoop(t *testing.T) {
	d := t.TempDir()
	m2 := filepath.Join(d, "m2")
	write(t, repoPath(m2, "com.ex:a:1"), pom("com.ex:a:1", parent("com.ex:b:1", ""), ""))
	write(t, repoPath(m2, "com.ex:b:1"), pom("com.ex:b:1", parent("com.ex:a:1", ""), ""))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:a:1", "<relativePath/>"), ""))
	out, _, code := pomtree(t, d, "-o", filepath.Join(d, "app"))
	if code != 1 || !strings.Contains(out, "loop") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestWhyProperty(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:root:1", "", "<properties><lib.version>1.0</lib.version></properties>"))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:root:1", ""), "<properties><lib.version>2.0</lib.version></properties>"))
	out, _, code := pomtree(t, d, "-why", "lib.version", filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, "${lib.version} = 2.0") || !strings.Contains(out, "overridden: 1.0 in com.ex:root:1") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestWhyArtifactThroughNestedBOMs(t *testing.T) {
	d := t.TempDir()
	m2 := filepath.Join(d, "m2")
	imp := func(gav string) string {
		p := strings.Split(gav, ":")
		return `<dependency><groupId>` + p[0] + `</groupId><artifactId>` + p[1] + `</artifactId><version>` + p[2] + `</version><type>pom</type><scope>import</scope></dependency>`
	}
	// The app imports bom-a (version from its own parent's property), which
	// imports bom-b, whose parent sets the version bom-b manages lib with.
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:root:1", "", "<properties><bom.version>5</bom.version></properties>"))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:root:1", ""),
		`<dependencyManagement><dependencies>`+imp("org.b:bom-a:${bom.version}")+`</dependencies></dependencyManagement>
<dependencies><dependency><groupId>org.lib</groupId><artifactId>lib</artifactId></dependency></dependencies>`))
	write(t, repoPath(m2, "org.b:bom-a:5"), pom("org.b:bom-a:5", "", `<dependencyManagement><dependencies>`+imp("org.b:bom-b:9")+`</dependencies></dependencyManagement>`))
	write(t, repoPath(m2, "org.b:bom-b-parent:9"), pom("org.b:bom-b-parent:9", "", "<properties><lib.version>3.3</lib.version></properties>"))
	write(t, repoPath(m2, "org.b:bom-b:9"), pom("org.b:bom-b:9", parent("org.b:bom-b-parent:9", ""),
		`<dependencyManagement><dependencies><dependency><groupId>org.lib</groupId><artifactId>lib</artifactId><version>${lib.version}</version></dependency></dependencies></dependencyManagement>`))

	out, errs, code := pomtree(t, d, "-o", "-imports", "-why", "org.lib:lib", filepath.Join(d, "app"))
	if code != 0 {
		t.Fatalf("code %d:\n%s%s", code, out, errs)
	}
	for _, want := range []string{
		"imports org.b:bom-a:5",
		"org.lib:lib: version 3.3  (${lib.version})",
		"from dependencyManagement in org.b:bom-b:9",
		"imported through org.b:bom-a:5 → org.b:bom-b:9",
		"also: dependency in com.ex:app:1, no version",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestWhyArtifactDirectBeatsManaged(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "pom.xml"), pom("com.ex:root:1", "",
		`<build><pluginManagement><plugins><plugin><artifactId>maven-surefire-plugin</artifactId><version>3.0</version></plugin></plugins></pluginManagement></build>`))
	write(t, filepath.Join(d, "app", "pom.xml"), pom("com.ex:app:1", parent("com.ex:root:1", ""),
		`<build><plugins><plugin><artifactId>maven-surefire-plugin</artifactId><version>3.5</version></plugin></plugins></build>`))
	out, _, code := pomtree(t, d, "-why", "org.apache.maven.plugins:maven-surefire-plugin", filepath.Join(d, "app"))
	if code != 0 || !strings.Contains(out, "version 3.5") || !strings.Contains(out, "also: pluginManagement in com.ex:root:1, version 3.0") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestMirrorOf(t *testing.T) {
	ms := []Mirror{{ID: "a", MirrorOf: "*,!internal"}, {ID: "b", MirrorOf: "internal"}}
	if m := mirrorFor(Repo{"central", "https://x"}, ms); m == nil || m.ID != "a" {
		t.Errorf("central: %v", m)
	}
	if m := mirrorFor(Repo{"internal", "https://y"}, ms); m == nil || m.ID != "b" {
		t.Errorf("internal: %v", m)
	}
	if m := mirrorFor(Repo{"local", "file:///r"}, []Mirror{{ID: "e", MirrorOf: "external:*"}}); m != nil {
		t.Errorf("file repo mirrored by external:*")
	}
}
