# Website

The [go2rtc.org](https://go2rtc.org/) website is built with [VitePress](https://github.com/vuejs/vitepress) and published on GitHub Pages.

- Documentation is generated from `README.md` files in the repository root and module directories.
- `.vitepress/config.mjs` contains the site configuration.
- `api.md` integrates the [Scalar](https://github.com/scalar/scalar) API reference into VitePress.
- `api.data.mjs` pre-renders the API reference from the OpenAPI specification.
- `public/` contains static files, including the OpenAPI specification, images, icons and the WebTorrent page. These are served from the site root.

## Development

Run from the repository root (Node.js 24):

```sh
make npm_install
make website_dev
```

## Build and preview

```sh
make website_build
make website_preview
```

The complete site, including the generated API reference, is written to `website/dist/`.
