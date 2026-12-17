// pomtree shows a Maven project's parent POMs: the chain up to the root,
// where each was found, and, when one can't be found, everywhere it looked.
// It also says where a property or a dependency's version comes from.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/quine-global/pomtree/maven"
)

const usage = `pomtree: a Maven project's parents and dependencies, and where each came from.

  pomtree [parents] [flags] [pom.xml or dir]   the parent POMs, and where each was found
  pomtree deps [flags] [pom.xml or dir]        the resolved dependencies, as a tree
  pomtree why [flags] TARGET [pom.xml or dir]  where a dependency's version and scope come
                                               from, every path to it, and what lost; or a
                                               property's value (TARGET without a colon)

Parents are looked for as Maven does: relativePath (default ../pom.xml), the
local repository, then remote ones (settings.xml's mirrors, credentials and
active profiles' repositories, the POMs' own, central). Dependencies resolve as
Maven 3's do: nearest wins, then first declared; the project's dependency
management overrides transitive versions and scopes. Profiles activate by JDK,
OS, -D property, file, or -P.

Flags:
`

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	cmd := "parents"
	if len(args) > 0 {
		switch args[0] {
		case "parents", "deps", "why":
			cmd, args = args[0], args[1:]
		case "help":
			fmt.Fprint(stdout, usage)
			return 0
		}
	}
	fs := flag.NewFlagSet("pomtree "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage); fs.PrintDefaults() }
	file := fs.String("f", "", "the POM to start from, a file or a directory (default ./pom.xml)")
	settingsPath := fs.String("s", "", "Maven's settings.xml (default ~/.m2/settings.xml)")
	localRepo := fs.String("local-repo", "", "the local repository (default settings.xml's, or ~/.m2/repository)")
	offline := fs.Bool("o", false, "offline: files and the local repository only")
	imports := fs.Bool("imports", false, "parents: list each POM's imported BOMs (dependencyManagement, scope import)")
	why := fs.String("why", "", "parents: a property name, or groupId:artifactId: where its value or version comes from")
	verbose := fs.Bool("verbose", false, "deps: also show what lost (other versions, duplicates)")
	flat := fs.Bool("flat", false, "deps: a sorted list, as mvn dependency:list, instead of a tree")
	scope := fs.String("scope", "", "deps: only what's on this classpath: compile, runtime or test")
	var repos, defs, profiles multi
	fs.Var(&repos, "repo", "another remote repository's URL, tried first (repeatable)")
	fs.Var(&defs, "D", "a property, name=value, as mvn -D (repeatable; -Dname=value works too)")
	fs.Var(&profiles, "P", "profiles to activate, comma-separated; !id or -id to deactivate (as mvn -P)")

	// Accept mvn's -Dname=value and -Pa,b as well as -D name=value.
	var norm []string
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "-D") && len(a) > 2:
			norm = append(norm, "-D", a[2:])
		case strings.HasPrefix(a, "-P") && len(a) > 2:
			norm = append(norm, "-P", a[2:])
		default:
			norm = append(norm, a)
		}
	}
	// Flags may come after the positional arguments too.
	var pos []string
	for {
		if err := fs.Parse(norm); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		norm = fs.Args()[1:]
	}

	target := ""
	if cmd == "why" {
		if len(pos) == 0 {
			fmt.Fprintln(stderr, "pomtree why: what? a groupId:artifactId or a property name")
			return 2
		}
		target, pos = pos[0], pos[1:]
	}
	start := *file
	switch {
	case len(pos) > 1:
		fmt.Fprintln(stderr, "pomtree: one POM at a time")
		return 2
	case len(pos) == 1 && start != "":
		fmt.Fprintln(stderr, "pomtree: give the POM with -f or as an argument, not both")
		return 2
	case len(pos) == 1:
		start = pos[0]
	case start == "":
		start = "pom.xml"
	}
	switch *scope {
	case "", "compile", "runtime", "test":
	default:
		fmt.Fprintln(stderr, "pomtree: -scope is compile, runtime or test")
		return 2
	}

	warned := map[string]bool{}
	warn := func(format string, a ...any) {
		if s := fmt.Sprintf(format, a...); !warned[s] {
			warned[s] = true
			fmt.Fprintln(stderr, "pomtree: warning: "+s)
		}
	}
	env := hostEnv(warn)
	settings, err := loadSettings(*settingsPath, env)
	if err != nil {
		fmt.Fprintf(stderr, "pomtree: settings: %v\n", err)
		return 2
	}
	src := &repo{
		Local:   *localRepo,
		Offline: *offline || settings.Offline,
		Mirrors: settings.Mirrors,
		Servers: map[string]maven.Server{},
		warn:    warn,
	}
	r := &maven.Resolver{Src: src, Env: env, Warn: func(s string) { warn("%s", s) }}
	for _, s := range settings.Servers {
		src.Servers[s.ID] = s
	}
	if src.Local == "" {
		src.Local = settings.LocalRepository
	}
	for i, u := range repos {
		src.Remotes = append(src.Remotes, maven.Repo{ID: fmt.Sprintf("repo-%d", i+1), URL: u})
	}
	src.Remotes = append(src.Remotes, settings.ProfileRepos()...)
	for _, list := range profiles {
		for _, id := range strings.Split(list, ",") {
			id = strings.TrimSpace(id)
			switch {
			case id == "":
			case strings.HasPrefix(id, "!") || strings.HasPrefix(id, "-"):
				env.Profiles[id[1:]] = false
			default:
				env.Profiles[strings.TrimPrefix(id, "+")] = true
			}
		}
	}

	// .mvn/maven.config's -D, then the command line's (which win).
	for k, v := range mavenConfig(start) {
		env.Props[k] = v
	}
	for _, d := range defs {
		k, v, _ := strings.Cut(d, "=")
		env.Props[k] = v
	}
	if v, ok := env.Props["maven.repo.local"]; ok && *localRepo == "" {
		src.Local = v
	}
	if src.Local == "" {
		src.Local = filepath.Join(env.Home, ".m2", "repository")
	}

	ch, err := r.FromFile(start)
	if len(ch) == 0 {
		fmt.Fprintf(stderr, "pomtree: %v\n", err)
		return 1
	}
	if cmd == "parents" || err != nil {
		// Dependencies need every parent; when one is missing, show the
		// chain and what was tried instead.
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

	m := r.ModelFor(ch)
	switch cmd {
	case "deps":
		res := r.Resolve(m)
		if *flat {
			printFlat(stdout, res, *scope)
		} else {
			printDepTree(stdout, res, *scope, *verbose)
		}
		return 0
	default: // why
		if strings.Count(target, ":") == 0 {
			return printWhyModelProperty(stdout, m, target)
		}
		parts := strings.Split(target, ":")
		return printWhyDep(stdout, r, ch, m, parts[0], parts[1])
	}
}
