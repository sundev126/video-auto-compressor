#!/bin/sh
set -eu

# An explicit non-root Docker user already has its final credentials.
if [ "$(id -u)" != 0 ]; then
    exec /usr/local/bin/vac "$@"
fi

uid=${PUID:-1000}
gid=${PGID:-1000}
for value in "$uid" "$gid"; do
    case "$value" in
        ''|*[!0-9]*) echo "PUID and PGID must be numeric IDs" >&2; exit 1 ;;
    esac
    if ! [ "$value" -ge 0 ] || ! [ "$value" -lt 4294967295 ]; then
        echo "PUID and PGID must be in the range 0..4294967294" >&2
        exit 1
    fi
done
if { [ "$uid" -eq 0 ] && [ "$gid" -ne 0 ]; } || { [ "$uid" -ne 0 ] && [ "$gid" -eq 0 ]; }; then
    echo "PUID and PGID must both be 0 to run VAC as root" >&2
    exit 1
fi

groups=
add_group() {
    case "$1" in 0|"$gid") return ;; esac
    case ",$groups," in *,"$1",*) return ;; esac
    groups=${groups:+$groups,}$1
}

# Preserve explicit Docker --group-add grants without inheriting group 0.
for group in $(id -G); do
    add_group "$group"
done
for node in /dev/dri/renderD*; do
    [ -c "$node" ] || continue
    group=$(stat -Lc %g "$node") || continue
    add_group "$group"
done

group_option=--clear-groups
if [ -n "$groups" ]; then
    group_option="--groups=$groups"
    echo "VAC supplementary groups: $groups"
fi
exec setpriv --reuid="$uid" --regid="$gid" "$group_option" --no-new-privs /usr/local/bin/vac "$@"
