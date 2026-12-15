#!/usr/bin/env bash
# Classify the full ref. Emit only validated, single-line action outputs.
set -euo pipefail
export LC_ALL=C
event=$1 ref=$2 sha=$3
[[ $event == push && $ref == refs/tags/* && $sha =~ ^[0-9a-f]{40}$ ]] || exit 0
tag=${ref#refs/tags/}
number='(0|[1-9][0-9]*)'
version="v$number[.]$number[.]$number"
(( ${#tag} <= 128 )) || exit 0
if [[ $tag =~ ^${version}$ ]]; then
  kind=stable
  alias=latest
elif [[ $tag =~ ^${version}-rc[.]${number}$ ]]; then
  kind=rc
  alias=sha-$sha
else
  exit 0
fi
printf 'kind=%s\nversion=%s\nalias=%s\n' "$kind" "$tag" "$alias"
