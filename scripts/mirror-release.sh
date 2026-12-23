#!/bin/sh
# Builds and mirrors release assets on inferyard.dev while GitHub releases are private:
#   scripts/mirror-release.sh 0.1.0
# The public installer reads https://inferyard.dev/releases/latest/.
set -eu
cd "$(dirname "$0")/.."
version=${1#v}
: "${version:?say which version, such as 0.1.0}"
if [ -f site/.deploy.env ]; then
  . ./site/.deploy.env
fi
: "${INFERYARD_SITE_BUCKET:?Set INFERYARD_SITE_BUCKET in site/.deploy.env}"
: "${INFERYARD_SITE_DISTRIBUTION:?Set INFERYARD_SITE_DISTRIBUTION in site/.deploy.env}"
export AWS_DEFAULT_REGION=us-east-1 AWS_PAGER=''

scripts/build.sh "$version"
target="s3://$INFERYARD_SITE_BUCKET/releases"
echo "Uploading versioned release v$version"
aws s3 sync dist/ "$target/v$version/" --delete --no-follow-symlinks --only-show-errors \
  --exclude "*" --include "*.tar.gz" --include checksums.txt \
  --cache-control "public, max-age=31536000, immutable"
echo "Uploading latest"
aws s3 sync dist/ "$target/latest/" --delete --no-follow-symlinks --only-show-errors \
  --exclude "*" --include "*.tar.gz" --include checksums.txt \
  --cache-control "public, max-age=300"
echo "Refreshing CloudFront"
invalidation=$(aws cloudfront create-invalidation --distribution-id "$INFERYARD_SITE_DISTRIBUTION" \
  --paths "/releases/latest/*" --query Invalidation.Id --output text)
aws cloudfront wait invalidation-completed --distribution-id "$INFERYARD_SITE_DISTRIBUTION" --id "$invalidation"
echo "Mirrored Inferyard $version at https://inferyard.dev/releases/latest/"
