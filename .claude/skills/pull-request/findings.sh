#!/bin/sh
# Prints every CodeRabbit finding on a pull request of this repo: those in
# its reviews' bodies, with how many each counts, then those on lines and
# its replies there.
# usage: findings.sh NUMBER [SINCE, as 2026-01-31T12:00:00Z]
set -eu
pr=${1:?usage: findings.sh NUMBER [SINCE]}
since=${2:-}
api="repos/{owner}/{repo}/pulls/$pr"
plain() {
	sed -E -e 's/<picture>.*<\/picture>//g' -e 's/<!--.*-->//g' -e 's/<\/?(a|blockquote|br|dd|details|div|dl|h6|i|img|li|ol|ul|source|strong|sub|summary)( [^>]*)?\/?>//g' -e 's/&nbsp;//g' | grep -v '^[[:space:]]*$' || true
}

ids=$(gh api --paginate "$api/reviews" --jq ".[] | select(.user.login == \"coderabbitai[bot]\" and .submitted_at >= \"$since\") | .id")
comments=$(gh api --paginate "$api/comments" --jq ".[] | select(.user.login == \"coderabbitai[bot]\" and .created_at >= \"$since\")
	| \"==== comment \(.id)\(if .in_reply_to_id then \" in the thread of \(.in_reply_to_id)\" else \"\" end), \(.path):\(.line // .original_line)\n\" + (.body | split(\"<!-- ai-agent-prompt:start\")[0])")

for id in $ids; do
	gh api "$api/reviews/$id" --jq '"==== review \(.id), \(.submitted_at), of \(.commit_id[0:7])"'
	body=$(gh api "$api/reviews/$id" --jq .body)
	printf '%s\n' "$body" | sed -nE 's/.*<summary>.* · ([0-9]+)<\/summary>.*/\1/p' | awk '{ n += $1 } END { print "it counts " n + 0 " findings, below or on lines" }'
	# What follows the checkbox repeats some of them, as a prompt.
	printf '%s\n' "$body" | sed '/autofix_checkbox_start/,$d' | plain
done
printf '%s\n' "$comments" | plain
