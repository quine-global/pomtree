package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestMatchesMaven resolves testdata/world/app and compares with what
// mvn dependency:list and dependency:tree said (testdata/world/expected,
// made by regen.sh), nesting and order included.
func TestMatchesMaven(t *testing.T) {
	repo, err := filepath.Abs("testdata/world/repo")
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := os.ReadFile("testdata/world/app/pom.xml")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		"default":  nil,
		"withprop": {"-Dwithprop"},
		"nojdk":    {"-P!p-jdk"},
		"oldjdk":   {"-Pp-oldjdk"},
	}
	box := strings.NewReplacer("├─ ", "+- ", "└─ ", `\- `, "│  ", "|  ")
	notes := regexp.MustCompile(` \((version|scope|relocated|optional)[^\n]*\)$`)
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			write(t, filepath.Join(d, "app", "pom.xml"), strings.ReplaceAll(string(tmpl), "@REPO@", repo))
			write(t, filepath.Join(d, "settings.xml"), "<settings/>")
			args := func(cmd string, more ...string) []string {
				a := []string{cmd, "-s", filepath.Join(d, "settings.xml"), "-local-repo", filepath.Join(d, "m2"), "-o=false", "-Djava.version=21.0.1"}
				a = append(a, more...)
				return append(append(a, extra...), filepath.Join(d, "app"))
			}

			var out, errb bytes.Buffer
			if code := run(args("deps", "-flat"), &out, &errb); code != 0 {
				t.Fatalf("deps -flat: %d %s", code, errb.String())
			}
			if errb.Len() > 0 {
				t.Logf("warnings: %s", errb.String())
			}
			want, _ := os.ReadFile(filepath.Join("testdata/world/expected", name+".list"))
			got := strings.Split(strings.TrimSpace(out.String()), "\n")
			exp := strings.Split(strings.TrimSpace(string(want)), "\n")
			sort.Strings(got)
			sort.Strings(exp)
			if strings.Join(got, "\n") != strings.Join(exp, "\n") {
				t.Errorf("list differs from Maven's:\n--- pomtree\n%s\n--- mvn\n%s", strings.Join(got, "\n"), strings.Join(exp, "\n"))
			}

			out.Reset()
			if code := run(args("deps"), &out, &errb); code != 0 {
				t.Fatalf("deps: %d %s", code, errb.String())
			}
			var lines []string
			for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
				lines = append(lines, notes.ReplaceAllString(box.Replace(l), ""))
			}
			want, _ = os.ReadFile(filepath.Join("testdata/world/expected", name+".tree"))
			if strings.Join(lines, "\n") != strings.TrimSpace(string(want)) {
				t.Errorf("tree differs from Maven's:\n--- pomtree\n%s\n--- mvn\n%s", strings.Join(lines, "\n"), want)
			}
		})
	}
}
