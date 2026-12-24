# Contributing to k8s-buddy

Thanks for helping! Bug reports, new detectors, doctor checks and UI polish are all welcome.

## Contributor License Agreement

Before your first pull request can be merged, you'll need to sign the
[Contributor License Agreement](CLA.md) (CLA). It's adapted from the Apache Software Foundation's
individual CLA: you keep the copyright to your work and grant the maintainer a broad license to use,
modify, sublicense and distribute it, including under licenses other than the current one. That lets
the project change or add licenses later without having to track down every past contributor.

Signing takes one comment: when you open a pull request, a bot replies with a sentence to post back.
It records your GitHub username and the date, and the signature covers all your future contributions.
If you're contributing on behalf of your employer, make sure you're allowed to (section 4).

AI-assisted changes are fine; the person who opens the pull request signs the CLA and is responsible
for them.

## Development

Requirements: Go (version from `go.mod`; the `go` command downloads it automatically) and, for the
native macOS UI, Xcode command line tools.

```bash
make run        # native macOS app from the terminal
make headless   # prints a URL that opens the UI in your browser (on Windows: k8s-buddy --headless --open)
make app        # builds dist/k8s-buddy.app
make test       # go test ./...
make vet        # go vet ./...
```

A build that isn't a release has a yellow DEV pin on the buddy. Start it with its own `--data-dir DIR` and it
runs next to the k8s-buddy you have installed, with its own settings.

The web UI is plain ES modules in `internal/server/web/`, embedded into the binary, so there's no build
step. Before sending a change, check every module parses. Read them as modules from stdin: a plain
`node --check file.js` doesn't parse the file as a module and lets syntax errors through.

```bash
for f in internal/server/web/*.js; do node --check --input-type=module < "$f" || echo "$f"; done
```

The UI is rendered with [Preact](https://preactjs.com) and [htm](https://github.com/developit/htm)
templates. Import `html`, `mount` and `mountScreen` from `ui.js`, and the shared page head, scope chip
and pickers from `components.js`. The libraries are vendored in `web/vendor/` (see its README), so there
is still no build step. Text in an `html` template is escaped for you.
Nothing builds HTML from strings. The one `Island` from `components.js` holds the Exposure map, whose
galaxy is a canvas painted every frame; everything around it is Preact too. Popovers and dialogs
render into `<body>` with `Layer` from `ui.js`.

### Test against a throwaway cluster

Please don't develop against clusters you care about. `testdata/demo/` holds deliberately broken
workloads that trigger the detectors and doctor checks. See *Testing against a throwaway cluster* in the
[README](README.md) for a k3s-in-Docker setup.

## Ground rules

- **Monitoring stays read-only.** Detectors and doctor checks only list and watch. Anything that changes
  a cluster goes through the console, which asks the user to confirm.
- **Never retain secret values.** Secrets are redacted as they're received; keep it that way.
- **Keep the core portable.** Only the `internal/ui/wails_<system>` files are specific to one
  system; CI builds and tests on macOS, Windows and Linux.
- **Alerts should say why.** Prefer a specific cause and a next step over a generic symptom, and dedupe
  per workload rather than per pod.
- Add a unit test for new detectors and checks (see `internal/monitor/*_test.go` for fake listers).

## Pull requests

1. Fork, branch from `main`, keep the change focused.
2. `go vet ./...` and `go test ./...` pass, and you've signed the CLA.
3. Describe what you changed and how you tested it; screenshots help for UI changes.

Each push to a pull request runs the quick checks on Linux only (vet, tests, the web UI's scripts,
build). The macOS and Windows builds, the Windows installer and the Windows and Linux UI smoke tests
run once the pull request has the `full-ci` label, or when a maintainer runs the `ci`,
`Windows UI smoke test` and `Linux UI smoke test` workflows by hand on the branch. They must pass before it merges, and they
run again on `main`.
