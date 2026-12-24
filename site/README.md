# Inferyard public site

Serve this directory as static files. It has no build step or runtime dependencies. From the repository root, run the following command and open [the local preview](http://127.0.0.1:4271/).

```sh
python3 -m http.server 4271 --bind 127.0.0.1 --directory site
```

[The public demo](http://127.0.0.1:4271/demo.html) uses the dashboard views in `web/dist` via the local `site/ui` symlink. Its own entry point in `demo.js` connects them to `simulation.js`, which keeps machines, routes, limits and sample traffic in memory. Refreshing resets the demo. The Try view uses scripted examples. The demo page blocks network connections with `connect-src 'none'` and loads static files from this site. Leave the gateway entry point, authentication and cloud setup out of the public deployment.

With the preview server running, run `node dev/page/public.mjs` using Playwright and Chromium as described in `dev/page/test.mjs`. The test exercises the dashboard offline on desktop and mobile, checks storage and verifies the routing diagram opens the chosen route. Pass the deployed base URL as the first argument to test the live site.

Dashboard previews use sample data. The setup guide installs the binary with the one-line script at [install.sh](https://inferyard.dev/install.sh) and also explains how to build from source.

## Publishing

[inferyard.dev](https://inferyard.dev/) and [www.inferyard.dev](https://www.inferyard.dev/) use Route 53 IPv4 and IPv6 aliases to one CloudFront distribution. CloudFront redirects HTTP to HTTPS, applies the managed security headers policy, and serves `404.html` for missing objects. An origin access control signs reads from the private, encrypted S3 bucket in `us-east-1`. Keep the two ACM validation CNAME records in Route 53 for certificate renewal.

Run `scripts/deploy-site.sh` from the repository root with AWS CLI access to the site account. It reads `INFERYARD_SITE_BUCKET` and `INFERYARD_SITE_DISTRIBUTION` from the environment or the ignored `site/.deploy.env`. On a new checkout, find the distribution with the `inferyard.dev` alias and take the bucket name from its S3 origin.

The script checks the origin, syncs assets with a one-week cache and the listed pages, scripts, dashboard modules and styles with a five-minute cache, then waits for CloudFront to refresh. Add new public files and any new dashboard imports to the appropriate include list. It leaves removed files in S3, so retire obsolete objects explicitly. The README and deployment settings stay local.

`install.sh` downloads release assets from `/releases/latest/`. While GitHub releases are private, mirror a build with `scripts/mirror-release.sh 0.1.0`: it runs `scripts/build.sh`, uploads the four platform tarballs and `checksums.txt` to `/releases/latest/` and `/releases/v0.1.0/`, and refreshes CloudFront.

## Assets

- The gateway illustration is a custom 3D render with the Inferyard routing mark. The circuit paths live in `assets/routes.svg`.
- [Public Sans](https://github.com/uswds/public-sans) and [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) are self-hosted with their SIL Open Font Licenses in `assets/fonts/`.
- Integration marks come from [LobeHub Icons](https://github.com/lobehub/lobe-icons) (`@lobehub/icons-static-svg` 1.107.0). See [the MIT license](assets/icons/LICENSE.txt). Each mark belongs to its respective owner.
