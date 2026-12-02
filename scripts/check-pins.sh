#!/bin/sh
# Check that the two pins of the shared hooks are the same version.
#
# The reusable workflow is pinned by the commit of a tag: GitHub needs a
# commit, and a tag can be moved. The remote of the hooks is pinned by
# the tag: lefthook clones it with --branch, and a commit is not a
# branch. The two have to be the same version, or the hooks that run on
# the machine and the hooks the CI checks are not the same ones.
#
# Dependabot moves the pin of the workflow and knows nothing about a git
# remote, so this check is what holds them together. The CI runs it on
# every push.
set -eu

workflow=$(sed -n 's|.*consumer-validate\.yml@[0-9a-f]*.* \(v[0-9.]*\).*|\1|p' .github/workflows/lefthook-validate.yml)
hooks=$(sed -n 's|.*ref: \(v[0-9.]*\).*|\1|p' lefthook.yml)

if [ "$workflow" != "$hooks" ]; then
	echo "the pins of the shared hooks are not the same version: the workflow has '$workflow', the hooks have '$hooks'"
	exit 1
fi

echo "the pins of the shared hooks are the same version: $workflow"
