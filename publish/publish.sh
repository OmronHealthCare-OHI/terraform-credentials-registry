#!/usr/bin/env bash
# Uploads what pack.sh packed, and has the registry publish it.
#
# Input: PACKED, BUCKET and FUNCTION, from pack.sh, and AWS credentials.
set -euo pipefail
unset AWS_PROFILE # one that the job uses for something else

manifest=$PACKED/manifest.json
# A PHP package has a vendor, in the place of a module's namespace and system.
address=$(jq -r 'if .vendor then [.vendor, .name] else [.namespace, .name, .system] end | join("/")' "$manifest")
place=$(jq -r 'if .vendor then "composer/packages" else "terraform/modules" end' "$manifest")
version=$(jq -r .version "$manifest")

upload() { # <file> <extension>
  aws s3api put-object --bucket "$BUCKET" --key "$place/$address/$version.$2" --body "$1" >/dev/null
}
# Another job can upload the same version at the same time. The hash tells the
# registry which of the two this job asks for.
upload "$PACKED/module.tar.gz" tar.gz
upload "$manifest" json

answer=$PACKED/answer.json
failed=$(aws lambda invoke --function-name "$FUNCTION" --cli-binary-format raw-in-base64-out \
  --payload "$(jq -c '{vendor, namespace, name, system, version, archive_sha256} | del(.[] | nulls)' "$manifest")" \
  --query FunctionError --output text "$answer")
if [[ $failed != None ]]; then
  echo "::error::The registry couldn't publish $address $version. Run this job again: that is safe, and completes what is missing."
  exit 1
fi

case $(jq -r .status "$answer") in
  published) message="Published $address $version." ;;
  unchanged) message="$address $version was already published, exactly like this." ;;
  rejected)
    # Escaped: the reason can hold a file name from the module.
    reason=$(jq -r '.reason | gsub("%"; "%25") | gsub("\r"; "%0D") | gsub("\n"; "%0A")' "$answer")
    echo "::error::The registry refused $address $version: $reason"
    exit 1
    ;;
  *)
    echo "::error::The registry gave an answer this action doesn't know. Is there a newer version of it?"
    exit 1
    ;;
esac
echo "::notice::$message"
