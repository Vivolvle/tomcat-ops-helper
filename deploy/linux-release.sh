#!/bin/bash
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077

# These values belong to the administrator-installed copy.
base=/opt/example-app
unit=example-app.service
app_health=http://127.0.0.1:8082/health
web_health=http://127.0.0.1/
tag=example-app-release
version_pattern='^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'

audit_result() {
    local code=$?
    if [[ -n $scratch ]]; then
        rm -f -- "$scratch/link"
        rmdir -- "$scratch"
    fi
    logger --socket-errors=on -t "$tag" -- "version=$version previous=$previous stage=$stage exit=$code"
}

protected_dir() {
    local dir=$1 bad
    [[ -d $dir && ! -L $dir ]] || return 1
    bad=$(find "$dir" -maxdepth 0 \( ! -uid 0 -o -perm /022 \) -print) || return 1
    [[ -z $bad ]]
}

protected_parents() {
    local dir=$1
    while [[ $dir != / ]]; do
        protected_dir "$dir" || return 1
        dir=$(dirname -- "$dir")
    done
}

protected_tree() {
    local dir=$1 bad
    bad=$(find "$dir" \( ! -uid 0 -o -perm /022 -o ! \( -type f -o -type d \) \) -printf x -quit) || return 1
    [[ -z $bad ]]
}

valid_release() {
    local dir=$base/releases/$1
    protected_dir "$dir" && protected_tree "$dir" || return 1
    [[ -s $dir/app/app.jar && -s $dir/web/index.html && -f $dir/SHA256SUMS ]] || return 1
    # Recompute checksums without trusting paths from the manifest.
    (
        cd "$dir" &&
            find app web -type f -print0 | sort -z | xargs -0 -r sha256sum -- |
            cmp -s -- SHA256SUMS -
    )
}

healthy_url() {
    local code
    code=$(curl -q --noproxy '*' --max-time 3 --silent --output /dev/null --write-out '%{http_code}' "$1") || return 1
    [[ $code == 2[0-9][0-9] ]]
}

healthy() {
    local attempt
    for ((attempt=0; attempt<30; attempt++)); do
        if systemctl is-active --quiet "$unit" && healthy_url "$app_health" && healthy_url "$web_health"; then
            return 0
        fi
        sleep 2
    done
    return 1
}

restart_healthy() {
    timeout --kill-after=5s 90s systemctl --no-ask-password restart "$unit" && healthy
}

select_release() {
    ln -s -- "releases/$1" "$scratch/link" &&
        mv -Tf -- "$scratch/link" "$base/current"
}

release_main() {
    if (( EUID != 0 || $# != 0 )); then
        exit 11
    fi
    version=
    if ! IFS= read -r -n 65 -t 5 version || [[ ! $version =~ $version_pattern ]]; then
        logger --socket-errors=on -t "$tag" -- "rejected invalid version input exit=11"
        exit 11
    fi
    stage=verify_layout
    previous=none
    scratch=
    trap audit_result EXIT
    logger --socket-errors=on -t "$tag" -- "version=$version requested caller=${SUDO_USER:-root}"

    protected_parents "$base/releases" || exit 11
    stage=lock
    exec 9<"$base"
    flock -n -E 10 9 || exit "$?"

    stage=validate
    [[ -L $base/current ]] || exit 11
    selected=$(readlink -- "$base/current") || exit 11
    [[ $selected == releases/* ]] || exit 11
    selected=${selected#releases/}
    [[ $selected =~ $version_pattern ]] || exit 11
    previous=$selected
    valid_release "$version" || exit 11
    if [[ $previous == "$version" ]]; then
        stage=already_selected
        healthy || exit 15
        exit 0
    fi
    valid_release "$previous" || exit 11

    stage=switch
    scratch=$(mktemp -d -- "$base/.switch.XXXXXXXX") || exit 14
    select_release "$version" || exit 14
    stage=health
    if restart_healthy; then
        exit 0
    fi

    stage=rollback
    if select_release "$previous" && restart_healthy; then
        exit 12
    fi
    exit 13
}

release_main "$@"
