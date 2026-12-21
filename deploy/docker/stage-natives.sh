#!/bin/sh
# stage-natives.sh — collect the native libraries, dlopen'ed modules and data
# files that the server needs into a staging root, for a distroless runtime
# image (which has no package manager). Used by the runtime-full-distroless
# stage of the Dockerfile.
#
# Usage: stage-natives.sh <staging-root> <base-root> <path>...
#   <staging-root>  files are copied here with their absolute paths preserved
#   <base-root>     copy of the distroless base's /usr/lib; a library that
#                   already exists there (glibc, OpenSSL, ...) is not staged
#   <path>...       roots: files (staged, and their shared-library
#                   dependencies followed transitively) or directories
#                   (staged recursively, dependencies followed for each file)
#
# The closure is computed from the real binaries at build time, so a new cgo
# dependency cannot silently go missing. Libraries loaded with dlopen() are not
# visible to ldd and must be passed as roots (libvips's modules are).
set -eu

out=$1
base=$2
shift 2
mkdir -p "$out"

stage() { # copy a file into the staging root, preserving its path and mode
    install -D -m "$(stat -c %a "$1")" "$1" "$out$1"
}

# Dependencies reported by the dynamic loader: "lib => /path (addr)" lines and
# the bare "/lib64/ld-linux-x86-64.so.2 (addr)" line.
deps_of() {
    ldd "$1" 2>/dev/null | awk '{ if ($2 == "=>") print $3; else if ($1 ~ /^\//) print $1 }' | grep -E '^/' || true
}

queue=""
for path in "$@"; do
    if [ -d "$path" ]; then
        # Directories are copied as-is (data files such as tessdata); every
        # executable or library inside also has its dependencies followed.
        (cd / && cp -a --parents "${path#/}" "$out")
        for f in $(find "$path" -type f); do queue="$queue $f"; done
    elif [ -f "$path" ]; then
        queue="$queue $path"
    else
        echo "stage-natives: $path does not exist" >&2
        exit 1
    fi
done

seen=" "
while [ -n "$queue" ]; do
    next=""
    for f in $queue; do
        case " $seen " in *" $f "*) continue ;; esac
        seen="$seen$f "
        # The dynamic loader always comes from the runtime base.
        case "$f" in /lib*/ld-*) continue ;; esac
        # So does anything the base already ships: never override its copy.
        if [ -e "$base${f#/usr/lib/}" ] || [ -e "$base${f#/lib/}" ]; then
            continue
        fi
        stage "$f"
        for dep in $(deps_of "$f"); do
            case " $seen " in *" $dep "*) ;; *) next="$next $dep" ;; esac
        done
    done
    queue="$next"
done

echo "stage-natives: staged $(find "$out" -type f | wc -l) files, $(du -sh "$out" | cut -f1)"
