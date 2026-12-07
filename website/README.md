# Website

The [go2rtc.org](https://go2rtc.org/) website is built with [VitePress](https://github.com/vuejs/vitepress) and published on GitHub Pages.

- Documentation is generated from `README.md` files in the repository root and module directories.
- `.vitepress/config.mjs` contains the site configuration and the build hook for the [Scalar](https://github.com/scalar/scalar) API reference.
- `public/` contains static files, including the OpenAPI specification, images, icons and the WebTorrent page. These are served from the site root.

## Development

Run from the repository root (Node.js 24):

```sh
npm install --no-package-lock
npm run docs:dev
```

## Build and preview

```sh
npm run docs:build
npm run docs:preview
```

The complete site, including the generated API reference, is written to `website/.vitepress/dist/`.
