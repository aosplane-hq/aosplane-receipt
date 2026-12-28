#!/bin/sh
# Collects the license texts that must travel with a compiled Go program: those
# of every module it is built from, and the one of Go itself. A module without a
# license stops it.
#
#   licenses.sh <package> <folder>
#
# Set GOOS, GOARCH and CGO_ENABLED as for the build: they choose the modules.
set -eu

package=$1
folder=$2

# copy <file> <its path in the folder>
copy() {
  mkdir -p "$folder/$(dirname "$2")"
  install -m 644 "$1" "$folder/$2"
}

copy "$(go env GOROOT)/LICENSE" go/LICENSE

# For each package, the path of its module and the folder with the source.
format='{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}'
modules=$(go list -deps -f "$format" "$package")

# Some modules write the name as License. A license.go is code, and a
# license-check.yml is a check.
printf '%s' "$modules" | sort -u | while read -r module source; do
  license=$(find "$source" -maxdepth 1 -type f ! -name '*.go' ! -name '*.yml' \
    \( -iname 'licen[cs]e*' -o -iname 'copying*' \))
  if [ -z "$license" ]; then
    echo "$module has no license" >&2
    exit 1
  fi

  # A module keeps the license of code from elsewhere in the folder of that code.
  find "$source" -type f ! -name '*.go' ! -name '*.yml' \
    \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) |
    while read -r text; do
      copy "$text" "$module/${text#"$source"/}"
    done
done
