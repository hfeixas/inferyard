# Inferyard public site

Serve this directory as static files. It has no build step or runtime dependencies. From the repository root, run the following command and open [the local preview](http://127.0.0.1:4271/).

```sh
python3 -m http.server 4271 --bind 127.0.0.1 --directory site
```

[The public demo](http://127.0.0.1:4271/demo.html) uses the dashboard views in `web/dist` via the local `site/ui` symlink. Its own entry point in `demo.js` connects them to `simulation.js`, which keeps machines, routes, limits and sample traffic in memory. Refreshing resets the demo. The Try view uses scripted examples. The demo page blocks network connections with `connect-src 'none'` and loads static files from this site. Leave the gateway entry point, authentication and cloud setup out of the public deployment.

With the preview server running, run `node dev/page/public.mjs` using Playwright and Chromium as described in `dev/page/test.mjs`. The test exercises the dashboard offline on desktop and mobile, checks storage and verifies the routing diagram opens the chosen route. Pass the deployed base URL as the first argument to test the live site.

Dashboard previews use sample data. The [setup guide](docs.html) covers a loopback gateway, switching aliases, optional Market and service controls, and team deployments. The browser demo simulates routing; it does not install engines or control real servers.

## Video tours

The video files are published separately. To preview them locally, serve these paths from the same origin as the site:

- `/media/inferyard-tour.mp4` — narrated 16:9 walkthrough (`video/mp4`)
- `/media/inferyard-tour.jpg` — matching 16:9 poster (`image/jpeg`)
- `/media/inferyard-tour.vtt` — English captions (`text/vtt`)
- `/media/inferyard-quick.mp4` — silent 16:9 walkthrough (`video/mp4`)
- `/media/inferyard-feed.mp4` — silent 4:5 feed cut (`video/mp4`)

Use a server with byte-range support to check seeking. The homepage should make no media requests until someone opens **Video tour**. Check that the player starts paused, captions can be enabled, Escape stops playback and returns focus, and the silent link opens the short version.

## Publishing

[inferyard.dev](https://inferyard.dev/) serves the static site over HTTPS. Missing pages use `404.html`. Publish the media files before updating the homepage.

Run `scripts/deploy-site.sh` from the repository root with authorized AWS CLI access. It reads `INFERYARD_SITE_BUCKET` and `INFERYARD_SITE_DISTRIBUTION` from the environment or the ignored `site/.deploy.env`. Never publish the settings file.

The script checks the origin, syncs assets with a one-week cache and the listed pages, scripts, dashboard modules and styles with a five-minute cache, then waits for CloudFront to refresh. Add new public files and any new dashboard imports to the appropriate include list. It leaves removed files in S3, so retire obsolete objects explicitly. The README and deployment settings stay local.

The [installer](install.sh) checks the platform archive against `checksums.txt`. Publish matching archives and checksums together.

## Assets

- The gateway illustration is a custom 3D render with the Inferyard routing mark. The circuit paths live in `assets/routes.svg`.
- [Public Sans](https://github.com/uswds/public-sans) and [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) are self-hosted with their SIL Open Font Licenses in `assets/fonts/`.
- Integration marks come from [LobeHub Icons](https://github.com/lobehub/lobe-icons) (`@lobehub/icons-static-svg` 1.107.0). See [the MIT license](assets/icons/LICENSE.txt). Each mark belongs to its respective owner.
