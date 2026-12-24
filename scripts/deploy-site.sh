#!/bin/sh
# Publish only the public website. The gateway has its own deployment.
set -eu
cd "$(dirname "$0")/.."
if [ -f site/.deploy.env ]; then
  . ./site/.deploy.env
fi
: "${INFERYARD_SITE_BUCKET:?Set INFERYARD_SITE_BUCKET in site/.deploy.env}"
: "${INFERYARD_SITE_DISTRIBUTION:?Set INFERYARD_SITE_DISTRIBUTION in site/.deploy.env}"
export AWS_DEFAULT_REGION=us-east-1 AWS_PAGER=''

# Check both targets before uploading anything.
origin=$(aws cloudfront get-distribution --id "$INFERYARD_SITE_DISTRIBUTION" \
  --query "Distribution.DistributionConfig | contains(Aliases.Items, 'inferyard.dev') && Origins.Items[0].DomainName" --output text)
if [ "$origin" != "$INFERYARD_SITE_BUCKET.s3.us-east-1.amazonaws.com" ]; then
  echo "Check the Inferyard domain, distribution and bucket in site/.deploy.env" >&2
  exit 1
fi

target="s3://$INFERYARD_SITE_BUCKET"
echo "Uploading assets"
aws s3 sync site/assets/ "$target/assets/" --no-follow-symlinks --only-show-errors \
  --exclude ".*" --exclude "*/.*" --cache-control "public, max-age=604800"

echo "Uploading the dashboard views used by the browser demo"
aws s3 sync web/dist/ "$target/ui/" --no-follow-symlinks --only-show-errors \
  --exclude "*" --include "fonts/*.woff2" --include "fonts/OFL-*.txt" --include style.css \
  --include ui.js --include map.js --include models.js --include capabilities.js --include machines.js --include clouds.js \
  --include menu.js --include limits.js --include trial.js --include prices.js --include requests.js \
  --include live.js --include live-data.js --include topology.js --include live.css --include policy.js --include policy.css --include trace.css \
  --include talks.js --include traffic.js --include usage.js --include try.js --cache-control "public, max-age=300"

echo "Uploading pages, scripts and styles"
aws s3 sync site/ "$target/" --no-follow-symlinks --only-show-errors \
  --exclude "*" --include index.html --include docs.html --include 404.html --include install.sh \
  --include demo.html --include demo.css --include demo.js --include simulation.js \
  --include site.js --include style.css --include docs.css --cache-control "public, max-age=300"

echo "Refreshing CloudFront"
invalidation=$(aws cloudfront create-invalidation --distribution-id "$INFERYARD_SITE_DISTRIBUTION" \
  --paths "/*" --query Invalidation.Id --output text)
aws cloudfront wait invalidation-completed --distribution-id "$INFERYARD_SITE_DISTRIBUTION" --id "$invalidation"
echo "Published https://inferyard.dev/"
