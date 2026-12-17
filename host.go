package main

// This machine as the maven package sees it: POMs read from disk, the local
// repository and remote ones (repo), and what profile activation and
// properties look at (hostEnv).

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/quine-global/pomtree/maven"
)

// repo is a maven.Source: files, the local repository, then remote ones.
type repo struct {
	Local   string
	Remotes []maven.Repo // before the POMs' own and central: -repo, settings profiles
	Mirrors []maven.Mirror
	Servers map[string]maven.Server
	Offline bool
	Client  *http.Client
	warn    func(format string, a ...any)

	cache map[maven.Coord]fetched
}

type fetched struct {
	pom   *maven.POM
	at    string
	tried []maven.Attempt
}

func (r *repo) File(p string) (*maven.POM, string, error) {
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		p = filepath.Join(p, "pom.xml")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, p, err
	}
	pom, err := maven.ParsePOM(data)
	return pom, p, err
}

func (r *repo) Fetch(c maven.Coord, pomRepos []maven.Repo) (*maven.POM, string, []maven.Attempt) {
	if r.cache == nil {
		r.cache = map[maven.Coord]fetched{}
	}
	f, ok := r.cache[c]
	if !ok {
		f = r.fetch(c, pomRepos)
		r.cache[c] = f
	}
	return f.pom, f.at, f.tried
}

func (r *repo) fetch(c maven.Coord, pomRepos []maven.Repo) fetched {
	var f fetched
	local := filepath.Join(r.Local, filepath.FromSlash(maven.ArtifactDir(c)), maven.POMName(c))
	if pom, _, err := r.File(local); err == nil {
		return fetched{pom: pom, at: local}
	} else if os.IsNotExist(err) {
		f.tried = append(f.tried, maven.Attempt{Where: local, Result: "not there"})
	} else {
		f.tried = append(f.tried, maven.Attempt{Where: local, Result: err.Error()})
	}
	if r.Offline {
		f.tried = append(f.tried, maven.Attempt{Where: "remote repositories", Result: "not tried: offline"})
		return f
	}
	for _, rp := range maven.Remotes(r.Remotes, pomRepos, r.Mirrors) {
		dir := rp.URL + "/" + maven.ArtifactDir(c)
		file := maven.POMName(c)
		if maven.IsSnapshot(c.Version) {
			md, err := r.get(dir+"/maven-metadata.xml", rp.ServerID)
			if err == nil {
				file, err = maven.SnapshotPOMName(c, md)
			}
			if err != nil {
				f.tried = append(f.tried, maven.Attempt{Where: rp.Label, Result: "snapshot metadata: " + err.Error()})
				continue
			}
		}
		u := dir + "/" + file
		data, err := r.get(u, rp.ServerID)
		if err != nil {
			f.tried = append(f.tried, maven.Attempt{Where: u, Result: err.Error()})
			continue
		}
		pom, err := maven.ParsePOM(data)
		if err != nil {
			f.tried = append(f.tried, maven.Attempt{Where: u, Result: err.Error()})
			continue
		}
		return fetched{pom: pom, at: u, tried: f.tried}
	}
	return f
}

func (r *repo) Versions(g, a string, pomRepos []maven.Repo) []string {
	seen := map[string]bool{}
	var out []string
	add := func(data []byte) {
		for _, v := range maven.MetadataVersions(data) {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	dir := maven.MetadataDir(g, a)
	files, _ := filepath.Glob(filepath.Join(r.Local, filepath.FromSlash(dir), "maven-metadata*.xml"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil {
			add(data)
		}
	}
	if !r.Offline {
		for _, rp := range maven.Remotes(r.Remotes, pomRepos, r.Mirrors) {
			if data, err := r.get(rp.URL+"/"+dir+"/maven-metadata.xml", rp.ServerID); err == nil {
				add(data)
			}
		}
	}
	return out
}

func (r *repo) get(u, serverID string) ([]byte, error) {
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

// hostEnv is this machine's environment; Props and Profiles are left for
// the command line to fill.
func hostEnv(warn func(format string, a ...any)) *maven.Env {
	home, _ := os.UserHomeDir()
	return &maven.Env{
		Props:    map[string]string{},
		Profiles: map[string]bool{},
		JDK:      sync.OnceValue(func() string { return jdkVersion(warn) }),
		OS:       hostOS(),
		Getenv:   os.LookupEnv,
		Home:     home,
		Exists: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
	}
}

// jdkVersion is $JAVA_HOME's version, else the java on PATH's.
func jdkVersion(warn func(format string, a ...any)) string {
	if home := os.Getenv("JAVA_HOME"); home != "" {
		if data, err := os.ReadFile(filepath.Join(home, "release")); err == nil {
			if m := regexp.MustCompile(`(?m)^JAVA_VERSION="([^"]+)"`).FindSubmatch(data); m != nil {
				return string(m[1])
			}
		}
	}
	out, err := exec.Command("java", "-XshowSettings:properties", "-version").CombinedOutput()
	if err == nil {
		if m := regexp.MustCompile(`(?m)^\s*java\.version = (\S+)`).FindSubmatch(out); m != nil {
			return string(m[1])
		}
	}
	warn("couldn't tell the JDK's version (no JAVA_HOME or java): profiles activated by <jdk> are off; set -Djava.version")
	return ""
}

// hostOS is os.name, os.arch and the families, as a JVM here reports them.
func hostOS() maven.OS {
	var o maven.OS
	switch runtime.GOOS {
	case "darwin":
		o.Name, o.Families = "Mac OS X", []string{"mac", "unix"}
	case "windows":
		o.Name, o.Families = "Windows", []string{"windows", "dos"}
	default:
		o.Name, o.Families = strings.ToUpper(runtime.GOOS[:1])+runtime.GOOS[1:], []string{"unix"}
	}
	switch runtime.GOARCH {
	case "arm64":
		o.Arch = "aarch64"
	case "amd64":
		o.Arch = "amd64"
		if runtime.GOOS == "darwin" {
			o.Arch = "x86_64"
		}
	case "386":
		o.Arch = "x86"
	default:
		o.Arch = runtime.GOARCH
	}
	return o
}

// loadSettings reads path, or ~/.m2/settings.xml when path is "". A missing
// default file is no settings; a missing named one is an error.
func loadSettings(path string, env *maven.Env) (*maven.Settings, error) {
	explicit := path != ""
	if !explicit {
		path = filepath.Join(env.Home, ".m2", "settings.xml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !explicit && os.IsNotExist(err) {
			return &maven.Settings{}, nil
		}
		return nil, err
	}
	return maven.ParseSettings(data, env)
}

// mavenConfig is the -D settings in the .mvn/maven.config of the project
// holding start (the nearest .mvn above it).
func mavenConfig(start string) map[string]string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if st, err := os.Stat(filepath.Join(dir, ".mvn")); err == nil && st.IsDir() {
			data, err := os.ReadFile(filepath.Join(dir, ".mvn", "maven.config"))
			if err != nil {
				return nil
			}
			return maven.MavenConfigProps(data)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
