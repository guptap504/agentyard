#!/bin/sh
# Native baseline: the same rootfs and binaries, in a user-namespace chroot (no gVisor). Usage: nat.sh CMD...
cd "$(dirname "$0")"
RF=images/golang
mkdir -p $RF/workspace $RF/opt/claude $RF/opt/node $RF/gomodcache
exec unshare -Urmp --fork sh -c "mount --rbind /dev $RF/dev && mount -t proc proc $RF/proc && mount --bind ws/proj $RF/workspace && mount --bind layers/claude $RF/opt/claude && mount --bind gomodcache $RF/gomodcache && { [ -d layers/node ] && mount --bind layers/node $RF/opt/node || true; } && mount --bind /tmp $RF/tmp && exec chroot $RF /usr/bin/env -i PATH=/opt/node/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin HOME=/root LANG=C.UTF-8 \"\$@\"" sh "$@"
