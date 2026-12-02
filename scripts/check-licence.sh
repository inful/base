#!/bin/sh
# Check that every Go file has the licence header.
#
# The CI runs this on every push, and the release runs it before it
# builds: a file without the header is a file that cannot be published.
#
# grep -L exits 1 when every file has the header, and that would end the
# script under `set -e`. The exit code is not the answer here; the list is.
set -eu

missing=$(grep -L "SPDX-License-Identifier" $(find . -name '*.go' -not -path './.git/*') || true)
if [ -n "$missing" ]; then
	echo "these files have no licence header:"
	echo "$missing"
	exit 1
fi
