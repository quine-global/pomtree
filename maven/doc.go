// Package maven is what Maven does with POMs, written down: how it reads
// them, finds a project's parents, builds the effective model (inheritance,
// profiles, dependency management, imported BOMs, properties), orders
// versions, and resolves dependencies (mediation, scopes, exclusions,
// relocations). It's checked against Maven itself by the tests in pomtree's
// main package (testdata/world).
//
// It reads nothing on its own: no network, no repository, no disk, no
// environment. What it needs from outside comes through a Source (POMs and
// version lists) and an Env (-D, -P, the JDK, the OS, the environment).
// pomtree's main package supplies both, and does all the printing.
package maven
