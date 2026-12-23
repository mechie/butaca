#!/bin/sh
# Prints every CodeRabbit finding on a pull request of this repo: those in
# its reviews' bodies, then those on lines, with how many each review
# counts. usage: findings.sh NUMBER [SINCE, as 2026-01-31T12:00:00Z]
set -eu
pr=${1:?usage: findings.sh NUMBER [SINCE]}
since=${2:-}
api="repos/{owner}/{repo}/pulls/$pr"
plain() {
	sed -E -e 's/<picture>.*<\/picture>//g' -e 's/<!--.*-->//g' -e 's/<[^>]*>//g' -e 's/&nbsp;//g' | grep -v '^[[:space:]]*$' || true
}

for id in $(gh api --paginate "$api/reviews" --jq ".[] | select(.user.login == \"coderabbitai[bot]\" and .submitted_at >= \"$since\") | .id"); do
	gh api "$api/reviews/$id" --jq '"==== review \(.id), \(.submitted_at), of \(.commit_id[0:7])"'
	body=$(gh api "$api/reviews/$id" --jq .body)
	echo "$body" | sed -nE 's/.*<summary>.* · ([0-9]+)<\/summary>.*/\1/p' | awk '{ n += $1 } END { print "it counts " n + 0 " findings, below or on lines" }'
	# What follows the checkbox repeats some of them, as a prompt.
	echo "$body" | sed '/autofix_checkbox_start/,$d' | plain
done
gh api --paginate "$api/comments" --jq ".[] | select(.user.login == \"coderabbitai[bot]\" and .in_reply_to_id == null and .created_at >= \"$since\")
	| \"==== comment \(.id), \(.path):\(.line // .original_line)\n\" + (.body | split(\"<!-- ai-agent-prompt:start\")[0])" | plain
