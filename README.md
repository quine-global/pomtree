# pomtree

A Maven project's parents and dependencies, and where each one came from.

- `pomtree` (or `pomtree parents`): the parent POMs up to the root, where
  each was found, and, when one can't be, everywhere it looked. Maven has no
  command for the chain, and when a parent won't resolve it stops before
  showing anything ("Non-resolvable parent POM").
- `pomtree deps`: the resolved dependencies, as `mvn dependency:tree` (the
  same tree), with why a version or scope isn't the one asked for;
  `-verbose` shows what lost, `-flat` a list as `mvn dependency:list`,
  `-scope compile|runtime|test` one classpath.
- `pomtree why groupId:artifactId`: the version and scope used, where each
  comes from (the dependency, the project's management and which POM or BOM
  holds it, or the nearest path), and every path to it, with what lost and
  why. `pomtree why NAME`: a property's value, from which POM or profile.

```
$ pomtree why t.w:c
t.w:c → 1, scope compile
  version: the nearest one (depth 2) wins; it asks for 1
  reached by:
    t.w:a:1 → t.w:c:1  [asks 1, used]
    t.w:b:1 → t.w:d:1 → t.w:c:2  [asks 2, not used: conflict with 1 (nearer, or declared first)]
```

    $ pomtree
    com.ex:demo:1  pom.xml
    └─ org.springframework.boot:spring-boot-starter-parent:3.3.0  https://repo.maven.apache.org/maven2/…
       └─ org.springframework.boot:spring-boot-dependencies:3.3.0  https://repo.maven.apache.org/maven2/…

    $ pomtree -why com.fasterxml.jackson.core:jackson-databind
    com.fasterxml.jackson.core:jackson-databind: version 2.17.1  (${jackson.version.databind})
      from dependencyManagement in com.fasterxml.jackson:jackson-bom:2.17.1 (…)
      imported through com.fasterxml.jackson:jackson-bom:2.17.1

When a parent is missing:

    com.ex:app:1  app/pom.xml
    └─ org.corp:corp-parent:7  ✗ NOT FOUND

    com.ex:app:1's parent couldn't be found. Looked in:
      ../pom.xml: is com.ex:aggregator:1, not the parent
      ~/.m2/repository/org/corp/corp-parent/7/corp-parent-7.pom: not there
      https://repo.maven.apache.org/maven2/org/corp/…/corp-parent-7.pom: 404, not there

## Use

    go install github.com/quine-global/pomtree@latest   # or: go build

    pomtree [parents|deps|why TARGET] [flags] [pom.xml or directory]
      -imports          parents: each POM's imported BOMs
      -why NAME         which POMs set a property, and the value used
      -why GROUP:ARTIFACT
                        where a dependency's or plugin's version comes from:
                        the dependency itself, its management up the chain,
                        or an imported BOM (nested ones too)
      -D name=value     a property, as mvn -D (-Dname=value works too)
      -P a,!b           profiles on or off, as mvn -P
      -o                offline: files and the local repository only
      -s FILE           settings.xml (default ~/.m2/settings.xml)
      -local-repo DIR   the local repository
      -repo URL         another remote repository, tried first

## How it looks for a parent

As Maven does: `relativePath` (default `../pom.xml`; an empty
`<relativePath/>` skips it), checked to be the right artifact; then the
local repository (settings.xml's `localRepository`, `-Dmaven.repo.local`, or
`~/.m2/repository`); then remote repositories: active settings profiles',
the POMs' own `<repositories>`, then central, each through its mirror
(`mirrorOf`: `*`, `external:*`, ids, `!id`) with its `<server>` credentials.
Remote `-SNAPSHOT`s go through `maven-metadata.xml`. Parent versions like
`${revision}` take `-D` and `.mvn/maven.config`.

It only reads: nothing is written to the local repository.

## How it resolves dependencies

As Maven 3: each POM's effective model first (its parents; its profiles,
on by `-P`, JDK, OS, `-D` property, file, or `activeByDefault` when no other
of that POM is; properties; dependencies and their management merged down
the chain, then imported BOMs in order); then breadth first from the
project: of several versions of one dependency the nearest wins, then the
first declared; the project's management overrides transitive versions and
scopes; dependencies' test, provided and optional dependencies aren't
followed; exclusions (`*` too) apply below where they're declared; scopes
derive down the path and widen when a dependency is reached several ways;
ranges take the highest version available; relocations are followed.

**Checked against Maven:** `go test` compares `deps` with
`mvn dependency:tree` and `dependency:list` on `testdata/world`, a project
and repository with each of those cases, four ways (profiles on and off);
`testdata/world/regen.sh` regenerates it with mvn. A Spring Boot web
project gave the same tree as well.

## The code

What Maven does is in the `maven` package: reading POMs and settings,
finding parents, the effective model, profile activation, version order and
ranges, dependency resolution. It does no I/O; it reads through a `Source`
(POMs, version lists) and an `Env` (`-D`, `-P`, the JDK, the OS). The main
package is pomtree itself: the command line (`main.go`), this machine's
disk, repositories and JDK (`host.go`), and what's printed (`output.go`).

Not handled: encrypted passwords (settings-security.xml), parent version
ranges, OS-version profile activation, Maven 4's differences.
