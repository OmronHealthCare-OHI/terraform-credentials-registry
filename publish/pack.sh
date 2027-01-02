#!/usr/bin/env bash
# Packs the module or PHP package at the job's commit, with the manifest that
# describes it, and says where they go. The registry's publish service checks the
# content itself.
#
# Input:  STAGE, and optionally MODULE or PACKAGE, VERSION and DIRECTORY; see
#         action.yml.
# Output: directory, role, bucket and function, as step outputs.
set -euo pipefail

fail() {
  echo "::error::$1"
  exit 1
}

account=988492303533
case $STAGE in
  production) prefix=omron-eu-prd-terraform-registry ;;
  test) prefix=omron-eu-dev-terraform-registry ;;
  *) fail "stage is production or test, not $STAGE" ;;
esac
case $GITHUB_REPOSITORY_OWNER in
  Luscii) namespace=luscii ;;
  OmronHealthCare-OHI) namespace=omron ;;
  *) fail "$GITHUB_REPOSITORY_OWNER can't publish to this registry" ;;
esac

vendor='' system=''
if [[ -n ${PACKAGE:-} ]]; then
  [[ -z ${MODULE:-} ]] || fail "set module or package, not both"
  [[ $PACKAGE =~ ^$namespace/([a-z0-9-]+)$ ]] ||
    fail "package is $namespace/<name>, in lowercase letters, digits and dashes, not $PACKAGE"
  vendor=$namespace name=${BASH_REMATCH[1]}
elif [[ -n ${MODULE:-} ]]; then
  [[ $MODULE =~ ^([^/]+)/([^/]+)$ ]] || fail "module is <name>/<system>, not $MODULE"
  name=${BASH_REMATCH[1]} system=${BASH_REMATCH[2]}
else
  [[ ${GITHUB_REPOSITORY#*/} =~ ^terraform-([^-]+)-(.+)$ ]] ||
    fail "the repository isn't called terraform-<system>-<name>; set module"
  system=${BASH_REMATCH[1]} name=${BASH_REMATCH[2]}
fi
version=${VERSION:-}
if [[ -z $version ]]; then
  [[ $GITHUB_REF_TYPE == tag ]] || fail "this job doesn't run on a tag; run it on a release, or set version"
  version=$GITHUB_REF_NAME
  if [[ -n $vendor ]]; then
    # A repository with packages for more languages says in the tag which one it is.
    version=${version#php-}
    [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
      fail "the tag is php-<version> or <version>, like php-1.2.0, not $GITHUB_REF_NAME"
  fi
fi

git cat-file -e "$GITHUB_SHA^{commit}" 2>/dev/null ||
  fail "commit $GITHUB_SHA isn't here; run actions/checkout first"
directory=${DIRECTORY:-}
[[ -z $directory || $(git cat-file -t "$GITHUB_SHA:$directory" 2>/dev/null) == tree ]] ||
  fail "there is no directory $directory in this commit"

# What is committed, not what is in the working directory. Packing the same
# commit again must give the same content: the registry accepts that, and
# refuses anything else. So the time and the permissions are fixed, and Git packs
# from an empty repository that borrows this one's commits. Settings, attributes
# and tags that aren't in the commit then can't change anything.
packed=$(mktemp -d "$RUNNER_TEMP/publish.XXXXXX")
time=$(git show -s --format=%cI "$GITHUB_SHA")
objects=$(git rev-parse --path-format=absolute --git-path objects)
(
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_ATTR_NOSYSTEM=1
  git init --quiet --bare --template= "$packed/repository"
  mkdir -p "$packed/repository/objects/info" "$packed/repository/info"
  echo "$objects" >"$packed/repository/objects/info/alternates"
  # Overrules the commit's own .gitattributes. With export-subst, Git would fill
  # in things that change by themselves, such as "3 days ago".
  echo '* -export-subst' >"$packed/repository/info/attributes"
  clean_git() {
    git --git-dir="$packed/repository" --literal-pathspecs -c core.attributesFile=/dev/null -c tar.umask=0022 "$@"
  }
  tree=$GITHUB_SHA
  if [[ -n $directory ]]; then
    # By way of files, because only an archive of the whole commit follows the
    # .gitattributes above the directory.
    mkdir "$packed/files"
    clean_git archive --format=tar "$GITHUB_SHA" "$directory" | tar -xf - -C "$packed/files"
    clean_git --work-tree="$packed/files/$directory" add --all --force
    tree=$(clean_git write-tree)
  fi
  clean_git archive --format=tar --mtime="$time" "$tree"
) | gzip -n >"$packed/module.tar.gz"
if command -v sha256sum >/dev/null; then sha=sha256sum; else sha="shasum -a 256"; fi
archive_sha256=$($sha <"$packed/module.tar.gz" | cut -d ' ' -f 1)

publisher=$namespace
if [[ -n $vendor ]]; then
  publisher=$vendor-$name
  # Composer can't read any version of a package when one of them has a wrong
  # version constraint, and a published version can't be changed. The registry
  # doesn't check that. The packed file, because that is what gets published.
  # Without --no-scripts, Composer would run the package's own scripts here.
  command -v composer >/dev/null || fail "composer isn't installed here, and is needed to check the package"
  mkdir "$packed/check"
  tar -xzf "$packed/module.tar.gz" -C "$packed/check" composer.json 2>/dev/null ||
    fail "there is no composer.json in ${directory:-the root of the repository}; set directory"
  checked=$(env -u COMPOSER COMPOSER_ROOT_VERSION="$version" composer validate --no-interaction \
    --no-plugins --no-scripts --no-check-lock --no-check-publish --working-dir="$packed/check" 2>&1) || {
    # Never at the start of a line, where GitHub would read it as a command.
    echo "composer: ${checked//$'\n'/$'\n'composer: }"
    fail "composer.json isn't valid; see above"
  }
fi

# The description and the topics are the repository's own, on GitHub.
jq -n \
  --arg vendor "$vendor" --arg namespace "$namespace" --arg name "$name" --arg system "$system" --arg version "$version" \
  --arg source_url "$GITHUB_SERVER_URL/$GITHUB_REPOSITORY" --arg tag "$GITHUB_REF_NAME" \
  --arg commit_sha "$GITHUB_SHA" --arg archive_sha256 "$archive_sha256" \
  --slurpfile event "$GITHUB_EVENT_PATH" \
  '$ARGS.named | del(.event, if .vendor == "" then .vendor else .namespace, .system end) + {
    description: ($event[0].repository.description // ""),
    keywords: ($event[0].repository.topics // [])
  }' >"$packed/manifest.json"

{
  echo "directory=$packed"
  echo "role=arn:aws:iam::$account:role/services/shared-terraform-registry/$prefix-publisher-$publisher"
  echo "bucket=$prefix-incoming"
  echo "function=arn:aws:lambda:eu-west-1:$account:function:$prefix-publish:live"
} >>"$GITHUB_OUTPUT"
echo "Packed $namespace/$name${system:+/$system} $version from commit $GITHUB_SHA."
