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

This is how changes have been made so far. Follow it unless the project owner says otherwise.

### Scope

- Fix the real problem that was reported. Don't add options, settings or features nobody asked for.
- Every change goes through a pull request: branch from `main`, keep it focused, and wait for CI and
  a review before it merges. Only the project owner (dlebee) pushes to `main` directly. Maintainers and
  their agents never do.
- Work for the next release goes on one branch named `release/<next version>` (for example
  `release/0.3.17`), created from `main` once the previous version is out. Its single pull request holds
  everything that's up next, one commit per topic, so the whole version can be tested at once. Add the
  `full-ci` label when its features are finished.
- A push to a pull request runs only the quick Linux checks. Before it merges, add the `full-ci` label
  (or run the `ci`, `Update now`, `Windows UI smoke test` and `Linux UI smoke test` workflows by hand on the branch) and wait for the
  macOS and Windows jobs too.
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
2. Test on a local throwaway cluster, never on a real one: k3s in Docker (see the README) or
   minikube. Anything a feature needs, you create there with made-up data:
   - deployments, ingresses and Helm releases;
   - mocked CRDs and custom resources (a small CRD plus a few objects of it);
   - restricted service accounts, to test what a user without access sees.

   Use names like `buddy-demo`, `web`, `shop` and `widgets.example.com`. Don't copy kubectl output,
   logs, names or screenshots from a real cluster into the repo, a PR, a commit message or release
   notes (see the rule at the top of this file).
3. Run a private instance so your settings and real clusters stay out of it:
   `k8s-buddy --headless --data-dir <tmp> --kubeconfig <throwaway kubeconfig>`. Drive the UI in a
   browser, through the page and the API, and check both the happy path and the failure paths: a
   request that fails, the object gone, access denied, clicks while something is loading.
4. Remove the test containers, kubeconfigs and data dirs you created. Remove only what you created.
5. Rebuild and relaunch the app so the person you work with can try it: `make app`, quit k8s-buddy, then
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

The project owner decides when to release. Never push a tag without their OK.

1. Wait for CI and vulncheck to pass on the exact commit you're tagging
   (`gh run list --commit <full sha>`).
   A Mac job that GitHub cancelled because no machine was free doesn't hold the tag: the release runs the
   Mac tests itself. A Mac job that failed does.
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

- Don't fetch Secret values until someone clicks Reveal. In the app, lists, summaries, the YAML tab,
  Doctor checks and MCP tools show a Secret's keys only. The value of one key is fetched only when
  the user clicks Reveal on it (a POST to `/api/secret/reveal`, never a GET or a link), and it isn't kept. Helm values (Helm stores them in Secrets) are the
  same: load them only when the user asks to see them.
- As an agent, don't query Secrets on a cluster yourself: no `kubectl get secret -o yaml`, no
  `describe` that dumps data, no Helm `get values`. Ask the person you work with to look if a value
  really matters.
- Never read the app's real `settings.json`: it holds the MCP key.
- Never print or copy Secret values, Helm values or real pod logs. Verify with made-up data instead.
- Never type a password or token for the person you work with. Tokens for your own throwaway test
  cluster are fine.
