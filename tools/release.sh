#!/bin/sh
# Releases Butaca: `make release V=<x.y.z>` (docs/development.md, "Releasing").
#
# Checks the version is the next one on its line and the branch it's cut
# from is green, then points the compose files' image: ghcr.io/<repo>:<x.y.z>
# at it in a PR, waits for that PR's required checks, merges it and pushes
# the v<x.y.z> tag, from which CI publishes. Nothing is pushed before the
# plan is shown and confirmed.
#
# The branch: main for a new minor or major, or the next patch of the
# newest line; release/<x.y> for a patch of an older line (and for the
# newest line too once it exists). FROM=<branch> picks another. When an
# older line has no release/<x.y> yet, the first run creates it from the
# line's last tag and stops, for the fixes to land there first.
#
# If the merge itself then fails its tests, fix the branch and run it again:
# it tags the branch as repaired.
#
# DRY_RUN=1 stops after the plan; YES=1 skips the question. An
# interrupted run picks up where it left off when run again: the PR is
# found by its branch, chore/release-v<x.y.z>.
#
# Needs git and gh, signed in with push access to the repository.
set -eu

die() {
	printf 'release: %s\n' "$*" >&2
	exit 1
}

V=${1:-}
V=${V#v}
printf '%s\n' "$V" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' ||
	die "usage: make release V=<major>.<minor>.<patch> [FROM=<branch>] [DRY_RUN=1] [YES=1]"
TAG=v$V
MAJOR=${V%%.*}
rest=${V#*.}
MINOR=${rest%%.*}
PATCH=${rest#*.}
LINE=$MAJOR.$MINOR

command -v gh >/dev/null || die "needs gh (https://cli.github.com), signed in"
REPO=${REPO:-$(git remote get-url origin | sed -E 's#(\.git)?/*$##; s#.*[:/]([^/]+/[^/]+)$#\1#')}
OWNER=${REPO%%/*}
DEFAULT=$(gh api "repos/$REPO" --jq .default_branch)
HEAD_BRANCH=chore/release-$TAG
# The merge is by the same address as the commits made here.
EMAIL=$(git config user.email) || die "git has no user.email to commit and merge with"

# The commit of the last of these refs that origin has (a peeled tag
# after its tag), empty when it has none. Call it in an assignment, which
# set -e stops on when origin can't be read. ls-remote matches the ends
# of names (x/refs/heads/main for refs/heads/main): keep exact ones.
remote_ref() {
	out=$(git ls-remote origin "$@") || die "can't read origin's refs"
	printf '%s\n' "$out" | awk -F '\t' -v want="$*" '
		BEGIN { n = split(want, w, " "); for (i = 1; i <= n; i++) ok[w[i]] = 1 }
		$2 in ok { sha = $1 } END { print sha }'
}

# The published versions, oldest first.
REMOTE_TAGS=$(git ls-remote --tags --refs origin 'v*') || die "can't read origin's tags"
TAGS=$(printf '%s\n' "$REMOTE_TAGS" |
	sed -n 's#.*refs/tags/v\([0-9]*\.[0-9]*\.[0-9]*\)$#\1#p' |
	sort -t. -k1,1n -k2,2n -k3,3n)
printf '%s\n' "$TAGS" | grep -qx "$V" && die "$TAG is already tagged"
NEWEST=$(printf '%s\n' "$TAGS" | tail -n1)
LINE_LAST=$(printf '%s\n' "$TAGS" | grep "^$MAJOR\.$MINOR\." | tail -n1 || true)

# Only the next version: the next patch of a released line, or the next
# minor or major after the newest release.
if [ -n "$LINE_LAST" ]; then
	next=$LINE.$((${LINE_LAST##*.} + 1))
	[ "$V" = "$next" ] || die "the next release of $LINE is $next (last: v$LINE_LAST)"
elif [ -n "$NEWEST" ]; then
	nmajor=${NEWEST%%.*}
	nrest=${NEWEST#*.}
	nminor=${nrest%%.*}
	minor=$nmajor.$((nminor + 1)).0
	major=$((nmajor + 1)).0.0
	[ "$V" = "$minor" ] || [ "$V" = "$major" ] ||
		die "after v$NEWEST, a new line starts at $minor or $major"
fi
[ -n "$LINE_LAST" ] || [ "$PATCH" = 0 ] || die "a new line starts at $LINE.0"

# The branch to cut from, and the commit to create it at if it's missing.
CREATE_AT=
LINE_BRANCH=$(remote_ref "refs/heads/release/$LINE")
if [ -n "${FROM:-}" ]; then
	BASE=$FROM
elif [ -n "$LINE_BRANCH" ]; then
	BASE=release/$LINE
elif [ -z "$LINE_LAST" ] || [ "$LINE_LAST" = "$NEWEST" ]; then
	BASE=$DEFAULT
else
	BASE=release/$LINE
	CREATE_AT=v$LINE_LAST
fi

# The latest run of each check on a commit: name, status, conclusion, URL.
checks() {
	all=$(gh api --paginate "repos/$REPO/commits/$1/check-runs?per_page=100" --jq '
		.check_runs[] | [.name, .status, (.conclusion // ""), .html_url, .id] | @tsv') || die "can't read the checks of $1"
	printf '%s\n' "$all" | awk -F '\t' '
		$5 + 0 > last[$1] { last[$1] = $5 + 0; run[$1] = $1 "\t" $2 "\t" $3 "\t" $4 }
		END { for (n in run) print run[n] }'
}

# What a commit has to pass to be released: the tests, and the image being
# built for each machine and starting.
TESTS='test
e2e
image (amd64)
image (arm64)'

# tested COMMIT WHAT: it passed those. Skipped, which is enough for a pull
# request's rules, isn't.
tested() {
	runs=$(checks "$1") || exit 1
	printf '%s\n' "$TESTS" | while IFS= read -r want; do
		printf '%s\n' "$runs" | awk -F '\t' -v n="$want" '$1 == n && $3 == "success" { ok = 1 } END { exit !ok }' ||
			die "$2 ($1) has no passing '$want' check: is its CI done and green?"
	done || exit 1
}

# failed COMMIT: one of those ran on it and didn't pass.
failed() {
	runs=$(checks "$1") || exit 1
	printf '%s\n' "$runs" | awk -F '\t' -v tests="$(printf '%s' "$TESTS" | tr '\n' '|')" '
		BEGIN { n = split(tests, t, "|"); for (i = 1; i <= n; i++) want[t[i]] = 1 }
		$1 in want && $2 == "completed" && $3 != "success" { bad = 1 } END { exit !bad }'
}

# A commit is green when it's tested and no check failed or is still
# running.
green() {
	tested "$1" "$2"
	bad=$(printf '%s\n' "$runs" | awk -F '\t' '
		$2 != "completed" || $3 !~ /^(success|neutral|skipped)$/ { print "  " $1 ": " ($3 ? $3 : $2) "  " $4 }')
	[ -z "$bad" ] || die "$2 ($1) isn't green:
$bad"
}

# The checks a PR into the branch must pass: its rules', else the tests.
required() {
	r=$(gh api "repos/$REPO/rules/branches/$1" --jq '.[] |
		select(.type == "required_status_checks") | .parameters.required_status_checks[].context') || die "can't read the rules of $1"
	printf '%s\n' "${r:-$TESTS}"
}

# wait_for COMMIT CHECKS WHAT FIX waits until each check, one a line, has
# passed on a commit, and says how to go on if one fails. One that never
# starts, as when the rules name a check no workflow has, is an error soon.
wait_for() {
	start=$(date +%s)
	while :; do
		runs=$(checks "$1") || exit 1
		waiting=
		missing=
		while IFS= read -r want; do
			run=$(printf '%s\n' "$runs" | awk -F '\t' -v n="$want" '$1 == n')
			[ -n "$run" ] || missing="$missing${missing:+, }$want"
			case $(printf '%s' "$run" | cut -f2,3 | tr '\t' /) in
			completed/success | completed/neutral | completed/skipped) ;;
			completed/*) die "check '$want' failed on $3: $(printf '%s' "$run" | cut -f4)
$4" ;;
			*) waiting="$waiting${waiting:+, }$want" ;;
			esac
		done <<EOF
$2
EOF
		[ -n "$waiting" ] || break
		waited=$(($(date +%s) - start))
		[ -z "$missing" ] || [ "$waited" -lt 600 ] ||
			die "nothing has started on $3 in ten minutes for: $missing
If its CI is still waiting its turn, run this again later. If a newer push took its place, re-run it first."
		[ "$waited" -lt 3600 ] ||
			die "still waiting after an hour for: $waiting; run again to keep waiting"
		printf '\rwaiting on %s for: %s ' "$3" "$waiting"
		sleep 30
	done
	echo
}

open_pr() {
	PR_NUMBER=$(gh api "repos/$REPO/pulls" -f title="chore(release): $TAG" \
		-f head="$HEAD_BRANCH" -f base="$BASE" \
		-f body="Points the examples at $TAG. Opened by \`make release\`, which merges it and tags the merge once its checks pass." \
		--jq .number)
	echo "Opened https://github.com/$REPO/pull/$PR_NUMBER"
}

confirm() {
	[ -z "${DRY_RUN:-}" ] || {
		echo "Dry run: nothing pushed."
		exit 0
	}
	[ -n "${YES:-}" ] && return
	printf 'Go ahead? [y/N] '
	read -r answer
	case $answer in y | Y | yes) ;; *) die "stopped; nothing pushed" ;; esac
}

# A PR left by an earlier run.
PR=$(gh api "repos/$REPO/pulls?state=all&head=$OWNER:$HEAD_BRANCH" \
	--jq '.[0] | select(.) | [.number, .state, (.merged_at // ""), (.merge_commit_sha // ""), .base.ref] | @tsv')
PR_NUMBER=$(printf '%s' "$PR" | cut -f1)
PR_STATE=$(printf '%s' "$PR" | cut -f2)
PR_MERGED=$(printf '%s' "$PR" | cut -f3)
SHA=
# One that was closed unmerged says nothing of where this starts from.
if [ "$PR_STATE" = open ] || [ -n "$PR_MERGED" ]; then
	pr_base=$(printf '%s' "$PR" | cut -f5)
	[ -z "${FROM:-}" ] || [ "$FROM" = "$pr_base" ] ||
		die "PR #$PR_NUMBER ($HEAD_BRANCH) is into $pr_base, not $FROM"
	BASE=$pr_base
fi
case $BASE in
"$DEFAULT" | release/*) ;;
*) die "$BASE isn't $DEFAULT or a release/<x.y>, and CI doesn't run on what's merged into another" ;;
esac

if [ -n "$PR_MERGED" ]; then
	SHA=$(printf '%s' "$PR" | cut -f4)
	what="its merge, $SHA"
	tip=$(remote_ref "refs/heads/$BASE")
	if [ -n "$tip" ] && [ "$tip" != "$SHA" ] && failed "$SHA"; then
		[ "$(gh api "repos/$REPO/compare/$SHA...$tip" --jq .status)" = ahead ] || die "$BASE no longer has $SHA, which released $TAG"
		green "$tip" "$BASE"
		what="$BASE ($tip, green), as its merge, $SHA, failed"
		SHA=$tip
	fi
	echo "Release $TAG: PR #$PR_NUMBER is merged; tags $what."
	confirm
elif [ "$PR_STATE" = open ]; then
	echo "Release $TAG: waits for PR #$PR_NUMBER into $BASE, merges it and tags the merge."
	confirm
else
	# The bump's branch, when an earlier run pushed it.
	PUSHED=$(remote_ref "refs/heads/$HEAD_BRANCH")
	if [ -n "$PR_NUMBER" ] && [ -n "$PUSHED" ]; then
		die "PR #$PR_NUMBER ($HEAD_BRANCH) was closed unmerged; delete that branch to start over"
	fi
	PR_NUMBER=
	if [ -n "$CREATE_AT" ]; then
		# An annotated tag's commit is listed as <tag>^{}, after the tag.
		BASE_SHA=$(remote_ref "refs/tags/$CREATE_AT" "refs/tags/$CREATE_AT^{}")
	else
		BASE_SHA=$(remote_ref "refs/heads/$BASE")
	fi
	[ -n "$BASE_SHA" ] || die "no ${CREATE_AT:-branch $BASE} on origin"
	# A shallow or older checkout may lack it.
	git fetch -q origin "$BASE_SHA"
	if [ -n "$CREATE_AT" ]; then
		echo "Release $TAG patches an older line: creates $BASE from $CREATE_AT ($BASE_SHA) and stops."
		echo "→ then land the fixes in PRs into $BASE and run this again."
		# Lines tagged before release branches existed lack their CI.
		if ! git show "$BASE_SHA:.github/workflows/ci.yml" 2>/dev/null | grep -q 'release/\*\*'; then
			echo "→ $CREATE_AT's workflows predate release branches: the first PR into $BASE must bring"
			echo "  ci.yml's release/** trigger and its and site.yml's newest-tag checks from $DEFAULT,"
			echo "  or its fixes go untested and the release takes the image's latest and the demo site."
		fi
		confirm
		git push -q origin "$BASE_SHA:refs/heads/$BASE"
		echo "Created $BASE."
		exit 0
	fi
	green "$BASE_SHA" "$BASE"

	if [ -n "$PUSHED" ]; then
		git fetch -q origin "$PUSHED"
		echo "Release $TAG from $BASE ($BASE_SHA, green), with $HEAD_BRANCH from an earlier run:"
		# Without their merge base (a shallow checkout), the branch's tip.
		git --no-pager diff --color=auto "$BASE_SHA...$PUSHED" 2>/dev/null ||
			git --no-pager show --color=auto --format='%h %s' "$PUSHED"
		echo "→ opens its PR into $BASE, waits for its checks, merges it and tags the merge."
		confirm
		open_pr
	fi
fi

if [ -z "$SHA" ] && [ -z "$PR_NUMBER" ]; then
	# The bump, made in a worktree of its own so the checkout is left alone.
	WT=$(mktemp -d)
	trap 'git worktree remove --force "$WT" >/dev/null 2>&1 || true; rm -rf "$WT"' EXIT
	trap 'exit 130' INT TERM HUP
	git worktree add -q --detach "$WT" "$BASE_SHA"
	# Only image: lines: "X or later" in the docs stays as written.
	image="image:[[:space:]]*ghcr\\.io/$(printf '%s' "$REPO" | sed 's/[.]/\\./g')"
	git -C "$WT" grep -lE "$image:[0-9]+\.[0-9]+\.[0-9]+" | while IFS= read -r f; do
		sed -E "s#($image):[0-9]+\.[0-9]+\.[0-9]+#\1:$V#g" "$WT/$f" >"$WT/$f.release"
		cat "$WT/$f.release" >"$WT/$f"
		rm "$WT/$f.release"
	done
	BUMP=$(git -C "$WT" diff --stat)

	echo "Release $TAG from $BASE ($BASE_SHA, green):"
	if [ -n "$BUMP" ]; then
		git -C "$WT" --no-pager diff --color=auto
		echo "→ commits that on $HEAD_BRANCH, opens a PR into $BASE, waits for its checks, merges it and tags the merge."
	else
		echo "→ nothing names an older version; tags $BASE as it is."
	fi
	confirm

	if [ -z "$BUMP" ]; then
		SHA=$BASE_SHA
	else
		git -C "$WT" commit -qam "chore(release): $TAG"
		git -C "$WT" push -q origin "HEAD:refs/heads/$HEAD_BRANCH"
		open_pr
	fi
fi

if [ -z "$SHA" ]; then
	# Wait for the PR's required checks, then merge it.
	PR_HEAD=$(gh api "repos/$REPO/pulls/$PR_NUMBER" --jq '.node_id + " " + .head.sha')
	HEAD_SHA=${PR_HEAD#* }
	CHECKS=$(required "$BASE") || exit 1
	wait_for "$HEAD_SHA" "$CHECKS" "PR #$PR_NUMBER" \
		"Push a fix to $HEAD_BRANCH and run again, or close the PR and delete that branch to start over."
	# Through GraphQL, as REST's merge takes no author email and GitHub would
	# pick one of the account's. expectedHeadOid: merge only the head whose
	# checks passed; a newer push makes GitHub refuse.
	SHA=$(gh api graphql -f id="${PR_HEAD% *}" -f head="$HEAD_SHA" -f email="$EMAIL" -f query='
		mutation($id: ID!, $head: GitObjectID!, $email: String!) {
			mergePullRequest(input: {pullRequestId: $id, expectedHeadOid: $head, authorEmail: $email, mergeMethod: MERGE}) {
				pullRequest { mergeCommit { oid } }
			}
		}' --jq '.data.mergePullRequest.pullRequest.mergeCommit.oid // empty') ||
		die "GitHub refused the merge (see above); if $HEAD_BRANCH moved, run again to check its new head, else fix it on PR #$PR_NUMBER"
	[ -n "$SHA" ] || die "GitHub didn't say what it merged PR #$PR_NUMBER as; run again to go on from there"
	gh api -X DELETE "repos/$REPO/git/refs/heads/$HEAD_BRANCH" >/dev/null 2>&1 || true
	echo "Merged PR #$PR_NUMBER as $SHA."
fi

# What's tagged is what the tests ran on: the merge can have in it what
# landed on the branch since the pull request's own ran.
wait_for "$SHA" "$TESTS" "$BASE at $SHA" "Re-run it if it only failed by chance, and run this again. Otherwise fix $BASE, and once that's green run this again."
tested "$SHA" "$BASE"

git fetch -q origin "refs/heads/$BASE"
git cat-file -e "$SHA^{commit}" || die "can't find $SHA after fetching $BASE"
if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
	[ "$(git rev-parse "$TAG^{commit}")" = "$SHA" ] || die "a local $TAG points elsewhere: git tag -d $TAG and run again"
else
	git tag -a "$TAG" -m "$TAG" "$SHA"
fi
git push -q origin "refs/tags/$TAG"
echo "Pushed $TAG; CI publishes it: https://github.com/$REPO/actions"
