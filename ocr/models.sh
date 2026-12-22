#!/bin/sh
# Downloads the reader's models into the directory given, each at a pinned revision and checked
# against its SHA-256; a file already there and right is kept. The Dockerfile and `make ocr-models`
# run it, so this is the only list of them.
set -eu

dir=${1:?usage: models.sh <directory>}
mkdir -p "$dir"

fetch() { # <file> <sha256> <url>
	if echo "$2  $dir/$1" | sha256sum -c - >/dev/null 2>&1; then
		return
	fi
	curl -fsSL --retry 3 -o "$dir/$1.part" "$3"
	echo "$2  $dir/$1.part" | sha256sum -c - >/dev/null || {
		echo "models.sh: $1: wrong checksum" >&2
		rm -f "$dir/$1.part"
		exit 1
	}
	mv "$dir/$1.part" "$dir/$1"
}

hf=https://huggingface.co/PaddlePaddle
det=$hf/PP-OCRv6_tiny_det_onnx/resolve/2ba1506c0380b8f0b03dd142459aac66d4421f6c
rec=$hf/PP-OCRv6_tiny_rec_onnx/resolve/2612ab37152ae0a677521bae4e1e3d4fb4cf7c30

fetch det.onnx 193bab7a04fca699a6c82e6abb5b81bdb28177f0abd4062552b04908dafb19f8 "$det/inference.onnx"
fetch rec.onnx 9ef676d6ed3c88256a2d92c640c44f25b0c40947e111b14b8be8f594091563e6 "$rec/inference.onnx"
fetch rec.yml 66170210bad538e83fff3c4a3867e547d6bf20b50d64b20347c4b913f3034ea1 "$rec/inference.yml"
