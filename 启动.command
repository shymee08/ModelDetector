#!/bin/zsh
cd "${0:A:h}" || exit 1
exec go run ./cmd/modeldetector probe
