#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=lab/record.sh
. lab/record.sh
# Clear the environment as a recording does, so the fixture commits below
# cannot land in a repository that an inherited GIT_DIR names.
[ "${1:-}" = --isolated ] || run_isolated "$0"

control=testdata/buildkit-v0.34.0/control/pr.dockerbuild
otlp=application/vnd.buildkit.otlp.json.v0
manifest_hex=$(printf 'a%.0s' {1..64})
trace_hex=$(printf 'b%.0s' {1..64})
n=0

fail() {
  echo "$1" >&2
  exit 1
}

# run_case runs a command in a subshell with set -e, as record.sh runs it, and
# sets case_status. On the left of || the subshell would run with set -e
# ignored, so it runs as a statement of its own.
run_case() {
  set +e
  (
    set -e
    "$@"
  ) >"$top/stdout" 2>"$top/stderr"
  case_status=$?
  set -e
}

expect_pass() {
  run_case "$@"
  [ "$case_status" -eq 0 ] || fail "stopped: $*: $(cat "$top/stderr")"
  n=$((n + 1))
}

# expect_stop MESSAGE COMMAND... runs a command in a subshell and fails unless
# it stops and, when MESSAGE is not empty, prints MESSAGE.
expect_stop() {
  local message=$1
  shift
  run_case "$@"
  [ "$case_status" -ne 0 ] || fail "did not stop: $*"
  if [ -n "$message" ] && ! grep -q -F -- "$message" "$top/stderr"; then
    fail "stopped for another reason: $*: $(cat "$top/stderr")"
  fi
  n=$((n + 1))
}

# expect_equal NAME GOT WANT fails unless GOT is WANT.
expect_equal() {
  [ "$2" = "$3" ] || fail "$1 = $(printf '%q' "$2"), want $(printf '%q' "$3")"
  n=$((n + 1))
}

# craft OUT TRACE TYPE... writes a record whose manifest has a layer of each
# media type TYPE, all holding TRACE.
craft() {
  local out=$1 trace=$2 dir
  shift 2
  dir=$(mktemp -d "$top/craft.XXXXXX")
  mkdir -p "$dir/blobs/sha256"
  printf '%s\n' "$trace" >"$dir/blobs/sha256/$trace_hex"
  jq -n -c --arg digest "sha256:$trace_hex" '{layers: [$ARGS.positional[] | {mediaType: ., digest: $digest}]}' \
    --args "$@" >"$dir/blobs/sha256/$manifest_hex"
  printf '{"manifests":[{"digest":"sha256:%s"}]}\n' "$manifest_hex" >"$dir/index.json"
  (cd "$dir" && COPYFILE_DISABLE=1 tar -cf - index.json blobs) | gzip >"$out"
}

# span KEY ADDRESS prints a trace span with one event that has the address
# attribute KEY.
span() {
  printf '{"Name":"HTTP GET","Events":[{"Attributes":[{"Key":"%s","Value":{"Type":"STRING","Value":"%s"}}]}]}' "$1" "$2"
}

# The cases below run in a subshell, through expect_pass or expect_stop, so the
# stubs that they define for what record.sh calls end with them.
private_values_found() {
  host_addresses() { printf '%s\n' 192.0.2.10 2001:db8::10; }
  private_values
}

private_values_none() {
  host_addresses() { :; }
  private_values
}

builder_left() {
  docker() { [ "$*" = "container inspect buildx_buildkit_ichnos-lab0" ]; }
  check_no_builder
}

no_builder() {
  docker() { return 1; }
  check_no_builder
}

builder_address() {
  docker() {
    echo "$*" >"$top/docker-args"
    echo 172.17.0.2
  }
  allowed_addresses
}

registry_answers_third() {
  sleep() { :; }
  docker() {
    local tries
    tries=$(($(cat "$top/tries") + 1))
    echo "$tries" >"$top/tries"
    echo "$*" >"$top/docker-args"
    if [ "$tries" -ge 3 ]; then
      echo "  HTTP/1.1 401 Unauthorized"
    else
      echo "wget: can't connect to remote host"
    fi
  }
  wait_for_registry ichnos-lab-locked-registry 5002 401
}

registry_answers_otherwise() {
  sleep() { :; }
  docker() { echo "  HTTP/1.1 200 OK"; }
  wait_for_registry ichnos-lab-locked-registry 5002 401
}

# docker_with_taken_name stands in for a daemon on which another container holds
# the name ichnos-lab-registry.
docker_with_taken_name() {
  echo "$*" >>"$top/docker-calls"
  [ "$1" = run ] || return 0
  case "$*" in
    *"--name ichnos-lab-registry "*) return 125 ;;
  esac
  while [ "$1" != --cidfile ]; do shift; done
  printf 'id-of-%s' "$(basename "$2" .cid)" >"$2"
}

stopped_by_taken_name() {
  work="$top/cleanup-work"
  builder_network=container:planted
  mkdir "$work"
  # Docker leaves an empty file if it is killed before it creates the container.
  : >"$work/$locked_registry.cid"
  docker() { docker_with_taken_name "$@"; }
  trap cleanup EXIT
  start_container "$assets" "$busybox_image" httpd
  start_container "$registry" "$registry_image"
}

cleanup_when_docker_fails() {
  work="$top/cleanup-work"
  mkdir "$work"
  echo id >"$work/$assets.cid"
  docker() { return 1; }
  cleanup
}

top=$(mktemp -d /tmp/record-test.XXXXXX)
trap 'rm -rf "$top"' EXIT

work="$top/work"
records="$top/records"
out="$top/out"
mkdir "$work"

# A case runs with set -e, as in a recording, so a command that fails stops it.
fails_midway() {
  false
  true
}
expect_stop "" fails_midway

# The scenario list names each recorded scenario once.
listed=$(printf '%s\n' "${scenarios[@]}" | LC_ALL=C sort)
recorded=$(cd "testdata/buildkit-$buildkit_version" && for d in */; do echo "${d%/}"; done | LC_ALL=C sort)
expect_equal "scenario list" "$listed" "$recorded"
expect_equal "repeated scenarios" "$(printf '%s\n' "${scenarios[@]}" | LC_ALL=C sort | uniq -d)" ""
recorded=$(cd "testdata/buildkit-$previous_buildkit_version" && for d in */; do echo "${d%/}"; done | LC_ALL=C sort)
expect_equal "scenarios of the previous BuildKit" "$(printf '%s\n' "${previous_scenarios[@]}" | LC_ALL=C sort)" "$recorded"

# previous_buildkit prints the version, image, directory and scenarios of a run
# that records with the previous BuildKit.
previous_buildkit() {
  use_previous_buildkit "$@"
  printf '%s\n' "$buildkit_version" "$buildkit_image" "$out" "${names[*]}"
}
for named in '' bind-mount; do
  expect_equal "previous BuildKit with names '$named'" "$(previous_buildkit ${named:+"$named"})" \
    "$(printf '%s\n' "$previous_buildkit_version" "$previous_buildkit_image" \
      "$repo/testdata/buildkit-$previous_buildkit_version" "${named:-${previous_scenarios[*]}}")"
done

# Scenario names.
expect_pass known bind-mount
expect_stop "" known bind
selection=
select_scenarios
expect_equal "selection with no names" "$selection" all
select_scenarios bind-mount cache-mount-from
expect_equal "selection with names" "$selection" " bind-mount cache-mount-from "
for name in nope '' .. ../testdata Control bind-mount/ 'bind-mount cache-mount-from' '-rf' "$(printf 'bind-mount\ncontrol')"; do
  expect_stop "$name: no such scenario" select_scenarios control "$name"
done
selection=all
expect_pass selected control
selection=" one-failed-cache-import bind-mount "
expect_pass selected one-failed-cache-import
expect_pass selected bind-mount
expect_stop "" selected failed-cache-import
expect_stop "" selected control
expect_stop "nope is missing from the list of scenarios" selected nope

# The environment: nothing that the caller exports reaches a command but PATH,
# HOME and DOCKER_CONFIG, or changes how the script runs, git reads none of the
# user's configuration, and BuildKit fetches registry tokens itself.
mkdir "$top/lab" "$top/fake-bin"
cat >"$top/lab/probe.sh" <<EOF
set -euo pipefail
. "$PWD/lab/record.sh"
[ "\${1:-}" = --isolated ] || run_isolated "\$0" "\$@"
shift
context=changed known control
echo "options=\$- posix=\$(shopt -qo posix && echo on || echo off) context=\$context platform=\$platform args=\$*"
echo "repo=\$repo"
declare -F planted || true
env
EOF
# The recorder's first command is mkdir, so this one stops it there, and docker
# fails in case it does not.
printf '#!/bin/sh\necho "mkdir $*"\nenv\nexit 1\n' >"$top/fake-bin/mkdir"
printf '#!/bin/sh\nexit 1\n' >"$top/fake-bin/docker"
chmod +x "$top/fake-bin/mkdir" "$top/fake-bin/docker"

# without_shell_variables drops what bash itself gives a command.
without_shell_variables() {
  grep -v -E '^(_|SHLVL|PWD|OLDPWD)=' | LC_ALL=C sort
}

planted() { :; }

# hostile COMMAND... runs a command in an environment that tries to change it.
hostile() (
  export -f planted
  exec env GIT_DIR=x GIT_CONFIG_GLOBAL=/planted/gitconfig GIT_CONFIG_COUNT=1 GIT_AUTHOR_NAME=planted \
    BUILDX_CONFIG=x DOCKER_HOST=tcp://example.invalid:2375 SOURCE_DATE_EPOCH=0 LANG=ar_SA.UTF-8 \
    HTTPS_PROXY=http://proxy.example.invalid BUILDKIT_NO_CLIENT_TOKEN=planted DOCKER_CONFIG="/planted/my config" \
    CDPATH=. GLOBIGNORE='*' SHELLOPTS=noglob:allexport:posix \
    platform=x names=x var=x top=x a-b=x "$@"
)
clean_environment() {
  printf '%s\n' BUILDKIT_NO_CLIENT_TOKEN=true "DOCKER_CONFIG=/planted/my config" \
    GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 "HOME=$HOME" "PATH=$1"
}
probed=$(cd "$top" && hostile "$BASH" lab/probe.sh 'a b' c)
expect_equal "script after run_isolated" "$(printf '%s\n' "$probed" | head -2)" \
  "options=ehuB posix=off context=. platform=linux/amd64 args=a b c
repo=$(cd "$top" && pwd -P)"
expect_equal "environment after run_isolated" "$(printf '%s\n' "$probed" | tail -n +3 | without_shell_variables)" "$(clean_environment "$PATH")"
expect_equal "DOCKER_CONFIG when the caller sets none" \
  "$(cd "$top" && env -u DOCKER_CONFIG "$BASH" lab/probe.sh | grep DOCKER_CONFIG || echo unset)" unset
# bash started as sh, as on macOS, is in POSIX mode, and so is what it restarts.
ln -s "$BASH" "$top/sh"
expect_equal "script started with sh" "$(cd "$top" && ./sh lab/probe.sh | head -1)" \
  "options=ehuB posix=off context=. platform=linux/amd64 args="

recorder_path="$top/fake-bin:$PATH"
recorded_environment=$(hostile PATH="$recorder_path" "$BASH" lab/record.sh control || true)
expect_equal "environment of the recorder" "$(printf '%s\n' "$recorded_environment" | without_shell_variables)" \
  "$( (clean_environment "$recorder_path"; echo "mkdir /tmp/ichnos-lab") | LC_ALL=C sort)"

# The lab's Docker configuration keeps only where the CLI plugins are, and an
# auths entry for a host that cannot exist, so the CLI asks no credential
# store.
mkdir -p "$top/user/cli-plugins"
cat >"$top/user/config.json" <<'EOF'
{
  "auths": {"https://index.docker.io/v1/": {"auth": "cGxhbnRlZDpwbGFudGVk"}},
  "credsStore": "desktop",
  "credHelpers": {"gcr.io": "gcloud"},
  "proxies": {"default": {"httpProxy": "http://proxy.example.invalid"}},
  "currentContext": "planted",
  "cliPluginsExtraDirs": ["/opt/planted-plugins"]
}
EOF
expect_pass docker_config "$top/user" "$top/lab-docker"
expect_equal "lab configuration" "$(jq -S -c . "$top/lab-docker/config.json")" \
  '{"auths":{"ichnos-lab.invalid":{}},"cliPluginsExtraDirs":["/opt/planted-plugins"]}'
expect_equal "plugin link" "$(readlink "$top/lab-docker/cli-plugins")" "$top/user/cli-plugins"
expect_pass docker_config "$top/no-user" "$top/lab-docker-2"
expect_equal "lab configuration with none of the user's" "$(jq -S -c . "$top/lab-docker-2/config.json")" \
  '{"auths":{"ichnos-lab.invalid":{}}}'

# Addresses in the output of ip addr and ifconfig, without loopback, prefixes
# or zones.
cat >"$top/ip.txt" <<'EOF'
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN group default qlen 1000
    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00
    inet 127.0.0.1/8 scope host lo
       valid_lft forever preferred_lft forever
    inet6 ::1/128 scope host
       valid_lft forever preferred_lft forever
2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc mq state UP group default qlen 1000
    link/ether 02:00:00:00:00:01 brd ff:ff:ff:ff:ff:ff
    inet 198.51.100.7/24 brd 198.51.100.255 scope global eth0
       valid_lft forever preferred_lft forever
    inet6 2001:db8::7/64 scope global
       valid_lft forever preferred_lft forever
    inet6 fe80::ff:fe00:1/64 scope link
       valid_lft forever preferred_lft forever
EOF
cat >"$top/ifconfig.txt" <<'EOF'
lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> mtu 16384
	inet 127.0.0.1 netmask 0xff000000
	inet6 ::1 prefixlen 128
	inet6 fe80::1%lo0 prefixlen 64 scopeid 0x1
en0: flags=8863<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
	inet6 fe80::1c2b:3d4e:5f60:7a8b%en0 prefixlen 64 secured scopeid 0xb
	inet 192.0.2.10 netmask 0xffffff00 broadcast 192.0.2.255
	inet6 2001:db8:1:2:3:4:5:6 prefixlen 64 autoconf secured
EOF
ip_addresses=$'198.51.100.7\n2001:db8::7\nfe80::ff:fe00:1'
ifconfig_addresses=$'fe80::1\nfe80::1c2b:3d4e:5f60:7a8b\n192.0.2.10\n2001:db8:1:2:3:4:5:6'
expect_equal "addresses from ip" "$(parse_addresses <"$top/ip.txt")" "$ip_addresses"
expect_equal "addresses from ifconfig" "$(parse_addresses <"$top/ifconfig.txt")" "$ifconfig_addresses"
expect_equal "addresses from loopback" "$(head -6 "$top/ip.txt" | parse_addresses)" ""

# host_addresses reads ip where there is one, and ifconfig otherwise.
for tools in ip ifconfig; do
  mkdir "$top/bin-$tools"
  for tool in awk sed grep cat; do
    ln -s "$(command -v "$tool")" "$top/bin-$tools/$tool"
  done
  printf '#!/bin/sh\ncat "%s"\n' "$top/$tools.txt" >"$top/bin-$tools/$tools"
  chmod +x "$top/bin-$tools/$tools"
done
expect_equal "host addresses with ip" "$(PATH="$top/bin-ip" host_addresses)" "$ip_addresses"
expect_equal "host addresses with ifconfig" "$(PATH="$top/bin-ifconfig" host_addresses)" "$ifconfig_addresses"

# private_values lists the addresses, user, host and temporary path, and
# stops when it finds no address.
expect_pass private_values_found
expect_equal "private values" "$(cat "$work/private.txt")" \
  "$(printf '%s\n' 192.0.2.10 2001:db8::10 "$(id -un)" "$(hostname -s)" /var/folders)"
expect_stop "found no network address" private_values_none

# A builder container left from an earlier run stops the run.
expect_stop "buildx_buildkit_ichnos-lab0 is left from an earlier run" builder_left
expect_pass no_builder

# Connections may start from loopback and the builder's address.
expect_pass builder_address
expect_equal "allowed addresses" "$(cat "$work/allowed.txt")" $'127.0.0.1\n::1\n172.17.0.2'
case $(cat "$top/docker-args") in
  *buildx_buildkit_ichnos-lab0*) n=$((n + 1)) ;;
  *) fail "allowed_addresses inspected another container: $(cat "$top/docker-args")" ;;
esac

# wait_for_registry asks the registry on loopback, with a timeout, until it
# answers with the status, and stops after 30 tries.
echo 0 >"$top/tries"
expect_pass registry_answers_third
expect_equal "tries until the registry answered" "$(cat "$top/tries")" 3
expect_equal "readiness request" "$(cat "$top/docker-args")" \
  "exec ichnos-lab-locked-registry wget -S -T 2 -O /dev/null http://127.0.0.1:5002/v2/"
expect_stop "ichnos-lab-locked-registry did not answer with 401 after 30 tries" registry_answers_otherwise

# cleanup removes the containers that this run created and no other, even one
# that holds a name the lab uses, and finishes when Docker fails.
expect_stop "" stopped_by_taken_name
expect_equal "Docker calls of a run stopped by a taken name" "$(cat "$top/docker-calls")" \
  "run --detach --rm --cidfile $top/cleanup-work/ichnos-lab-assets.cid --name ichnos-lab-assets --network container:planted $busybox_image httpd
run --detach --rm --cidfile $top/cleanup-work/ichnos-lab-registry.cid --name ichnos-lab-registry --network container:planted $registry_image
rm --force id-of-ichnos-lab-assets
buildx rm ichnos-lab"
expect_equal "work folder after cleanup" "$([ -e "$top/cleanup-work" ] && echo kept || echo removed)" removed
expect_pass cleanup_when_docker_fails
expect_equal "work folder after a failed cleanup" "$([ -e "$top/cleanup-work" ] && echo kept || echo removed)" removed

# check_record passes records whose connections start from the builder or
# loopback, and stops on a private value, an address read again for each
# record, a connection from any other address, and a record without exactly
# one trace.
printf '%s\n' 192.0.2.10 ichnos-test-user >"$work/private.txt"
printf '%s\n' 127.0.0.1 ::1 172.17.0.2 >"$work/allowed.txt"
host_addresses() { echo 203.0.113.5; }
expect_pass check_record "$control"
craft "$top/clean.dockerbuild" \
  "$(span http.local 172.17.0.2:41578)$(span http.local 127.0.0.1:5000)$(span http.local '[::1]:5000')" "$otlp"
expect_pass check_record "$top/clean.dockerbuild"
for key in http.local network.local.address net.sock.host.addr; do
  craft "$top/$key.dockerbuild" "$(span http.local 172.17.0.2:41578)$(span "$key" 198.51.100.99:41000)" "$otlp"
  expect_stop "has a connection from an address other than the builder's or loopback" check_record "$top/$key.dockerbuild"
done
craft "$top/ipv6.dockerbuild" "$(span http.local '[2001:db8::99]:443')" "$otlp"
expect_stop "has a connection from an address other than the builder's or loopback" check_record "$top/ipv6.dockerbuild"
for value in 192.0.2.10 ichnos-test-user 203.0.113.5; do
  craft "$top/private.dockerbuild" "$(span http.local 172.17.0.2:41578){\"Name\":\"$value\"}" "$otlp"
  expect_stop "contains a local user, host, network address or temporary path" check_record "$top/private.dockerbuild"
done
craft "$top/no-trace.dockerbuild" "$(span http.local 172.17.0.2:41578)" application/vnd.buildkit.status.v0
expect_stop "does not have exactly one trace" check_record "$top/no-trace.dockerbuild"
craft "$top/two-traces.dockerbuild" "$(span http.local 172.17.0.2:41578)" "$otlp" "$otlp"
expect_stop "does not have exactly one trace" check_record "$top/two-traces.dockerbuild"

# replace_records replaces only the named scenarios' records, replaces nothing
# when a named scenario recorded nothing, and replaces every record when no
# scenario is named.
reset_records() {
  rm -rf "$out" "$records"
  mkdir -p "$out/a" "$out/b" "$records/b" "$records/z"
  echo old >"$out/a/base.dockerbuild"
  echo old >"$out/b/base.dockerbuild"
  echo new >"$records/b/base.dockerbuild"
  echo new >"$records/z/base.dockerbuild"
}
reset_records
selection=" b b "
expect_pass replace_records b b
expect_equal "unnamed record" "$(cat "$out/a/base.dockerbuild")" old
expect_equal "named record" "$(cat "$out/b/base.dockerbuild")" new
expect_equal "unnamed scenario in the run" "$([ -e "$out/z" ] && echo replaced || echo kept)" kept
reset_records
selection=" b c "
expect_stop "c: recorded nothing" replace_records b c
expect_equal "record after a failed replacement" "$(cat "$out/b/base.dockerbuild")" old
reset_records
selection=all
expect_pass replace_records
expect_equal "records after a full run" "$(cd "$out" && echo *)" "b z"

# lab_git and commit_fixture make the same commit in every recording, with a
# fake identity, a fixed date and a fake remote, even when the environment
# names another identity and date.
plant_identity() {
  export GIT_AUTHOR_NAME=planted GIT_AUTHOR_EMAIL=planted@example.invalid GIT_AUTHOR_DATE=2000-01-01T00:00:00Z
  export GIT_COMMITTER_NAME=planted GIT_COMMITTER_EMAIL=planted@example.invalid GIT_COMMITTER_DATE=2000-01-01T00:00:00Z
}
for dir in git-a git-b; do
  mkdir "$top/$dir" "$top/fixture-$dir"
  echo same >"$top/$dir/file"
  echo same >"$top/fixture-$dir/file"
  (
    if [ "$dir" = git-b ]; then
      plant_identity
    fi
    lab_git -C "$top/$dir" init -q -b main
    lab_git -C "$top/$dir" add .
    lab_git -C "$top/$dir" commit -q -m fixture
    commit_fixture "$top/fixture-$dir"
  )
done
expect_equal "repeated commit" "$(git -C "$top/git-a" rev-parse HEAD)" "$(git -C "$top/git-b" rev-parse HEAD)"
expect_equal "commit identity and date" "$(git -C "$top/git-b" log -1 --format='%an %ae %cn %ce %at %ct')" \
  "ichnos-fake ichnos-fake@example.invalid ichnos-fake ichnos-fake@example.invalid 1767225600 1767225600"
expect_equal "repeated fixture commit" "$(git -C "$top/fixture-git-a" rev-parse HEAD)" "$(git -C "$top/fixture-git-b" rev-parse HEAD)"
expect_equal "fixture remote" "$(git -C "$top/fixture-git-a" remote get-url origin)" https://example.invalid/ichnos-fake/lab.git

# A global insteadOf cannot rewrite the remote URL that buildx reads with git.
mkdir "$top/home"
printf '[url "https://mirror.example.invalid/"]\n\tinsteadOf = https://\n' >"$top/home/.gitconfig"
expect_equal "remote with a global insteadOf" "$(HOME="$top/home" git -C "$top/fixture-git-a" remote get-url origin)" https://example.invalid/ichnos-fake/lab.git

echo "record: all $n checks pass"
