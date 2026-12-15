#!/usr/bin/env bash
# Compare slopapi with the tools it replaces, on your own code.
#
# Set the four commands as environment variables and run this script from
# the directory they should run in. Each command is run several times after a
# warm-up; the script prints the median time of each and the speedup.
#
#   OLD_SPEC='swag init --parseDependency --parseInternal --parseDepth 1 -g service/router.go -o /tmp/old-docs' \
#   NEW_SPEC='slopapi gen -o /tmp/new-docs' \
#   OLD_CLIENT='swagger generate client -q -f /tmp/old-docs/swagger.json -t /tmp/old-client' \
#   NEW_CLIENT='slopapi client -spec /tmp/new-docs/openapi.json -o /tmp/new-client/apiclient' \
#   scripts/compare.sh
#
# Uses hyperfine when it is installed; otherwise a portable timing loop.
# RUNS sets the number of timed runs (default 10).
set -euo pipefail

runs=${RUNS:-10}
: "${OLD_SPEC:?set OLD_SPEC}" "${NEW_SPEC:?set NEW_SPEC}"
: "${OLD_CLIENT:?set OLD_CLIENT}" "${NEW_CLIENT:?set NEW_CLIENT}"

# median_ms CMD: run CMD once to warm up, then $runs times; print the median
# wall time in milliseconds.
median_ms() {
	bash -c "$1" >/dev/null 2>&1 || { echo "command failed: $1" >&2; exit 1; }
	perl -MTime::HiRes=time -e '
		my ($cmd, $n) = @ARGV; my @t;
		for (1..$n) { my $s = time; system("bash", "-c", "$cmd >/dev/null 2>&1") == 0 or die "failed: $cmd\n"; push @t, (time - $s) * 1000 }
		@t = sort { $a <=> $b } @t; printf "%.1f\n", $t[int(@t / 2)];
	' "$1" "$runs"
}

compare() {
	local name=$1 old=$2 new=$3
	if command -v hyperfine >/dev/null; then
		hyperfine --warmup 1 --runs "$runs" -N --command-name "old $name" "$old" --command-name "new $name" "$new" 2>/dev/null ||
			hyperfine --warmup 1 --runs "$runs" --command-name "old $name" "$old" --command-name "new $name" "$new"
		return
	fi
	local o n
	o=$(median_ms "$old")
	n=$(median_ms "$new")
	printf '%-7s old %9.1f ms   new %8.1f ms   %6.1fx faster\n' "$name" "$o" "$n" "$(perl -e "print $o / $n")"
}

compare spec "$OLD_SPEC" "$NEW_SPEC"
compare client "$OLD_CLIENT" "$NEW_CLIENT"
