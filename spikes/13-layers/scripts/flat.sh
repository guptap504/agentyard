#!/bin/sh
# Today's way: everything in one build.
set -eux
sh /b/base.sh
sh /b/go.sh
