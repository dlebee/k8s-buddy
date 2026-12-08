# Notes for coding agents

This repository is public. See [CONTRIBUTING.md](CONTRIBUTING.md) for how to build, test and send changes.

## Never copy real cluster data into the repo

k8s-buddy is often developed while connected to real clusters. Nothing from them may end up in a
tracked file: code, tests, comments, testdata, docs, screenshots or commit messages.

That includes cluster and context names, namespaces, workload/ingress/service/Helm release names,
hostnames and domains, IP addresses, node and VM names, cloud subscription/tenant/resource group IDs,
company, product or customer names, and usage numbers lifted from a live cluster.

When a bug was found on a real cluster, reproduce it with made-up data:

- Names: generic ones (`shop`, `api`, `web`, `store`, `db`, `a`, `b`) or the demo namespace `buddy-demo`.
- Hosts: `*.example.com` or `*.buddy.test`.
- IPs: documentation ranges (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`) or `10.0.0.x`.
- Comments describe the scenario ("master shadowed by an older plain ingress"), not where it came
  from ("the case from our cluster").

Before committing, check the diff for anything that came from `kubectl` output, logs or the running
app, and replace it.

## How we work

This is how changes have been made so far. Follow it unless the maintainer says otherwise.

### Scope

- Fix the real problem that was reported. Don't add options, settings or features nobody asked for.
- Changes from the maintainer go straight to `main` as focused commits. Outside contributions come in
  as pull requests.
- A user-visible change also updates the README section that describes it.

### Code

- Monitoring stays read-only (see CONTRIBUTING). The few actions that change a cluster (delete a pod,
  scale) always ask first with `askDialog` from `common.js`. Never use `window.confirm`: the Mac app's
  web view doesn't show it.
- UI text and comments say what happens and why, in plain language. Comments describe the scenario,
  not where a bug was seen.
- Every new detector, check or parser gets a unit test with made-up data.

### Verify before saying it works

"Done" means you watched it work, not that it compiles.

1. Run `go vet ./...`, `go test ./...` and the `node --check` step from CONTRIBUTING.
2. Reproduce on a throwaway k3s cluster (see the README), never on a real one. Use made-up names like
   `buddy-demo`, `web` and `shop`.
3. Run a private instance so your settings and real clusters stay out of it:
   `k8s-buddy --headless --data-dir <tmp> --kubeconfig <throwaway kubeconfig>`. Drive the UI in a
   browser, through the page and the API, and check both the happy path and the failure paths: a
   request that fails, the object gone, access denied, clicks while something is loading.
4. Remove the test containers, kubeconfigs and data dirs you created. Remove only what you created.
5. Rebuild and relaunch the app so the maintainer can try it: `make app`, quit k8s-buddy, then
   `open dist/k8s-buddy.app`.

### Reviewing pull requests

- Review the diff for real bugs: what input, timing or state makes each changed line wrong? Also read
  the code that calls it.
- When a contributor's PR needs fixes, don't rewrite their commit. Branch from it, add a hardening
  commit on top, test it as above, and open a new PR that says what was fixed and how it was tested.
  Close the original with a comment that thanks them and links the new PR. The contributor keeps
  credit for their commit, and the release notes thank them.

### Hardening before a release

Before tagging, run a hardening review of everything since the last tag
(`git diff <last tag>..main`). Ideally use Claude Mythos; otherwise use the strongest model you
have. Look for:

- failure paths, races and stale async results;
- anything that could leak a secret value or touch a cluster without asking;
- UI state a refresh or re-render could throw away.

Fix what it finds, verify the fixes the same way as above, and only then release.

### Releasing

The maintainer decides when to release. Don't push a tag without their OK.

1. Wait for CI and vulncheck to pass on the exact commit you're tagging
   (`gh run list --commit <full sha>`).
2. Versions continue the `v0.1.x` series. The old `v0.2.0` and `v0.2.1` tags are stray tags with no
   releases: ignore them, and never delete or move a tag.
3. Tag the commit and push the tag (`git tag -a v0.1.N -m "k8s-buddy 0.1.N"`), then watch the
   `release` workflow until every job passes.
4. Write the release notes by hand, then add them with `gh release edit v0.1.N --notes-file <file>`.
   - Say what changed for the user and why, under short headings.
   - Don't paste the commit list.
   - Thank contributors by GitHub handle.
   - Include no cluster data.
5. Check the Mac download:
   - the DMG matches `SHA256SUMS.txt`;
   - `spctl` accepts the DMG and the app inside it as "Notarized Developer ID";
   - `k8s-buddy --version` prints the new version.

### Commits

- Use a headline written as "Area: what changed for the user", for example
  "Helm releases: without access to Helm's secrets, Updated shows the last helm upgrade". Follow it
  with a short body saying why.
- End with the `Co-Authored-By:` line for the model that helped.
- Don't commit stray local files: screenshots, notes, settings.

### Secrets and private data

- Never read the app's real `settings.json`: it holds the MCP key.
- Never print or copy Secret values, Helm values or real pod logs. Verify with made-up data instead.
- Never type a password or token for the maintainer. Tokens for your own throwaway test cluster are
  fine.
