#!/usr/bin/env bash
# Regenerates testdata/world and Maven's answers for it (expected/), which
# main's TestMatchesMaven compares pomtree with. Needs python3 and mvn.
set -euo pipefail
cd "$(dirname "$0")"
rm -rf repo app expected && mkdir expected
python3 gen.py "$PWD" >/dev/null
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/app"
sed "s|@REPO@|$PWD/repo|" app/pom.xml > "$work/app/pom.xml"
# The cases: name, then mvn's arguments (as TestMatchesMaven's).
while read -r name args; do
  for goal in tree list; do
    (cd "$work/app" && mvn -q -Dmaven.repo.local="$work/m2" -Djava.version=21.0.1 $args \
        dependency:$goal -DoutputFile="$work/$goal.txt" >/dev/null)
  done
  perl -pe 's/\e\[[0-9;]*m//g; s/ -- .*//; s/ +\(optional\)//' "$work/tree.txt" > "expected/$name.tree"
  perl -pe 's/\e\[[0-9;]*m//g; s/^\s+//; s/ -- .*//; s/ +\(optional\)//' "$work/list.txt" | grep -E '^[^ ]+:[^ ]+:' | LC_ALL=C sort -u > "expected/$name.list"
done <<'CASES'
default
withprop -Dwithprop
nojdk -P!p-jdk
oldjdk -Pp-oldjdk
CASES
# pomtree needs only the POMs and metadata; drop the jars Maven needed.
find repo -name '*.jar' -delete
echo "regenerated: $(ls expected | wc -l) files"
