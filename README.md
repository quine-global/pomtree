# pomtree

A Maven project's parent POMs: the chain up to its root, where each one was
found, and, when one can't be, everywhere it looked. Maven itself has no
command for the chain, and when a parent won't resolve it stops before
showing anything ("Non-resolvable parent POM").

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

    pomtree [flags] [pom.xml or directory]
      -imports          each POM's imported BOMs
      -why NAME         which POMs set a property, and the value used
      -why GROUP:ARTIFACT
                        where a dependency's or plugin's version comes from:
                        the dependency itself, its management up the chain,
                        or an imported BOM (nested ones too)
      -D name=value     a property, as mvn -D (-Dname=value works too)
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

Not handled: encrypted passwords (settings-security.xml), parent version
ranges, and profile activation in POMs (profiles' properties and
dependencies are ignored). Checked against `mvn help:effective-pom` on a
Spring Boot project: the same versions.
