#!/bin/sh
# Builds a small two-team example of rrplan scopes in DIR (default ./rrplan-scope-demo):
# a bare remote and a clone with feature1 and feature2 base branches, tickets that depend on
# each other across the features, an unscoped ticket and a topic branch that inherits its
# scope. Afterwards: cd DIR/clone && rrplan mon
set -eu
dir=${1:-rrplan-scope-demo}
rp=${RRPLAN:-rrplan}
case $rp in */*) rp=$(cd "$(dirname "$rp")" && pwd)/$(basename "$rp") ;; esac   # before cd
[ -e "$dir" ] && { echo "$dir exists" >&2; exit 1; }
mkdir -p "$dir" && cd "$dir"
export RRPLAN_ACTOR=demo RRPLAN_SCOPE=
git init -q --bare remote.git
git clone -q remote.git clone 2>/dev/null && cd clone
git config commit.gpgsign false
echo demo > README && git add README && git commit -qm "demo code" && git push -q origin HEAD:main
$rp init >/dev/null
$rp create "Unscoped housekeeping" -p P3 >/dev/null

git switch -q -c feature2-base && $rp scope feature2 >/dev/null
api=$($rp create "Shared cache API" -p P1 -t feature 2>/dev/null)
$rp start "$api" >/dev/null

git switch -q main && git switch -q -c feature1-base && $rp scope feature1 >/dev/null
epic=$($rp create "Query parser" -t epic 2>/dev/null)
parser=$($rp create "Parser on top of the cache" --parent "$epic" --dep "$api" 2>/dev/null)
lexer=$($rp create "Lexer" --parent "$epic" -p P1 2>/dev/null)
$rp create "Wire the parser into the planner" --parent "$epic" --dep "$parser,$lexer" >/dev/null 2>&1
$rp --scope feature2 create "Cache eviction uses parser statistics" --dep "$parser" >/dev/null 2>&1
$rp start "$lexer" >/dev/null
$rp sync >/dev/null

git switch -q -c feature1-lexer   # inherits feature1 on first use
echo "demo ready: cd $(pwd) && $rp mon   (branch feature1-lexer, scope feature1; 'a' shows all)"
