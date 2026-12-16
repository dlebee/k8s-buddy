# Vendored JavaScript

The web UI has no build step, so these libraries are checked in as ES modules and served from
`/static/vendor/`. They are the npm releases, unchanged except as noted.

| File | Package | License |
|---|---|---|
| `preact.js` | `preact@11.3.0`, `dist/preact.mjs` | MIT (`LICENSE-preact`) |
| `preact-hooks.js` | `preact@11.3.0`, `hooks/dist/hooks.mjs` | MIT (`LICENSE-preact`) |
| `htm.js` | `htm@3.1.1`, `dist/htm.module.js` | Apache-2.0 (`LICENSE-htm`) |

Changes from the npm files:

- the `//# sourceMappingURL=` line is removed (the maps aren't shipped);
- in `preact-hooks.js`, `from"preact"` is changed to `from"./preact.js"`, because the page's
  Content-Security-Policy (`script-src 'self'`) rules out an inline import map.

To update, `npm pack preact@<version> htm@<version>`, check each tarball's sha512 against
`npm view <pkg>@<version> dist.integrity`, and apply the same two changes.
