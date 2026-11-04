# Each package's share of statements run, from a merged coverage profile
# (make cover). go tool covdata percent garbles packages with none.
# Profile lines: file.go:start,end statements count
NR > 1 {
	n = split($1, parts, ":")
	pkg = parts[1]
	sub(/\/[^\/]*$/, "", pkg)
	sub(/^github\.com\/mechie\/butaca\//, "", pkg)
	all[pkg] += $2
	if ($3 > 0) run[pkg] += $2
}
END {
	for (p in all) printf "%5.1f%%  %s\n", 100 * run[p] / all[p], p
}
