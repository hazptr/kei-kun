#!/bin/sh
# Renders screens.html's scenes to the test images (`make ocr-screens`): Chromium in a container
# without network.
set -eu
cd "$(dirname "$0")"
docker run --rm --network none --user 0 --entrypoint sh -v "$PWD:/w" -w /w zenika/alpine-chrome:latest -c '
	i=1
	while [ $i -le 12 ]; do
		chromium-browser --headless --no-sandbox --disable-gpu --hide-scrollbars --force-device-scale-factor=2.6277 \
			--window-size=411,868 --screenshot=/w/$i.png "file:///w/screens.html#$i" >/dev/null 2>&1
		i=$((i + 1))
	done
	chown '"$(id -u):$(id -g)"' *.png'
