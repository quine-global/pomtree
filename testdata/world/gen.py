# Builds testdata/world: a file:// Maven repository of small artifacts (repo/)
# and a project using it (app/pom.xml, its repository given as file://@REPO@),
# covering how Maven resolves: conflicts, scopes, exclusions, management,
# a BOM, a range, a relocation, a classifier, profiles. regen.sh runs it.
import os, sys, zipfile
root = sys.argv[1]
repo = os.path.join(root, "repo")

def dep(gav, scope=None, optional=False, excl=(), typ=None, cls=None):
    g, a, *v = gav.split(":")
    s = f"<dependency><groupId>{g}</groupId><artifactId>{a}</artifactId>"
    if v and v[0]: s += f"<version>{v[0]}</version>"
    if typ: s += f"<type>{typ}</type>"
    if cls: s += f"<classifier>{cls}</classifier>"
    if scope: s += f"<scope>{scope}</scope>"
    if optional: s += "<optional>true</optional>"
    if excl:
        s += "<exclusions>" + "".join(f"<exclusion><groupId>{e.split(':')[0]}</groupId><artifactId>{e.split(':')[1]}</artifactId></exclusion>" for e in excl) + "</exclusions>"
    return s + "</dependency>"

def pom(gav, deps=(), mgmt=(), parent=None, extra="", packaging="jar"):
    g, a, v = gav.split(":")
    p = ""
    if parent:
        pg, pa, pv = parent.split(":")
        p = f"<parent><groupId>{pg}</groupId><artifactId>{pa}</artifactId><version>{pv}</version><relativePath/></parent>"
    m = f"<dependencyManagement><dependencies>{''.join(mgmt)}</dependencies></dependencyManagement>" if mgmt else ""
    return f"""<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>{p}
<groupId>{g}</groupId><artifactId>{a}</artifactId><version>{v}</version><packaging>{packaging}</packaging>
{extra}{m}<dependencies>{''.join(deps)}</dependencies></project>"""

def put(gav, content, jar=True, classifiers=()):
    g, a, v = gav.split(":")
    d = os.path.join(repo, *g.split("."), a, v)
    os.makedirs(d, exist_ok=True)
    open(os.path.join(d, f"{a}-{v}.pom"), "w").write(content)
    for c in ([None] if jar else []) + list(classifiers):
        name = f"{a}-{v}.jar" if c is None else f"{a}-{v}-{c}.jar"
        with zipfile.ZipFile(os.path.join(d, name), "w") as z:
            z.writestr("META-INF/MANIFEST.MF", "Manifest-Version: 1.0\n")

def meta(ga, versions):
    g, a = ga.split(":")
    d = os.path.join(repo, *g.split("."), a)
    os.makedirs(d, exist_ok=True)
    vs = "".join(f"<version>{v}</version>" for v in versions)
    open(os.path.join(d, "maven-metadata.xml"), "w").write(
        f"<metadata><groupId>{g}</groupId><artifactId>{a}</artifactId><versioning><versions>{vs}</versions></versioning></metadata>")

T = "t.w"
# Conflict, nearest wins: app→a→c:1 (depth 2) beats app→b→d→c:2 (depth 3).
put(f"{T}:c:1", pom(f"{T}:c:1"))
put(f"{T}:c:2", pom(f"{T}:c:2"))
put(f"{T}:d:1", pom(f"{T}:d:1", [dep(f"{T}:c:2")]))
# Tie at depth 2: a's e:1 is declared before b's e:2.
put(f"{T}:e:1", pom(f"{T}:e:1"))
put(f"{T}:e:2", pom(f"{T}:e:2"))
# a: test, provided and optional dependencies, none followed.
for x in ["t", "pr", "o"]:
    put(f"{T}:{x}:1", pom(f"{T}:{x}:1"))
put(f"{T}:a:1", pom(f"{T}:a:1", [dep(f"{T}:c:1"), dep(f"{T}:e:1"), dep(f"{T}:t:1", "test"), dep(f"{T}:pr:1", "provided"), dep(f"{T}:o:1", optional=True)]))
put(f"{T}:b:1", pom(f"{T}:b:1", [dep(f"{T}:d:1"), dep(f"{T}:e:2"), dep(f"{T}:gone:1"), dep(f"{T}:wild:1")]))
put(f"{T}:gone:1", pom(f"{T}:gone:1", [dep(f"{T}:c:2")]))
put(f"{T}:wild:1", pom(f"{T}:wild:1"))
# Scopes: runtime and test parents pass their scope down.
put(f"{T}:rc:1", pom(f"{T}:rc:1"))
put(f"{T}:r:1", pom(f"{T}:r:1", [dep(f"{T}:rc:1")]))
put(f"{T}:tc:1", pom(f"{T}:tc:1"))
put(f"{T}:tst:1", pom(f"{T}:tst:1", [dep(f"{T}:tc:1")]))
# Widening: w first reached as runtime (depth 2, via r2), then as compile (depth 3).
put(f"{T}:w:1", pom(f"{T}:w:1"))
put(f"{T}:r2:1", pom(f"{T}:r2:1", [dep(f"{T}:w:1")]))
put(f"{T}:k:1", pom(f"{T}:k:1", [dep(f"{T}:k2:1")]))
put(f"{T}:k2:1", pom(f"{T}:k2:1", [dep(f"{T}:w:1")]))
# Management: m asked for 1, managed to 2; ms managed to scope runtime.
put(f"{T}:m:1", pom(f"{T}:m:1")); put(f"{T}:m:2", pom(f"{T}:m:2"))
put(f"{T}:ms:1", pom(f"{T}:ms:1"))
put(f"{T}:usesm:1", pom(f"{T}:usesm:1", [dep(f"{T}:m:1"), dep(f"{T}:ms:1")]))
# A BOM managing bv's version; bv used without one.
put(f"{T}:bv:3", pom(f"{T}:bv:3"))
put(f"{T}:bom:1", pom(f"{T}:bom:1", mgmt=[dep(f"{T}:bv:3")], packaging="pom"), jar=False)
# A range: [1.0,2.0) of v, with 1.0, 1.5, 2.0 available.
for v in ["1.0", "1.5", "2.0"]:
    put(f"{T}:v:{v}", pom(f"{T}:v:{v}"))
meta(f"{T}:v", ["1.0", "1.5", "2.0"])
put(f"{T}:ranged:1", pom(f"{T}:ranged:1", [dep(f"{T}:v:[1.0,2.0)")]))
# Relocation: old:1 → nu:1.
put(f"{T}:nu:1", pom(f"{T}:nu:1"))
put(f"{T}:old:1", pom(f"{T}:old:1", extra=f"<distributionManagement><relocation><artifactId>nu</artifactId></relocation></distributionManagement>"), jar=False)
# A classifier, and profile-added ones.
put(f"{T}:cl:1", pom(f"{T}:cl:1"), classifiers=["natives"])
for x in ["byprop", "byjdk", "bydefault", "notjdk"]:
    put(f"{T}:{x}:1", pom(f"{T}:{x}:1"))
# A dependency whose own profile (activeByDefault) adds a dependency.
put(f"{T}:pd:1", pom(f"{T}:pd:1"))
put(f"{T}:withprof:1", pom(f"{T}:withprof:1", extra=f"<profiles><profile><id>x</id><activation><activeByDefault>true</activeByDefault></activation><dependencies>{dep(f'{T}:pd:1')}</dependencies></profile></profiles>"))
# The project's parent: an inherited dependency and a property.
put(f"{T}:inh:1", pom(f"{T}:inh:1"))
put(f"{T}:parent:1", pom(f"{T}:parent:1", [dep(f"{T}:inh:1")], packaging="pom", extra="<properties><m.version>2</m.version></properties>"), jar=False)

profiles = f"""<profiles>
<profile><id>p-prop</id><activation><property><name>withprop</name></property></activation><dependencies>{dep(f'{T}:byprop:1')}</dependencies></profile>
<profile><id>p-jdk</id><activation><jdk>[11,)</jdk></activation><dependencies>{dep(f'{T}:byjdk:1')}</dependencies></profile>
<profile><id>p-oldjdk</id><activation><jdk>1.6</jdk></activation><dependencies>{dep(f'{T}:notjdk:1')}</dependencies></profile>
<profile><id>p-default</id><activation><activeByDefault>true</activeByDefault></activation><dependencies>{dep(f'{T}:bydefault:1')}</dependencies></profile>
</profiles>"""
repos = "<repositories><repository><id>world</id><url>file://@REPO@</url></repository></repositories>"
app = pom("t.app:app:1", [
    dep(f"{T}:a:1"), dep(f"{T}:b:1", excl=[f"{T}:gone", f"*:wild"]),
    dep(f"{T}:r:1", "runtime"), dep(f"{T}:tst:1", "test"),
    dep(f"{T}:r2:1", "runtime"), dep(f"{T}:k:1"),
    dep(f"{T}:usesm:1"), dep(f"{T}:bv"), dep(f"{T}:ranged:1"), dep(f"{T}:old:1"),
    dep(f"{T}:cl:1", cls="natives"), dep(f"{T}:withprof:1"),
], mgmt=[dep(f"{T}:m:${{m.version}}"), dep(f"{T}:ms:1", "runtime"), dep(f"{T}:bom:1", "import", typ="pom")],
   parent=f"{T}:parent:1", extra=repos + profiles)
os.makedirs(os.path.join(root, "app"), exist_ok=True)
open(os.path.join(root, "app", "pom.xml"), "w").write(app)
print("ok")
