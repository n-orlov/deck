#!/bin/sh
# jenkins-image.sh: on a Jenkins agent, build the CI image that ci/run.sh
# uses ($DECK_CI_IMAGE, else deck-ci:local) and make the Go cache volume
# ($DECK_CI_CACHE_VOLUME) usable by the agent's uid. Shared by Jenkinsfile,
# which keeps deck-ci:local, and Jenkinsfile.release, which names a tag of
# its own for each build.
set -eu

: "${DECK_CI_CACHE_VOLUME:?set DECK_CI_CACHE_VOLUME}"
image=${DECK_CI_IMAGE:-deck-ci:local}

docker build -t "$image" -f ci/Dockerfile ci
# The image owns /go-cache as 1000:1000; the agent runs as its own uid, so
# its cache volume is chowned to it once.
docker volume inspect "$DECK_CI_CACHE_VOLUME" >/dev/null 2>&1 ||
  docker volume create --label deck.cache=go "$DECK_CI_CACHE_VOLUME" >/dev/null
me="$(id -u):$(id -g)"
owner=$(docker run --rm --user 0 --entrypoint stat \
  --mount "type=volume,src=$DECK_CI_CACHE_VOLUME,dst=/go-cache" "$image" -c %u:%g /go-cache)
if [ "$owner" != "$me" ]; then
  echo "chowning $DECK_CI_CACHE_VOLUME from $owner to $me"
  docker run --rm --user 0 --entrypoint chown \
    --mount "type=volume,src=$DECK_CI_CACHE_VOLUME,dst=/go-cache" "$image" -R "$me" /go-cache
fi
