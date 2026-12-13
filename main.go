// pomtree shows a Maven project's parent POMs: the chain up to the root,
// where each was found, and, when one can't be found, everywhere it looked.
// It also says where a property or a dependency's version comes from.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const usage = `pomtree: a Maven project's parent POMs, and where each was found.

  pomtree [flags] [pom.xml or directory]

  pomtree                         the chain from ./pom.xml up to its root
  pomtree -imports                and each POM's imported BOMs
  pomtree -why spring.version     which POMs set a property, and the value used
  pomtree -why org.slf4j:slf4j-api
                                  where a dependency's or plugin's version comes
                                  from, through imported BOMs too

Parents are looked for as Maven does: relativePath (default ../pom.xml),
the local repository, then remote ones (settings.xml's mirrors, credentials
and active profiles' repositories, the POMs' own, central). Versions like
${revision} take -D and .mvn/maven.config.

Flags:
`

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pomtree", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage); fs.PrintDefaults() }
	file := fs.String("f", "", "the POM to start from, a file or a directory (default ./pom.xml)")
	settingsPath := fs.String("s", "", "Maven's settings.xml (default ~/.m2/settings.xml)")
	localRepo := fs.String("local-repo", "", "the local repository (default settings.xml's, or ~/.m2/repository)")
	offline := fs.Bool("o", false, "offline: files and the local repository only")
	imports := fs.Bool("imports", false, "list each POM's imported BOMs (dependencyManagement, scope import)")
	why := fs.String("why", "", "a property name, or groupId:artifactId: where its value or version comes from")
	var repos, defs multi
	fs.Var(&repos, "repo", "another remote repository's URL, tried first (repeatable)")
	fs.Var(&defs, "D", "a property, name=value, as mvn -D (repeatable; -Dname=value works too)")

	// Accept mvn's -Dname=value as well as -D name=value.
	var norm []string
	for _, a := range args {
		if strings.HasPrefix(a, "-D") && len(a) > 2 && a != "-D" {
			norm = append(norm, "-D", a[2:])
		} else {
			norm = append(norm, a)
		}
	}
	if err := fs.Parse(norm); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	start := *file
	switch {
	case fs.NArg() > 1:
		fmt.Fprintln(stderr, "pomtree: one POM at a time")
		return 2
	case fs.NArg() == 1 && start != "":
		fmt.Fprintln(stderr, "pomtree: give the POM with -f or as an argument, not both")
		return 2
	case fs.NArg() == 1:
		start = fs.Arg(0)
	case start == "":
		start = "pom.xml"
	}

	settings, err := loadSettings(*settingsPath)
	if err != nil {
		fmt.Fprintf(stderr, "pomtree: settings: %v\n", err)
		return 2
	}
	r := &Resolver{
		LocalRepo: *localRepo,
		Offline:   *offline || settings.Offline,
		Mirrors:   settings.Mirrors,
		Servers:   map[string]Server{},
		CLI:       map[string]string{},
		Warn:      func(s string) { fmt.Fprintln(stderr, "pomtree: warning: "+s) },
	}
	for _, s := range settings.Servers {
		r.Servers[s.ID] = s
	}
	if r.LocalRepo == "" {
		r.LocalRepo = settings.LocalRepository
	}
	for i, u := range repos {
		r.Remotes = append(r.Remotes, Repo{fmt.Sprintf("repo-%d", i+1), u})
	}
	r.Remotes = append(r.Remotes, settings.ProfileRepos()...)

	// .mvn/maven.config's -D, then the command line's (which win).
	for k, v := range mavenConfig(start) {
		r.CLI[k] = v
	}
	for _, d := range defs {
		k, v, _ := strings.Cut(d, "=")
		r.CLI[k] = v
	}
	if v, ok := r.CLI["maven.repo.local"]; ok && *localRepo == "" {
		r.LocalRepo = v
	}
	if r.LocalRepo == "" {
		home, _ := os.UserHomeDir()
		r.LocalRepo = filepath.Join(home, ".m2", "repository")
	}

	ch, err := r.FromFile(start)
	if len(ch) == 0 {
		fmt.Fprintf(stderr, "pomtree: %v\n", err)
		return 1
	}
	printChain(stdout, r, ch, *imports)
	if err != nil {
		printError(stdout, ch, err)
		return 1
	}
	if *why != "" {
		fmt.Fprintln(stdout)
		if g, a, ok := strings.Cut(*why, ":"); ok {
			return printWhyArtifact(stdout, r, ch, g, a)
		}
		return printWhyProperty(stdout, r, ch, *why)
	}
	return 0
}

// mavenConfig is the -D settings in the .mvn/maven.config of the project
// holding start (the nearest .mvn above it).
func mavenConfig(start string) map[string]string {
	out := map[string]string{}
	dir, err := filepath.Abs(start)
	if err != nil {
		return out
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if st, err := os.Stat(filepath.Join(dir, ".mvn")); err == nil && st.IsDir() {
			data, err := os.ReadFile(filepath.Join(dir, ".mvn", "maven.config"))
			if err != nil {
				return out
			}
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
		parent := filepath.Dir(dir)
		if parent == dir {
			return out
		}
		dir = parent
	}
}

// show is a path relative to the working directory when it's under it,
// else with ~ for home; URLs as they are.
func show(p string) string {
	if strings.Contains(p, "://") {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		if wd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(wd, abs); err == nil && !strings.HasPrefix(rel, "..") {
				return rel
			}
		}
		if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(abs, home+string(filepath.Separator)) {
			return "~" + abs[len(home):]
		}
		return abs
	}
	return p
}

func indent(depth int) string {
	if depth == 0 {
		return ""
	}
	return strings.Repeat("   ", depth-1) + "└─ "
}

func printChain(w io.Writer, r *Resolver, ch Chain, imports bool) {
	bw := bufio.NewWriter(w)
	defer bw.Flush()
	for i, n := range ch {
		how := show(n.Source)
		if i > 0 && n.File != "" {
			how += " (relativePath)"
		}
		fmt.Fprintf(bw, "%s%s  %s\n", indent(i), n.Coord, how)
		if imports {
			for _, d := range n.POM.Imports() {
				c := Coord{ch.Expand(d.GroupID, r.CLI), ch.Expand(d.ArtifactID, r.CLI), ch.Expand(d.Version, r.CLI)}
				fmt.Fprintf(bw, "%s   imports %s\n", strings.Repeat("   ", i), c)
			}
		}
	}
}

func printError(w io.Writer, ch Chain, err error) {
	depth := len(ch)
	var nf *NotFound
	if errors.As(err, &nf) {
		fmt.Fprintf(w, "%s%s  ✗ NOT FOUND\n", indent(depth), nf.Coord)
		fmt.Fprintf(w, "\n%s's parent couldn't be found. Looked in:\n", nf.Child)
		for _, a := range nf.Attempts {
			fmt.Fprintf(w, "  %s: %s\n", show(a.Where), a.Result)
		}
		return
	}
	fmt.Fprintf(w, "\n✗ %v\n", err)
}

func printWhyProperty(w io.Writer, r *Resolver, ch Chain, k string) int {
	defs := r.WhyProperty(ch, k)
	cli, fromCLI := r.CLI[k]
	if len(defs) == 0 && !fromCLI {
		if v, ok := ch.Lookup(r.CLI)(k); ok {
			fmt.Fprintf(w, "${%s} = %s (built in)\n", k, v)
			return 0
		}
		fmt.Fprintf(w, "${%s} isn't set by any of these POMs, -D or .mvn/maven.config\n", k)
		return 1
	}
	if fromCLI {
		fmt.Fprintf(w, "${%s} = %s, from -D or .mvn/maven.config (which beat the POMs)\n", k, ch.Expand(cli, r.CLI))
	} else {
		fmt.Fprintf(w, "${%s} = %s\n", k, ch.Expand(defs[0].Value, r.CLI))
	}
	for i, d := range defs {
		mark := "  overridden: "
		if i == 0 && !fromCLI {
			mark = "  in effect:  "
		}
		fmt.Fprintf(w, "%s%s in %s (%s)\n", mark, d.Value, d.In.Coord, show(d.In.Source))
	}
	return 0
}

func printWhyArtifact(w io.Writer, r *Resolver, ch Chain, g, a string) int {
	all, win := r.WhyArtifact(ch, g, a)
	ga := g + ":" + a
	if win == nil {
		if len(all) == 0 {
			fmt.Fprintf(w, "%s isn't declared in these POMs or their imported BOMs\n", ga)
			if g == "org.apache.maven.plugins" {
				fmt.Fprintln(w, "(Maven's own plugins get a default version from Maven itself.)")
			}
			return 1
		}
		fmt.Fprintf(w, "%s: declared, but no version in these POMs or their imported BOMs\n", ga)
	} else {
		v := win.Version
		if win.Raw != win.Version {
			v += "  (" + win.Raw + ")"
		}
		fmt.Fprintf(w, "%s: version %s\n  from %s in %s (%s)\n", ga, v, win.Kind, win.In.Coord, show(win.In.Source))
		if len(win.Via) > 0 {
			parts := make([]string, len(win.Via))
			for i, c := range win.Via {
				parts[i] = c.String()
			}
			fmt.Fprintf(w, "  imported through %s\n", strings.Join(parts, " → "))
		}
	}
	for _, f := range all {
		if win != nil && f.In.Coord == win.In.Coord && f.Kind == win.Kind && len(f.Via) == len(win.Via) {
			continue
		}
		v := "no version"
		if f.Raw != "" {
			v = "version " + f.Version
			if f.Raw != f.Version {
				v += " (" + f.Raw + ")"
			}
		}
		fmt.Fprintf(w, "  also: %s in %s, %s\n", f.Kind, f.In.Coord, v)
	}
	return 0
}
