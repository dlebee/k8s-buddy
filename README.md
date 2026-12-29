# k8s-buddy

[![M8ven Score](https://m8ven.ai/badge/mcp/dlebee/k8s-buddy)](https://m8ven.ai/mcp/dlebee/k8s-buddy?s=readme)

A little floating friend that watches **every Kubernetes context in your kubeconfig** while you work, and nudges you when something needs a look.

**Website:** [dlebee.github.io/k8s-buddy-site](https://dlebee.github.io/k8s-buddy-site/) — screenshots, what it watches, and downloads.

- **Floating buddy** — sits on top of your windows, bounces and shows a count when something new breaks. Click it for the alert history; drag it anywhere; right-click for the menu. Settings → Buddy makes it Large (default), Medium (75%) or Small (50%).
- **Menu bar icon** (a tray icon on Windows) — `⎈ 3` style count, overview, settings, show/hide the buddy. On Windows the count is in the icon's tooltip. On a Mac, if macOS hides the icon (behind the notch when the menu bar is full, or switched off in System Settings → Menu Bar), k8s-buddy shows in the Dock until the icon is back; click the Dock icon for the overview.
- **Display size** — Settings → Appearance makes the overview, its drawers and the alert panel smaller or larger (67% to 200%); the buddy keeps its own size. On Windows, 100% follows the scale set in Windows' display settings, like other apps; the pages use Segoe UI and Cascadia Mono.
- **Multi-cluster overview** — health of all your clusters at a glance. The **Clusters** list has a row per cluster with its node count, node pools (`system ×2, user ×3`), version, pods, and CPU and memory used against allocatable across all nodes; open one for the totals, capacity and every node grouped by pool. The **Nodes** list shows a node's kernel when you point at its OS image, and has a Kernel column you can turn on under Columns.
- **Resources** — browse workloads, networking, storage (PVCs, PVs, storage classes), config (ConfigMaps, Secrets — values never loaded), access (service accounts, roles, cluster roles and their bindings), Helm releases, nodes, events and **any custom resource** across all clusters. Sort a list by clicking a column's title, drag the title to move the column and its right edge to resize it, and leave out statuses you don't want to see (finished CronJob pods, say): each list remembers its setup. **ReplicaSets** are read only when you open their list or the ReplicaSets tab of a Deployment, which shows its revisions with their images; the list leaves out the empty ones a Deployment keeps to roll back to, until you turn them on under Status. In the list of **clusters**, the button in front of a name shows its nodes right under it. Search takes several words, `*` for any text (`web-*`), a column to look in (`name:web`, `ns:shop`, `cluster:prod`, `node:pool-a`) and `-` to leave matches out (`-status:completed`); a cluster's name only counts with `cluster:`. **Clear filters** next to the tag, cluster and namespace pickers turns every filter off at once (on Resources also the search, Only problems and hidden statuses; on Alerts the severity and search); it shows only while something is filtered. Every object, alert and doctor finding opens with `kubectl describe` output, YAML and a built-in **console** to run the suggested commands. The describe and YAML text is **searchable**: matches are highlighted, Enter and Shift+Enter step through them, and Cmd/Ctrl+F jumps to the search box. Pods and workloads show **requests vs limits vs live usage** (from the metrics API) and stream **logs** — one container, or every pod of a Deployment/StatefulSet/DaemonSet merged with a colour per pod — including a container's **previous run** after a crash. An **Events** tab lists every event about a pod or workload, Normal ones too. The **Last start** column says when a pod's containers last started, next to its restarts: a crash, an OOM kill or a node reboot restarts them without changing the age. Quick actions: **delete a pod** and **scale** a Deployment or StatefulSet, each asking first. CronJobs explain their schedule in plain English with the next five runs in your time and UTC. Helm releases show their **chart, chart version and images**, read from the labels and pod specs of the objects they deployed (Helm's release records are never decoded).
- **Exposure map** — what each cluster exposes and where the traffic lands: entry points (ingress controllers, **Gateway API gateways**, LoadBalancers, NodePorts) → Ingresses / HTTPRoutes / GRPCRoutes → services → workloads → pods, as a zoomable galaxy or a left-to-right flow. Services that lead nowhere are drawn in red.
- **Upgrading k8s** — watch a cluster being upgraded; the upgrade itself you start where you always do. The **Upgrading** tab shows, all at once, only the clusters where a node is being drained or replaced (the sidebar counts them), or where an upgrade stopped halfway: a progress bar that counts pod moves rather than nodes (an estimate that includes the pods likely to move more than once, because they land on a node still to be upgraded), each node's progress by pool and zone, the pods that had to move with where they went and how long they took to be ready, and every ingress controller and Gateway API gateway with its ready pods, the fewest it had during the upgrade and any time it had none. Switch it to **Galaxy**, which fills the window, to watch it move: all the clusters being upgraded are in one sky, each with its worker nodes from top to bottom, the pods on them by name, and a block per node for how many are upgraded and still to go. The extra node some providers, like AKS, add for the upgrade is labelled as the surge node. A node that is removed for a moment to come back with the new version or node image, as AKS does, isn't shown until it is back, but still counts as **being replaced**. Pods that leave are orange, pods that start on their new node yellow, and the ones no node takes wait in a red box. They fly from the node being drained to their new one, and a line between the two names the workloads that moved. On the left is the way in from outside: ingress controllers and gateways lead to their ingresses, shown by URL, and through them to pods, load balancers, shown by their DNS name (from external-dns or an Azure DNS label) or else their IP, lead straight to pods, and what has no ready pod behind it turns red. The lines show where a request could go, from addresses and pod readiness. For nginx ingress controllers (ingress-nginx and NGINX's own) Galaxy also shows how many requests failed with a 5xx in the last 5 minutes, per controller and, where the log names the service, per ingress; click one to see the failing requests and what nginx wrote about them in the side view. That is read from the controllers' own logs while Galaxy is open and kept in memory only, without client addresses or query strings. When a controller writes no access log k8s-buddy can read, it says so. A pod in a crash loop, or one that can't pull its image, is red and says so; click it for its details. Zoom with the buttons, by pinching or by scrolling, and drag to move. The view then stays pinned while nodes come and go. **What happened** opens a short list, including when a service behind an ingress lost its last ready pod and how long that took. Once every node is on the new version it says **Finishing** while moved pods are still starting or a spare node is being removed, then **Complete**, and leaves the view after 10 quiet minutes. **Mark completed** takes a cluster out sooner; nothing changes in the cluster, and it comes back when another node is drained, joins or changes version, or with **Show again**. Both views name the Deployments, StatefulSets and DaemonSets that don't have all the ready pods they ask for, or are still rolling out, whether or not the upgrade is why. In the **Simulate** tab you pick a cluster and see what draining each node would do to the pods running now, by the scheduler's own rules. It warns when the upgrade may get stuck: a disruption budget that never allows an eviction, or a disk that exists in one zone (LRS, EBS, a zonal disk) when no other node there can take its pod and its node pool spans several zones. In a pool fixed to that zone, it only says the pod is down until the new node is there. A budget that is just waiting for a pod that is still starting is shown as on hold, with that pod's name, not as stuck. The Upgrading tab has no predictions other than the progress estimate: it only names the budgets that are holding up a drain right now. It is a prediction from the current state, judged from pods, budgets, disks and addresses. k8s-buddy sends no traffic of its own. What happened is kept until k8s-buddy restarts.
- **Usage history** — node, pod and container CPU/memory recorded once a minute into a local SQLite file (14 days by default, adjustable or off in Settings), graphed in the node, pod and workload drawers. Every 1-minute reading is kept for 6 hours, then 5-minute buckets to 2 days, then 15-minute buckets, each with its exact median, min and max, packed into compact blocks (about 35 MB for 14 days of ~2,000 series).
- **Resource Quotas Optimizer** — suggested requests and limits for every container from its recorded usage: requests from its typical (median) use, limits from its highest use, each with headroom. Flags limits below real use (OOM/throttling risk), missing requests/limits and over-provisioned requests, with a ready `kubectl set resources` command. Only time k8s-buddy was running counts (gaps are skipped); it warns until 7 days are recorded.
- **Cost** (beta) — pick clusters, or cluster tags (studied clusters must carry all of them), and get up to 10 scenarios for removing worker nodes by moving their replicas onto other worker nodes, in the same cluster or another studied one. Each is simulated on the pods running now — requests with headroom, memory limits, node selectors/affinity/taints and each VM's disk-attach limit — and shows exactly which pods move where. A simulation only; savings are **estimates** from public list prices (Azure, Linode).
- **Cluster tags** — your own local tags (never written to the kubeconfig) to filter clusters and group them for cost suggestions.
- **Log collection** (off by default) — follows the logs of every pod in the namespaces you pick per cluster (one stream per container) and keeps them in a local SQLite file only your user can read, for 7 days by default (1–90, and never more than 2 GB). Search them under Collected logs, or through the MCP server. Delete them all from Settings at any time. Nothing is sent anywhere.
- **MCP server** (off by default) — lets AI tools on your computer (Claude Code, Cursor, …) ask what k8s-buddy knows: clusters, alerts, resources, Doctor findings, usage, quotas, spikes and collected logs. Turn it on in Settings: it listens on `127.0.0.1` only, every request needs your key (`Authorization: Bearer <key>`, any prefix works), and it is read-only — nothing that changes a cluster, and never Secret values or Helm values. Settings shows the ready-to-paste `claude mcp add` line. An app on this computer can also pair instead of you pasting a key: `POST http://127.0.0.1:7411/mcp/pair` with `Content-Type: application/json` and `{"app": "<its name>"}`. k8s-buddy lists the request with its other notifications — Needs a look, Alerts, the menu bar panel, and the counts on the sidebar, menu bar and buddy — with Approve / Deny and the time left; on Approve it creates a key for that app alone and answers `200 {"key": "kbp_…", "app": "<name>"}`, and the MCP endpoint accepts it like your own key. Deny or no answer within 2 minutes gives `403`. One request waits at a time (`409` otherwise), three turned down in a row pause pairing for 10 minutes (`429`), and web pages can't pair (a request with an `Origin` header is refused). Settings → MCP lists them with when they paired, when they last used their key and a short fingerprint of it (never the key); Unpair takes back that app's key only, and a new key of your own doesn't affect them.
- **Doctor** — an on-demand checkup for things that are quietly wrong (dangling services and ingresses, PDBs that block upgrades, orphaned volumes, …).

Monitoring is read-only: it only lists and watches. The only changes it makes are the ones you click (delete a pod, scale) after confirming. The console runs `kubectl`, `helm` and `cmctl` directly (no shell, no pipes, no interactive commands) with your kubeconfig, and asks before anything that changes a cluster.

## What it watches

| Signal | How |
| --- | --- |
| CrashLoopBackOff, ImagePullBackOff, CreateContainerConfigError, … | pod container waiting state, grouped per workload |
| Container restarts (incl. OOMKilled) | restart count increases, grouped per workload/container |
| Pods unschedulable for > 5m | `PodScheduled=False/Unschedulable` |
| PVC stuck `Pending` (> 2m) or `Lost` | PVC phase |
| `LoadBalancer` service without external IP (> 3m) | service status |
| Node `NotReady`, Memory/Disk/PID pressure, cordoned | node conditions |
| Node pool rolling to a new kubelet version / OS image | new values per pool, mixed versions per pool |
| Control plane upgrade | `/version` polled every 15m |
| Kubernetes version near or past end-of-life | control plane minor vs [endoflife.date](https://endoflife.date/kubernetes) (fetched once a day, cached; no cluster data is sent) |
| Selected warning events | FailedMount, FailedAttachVolume, Evicted, SystemOOM, BackoffLimitExceeded, SyncLoadBalancerFailed, … |
| Cluster unreachable | connection / auth failures |
| Scheduled VM maintenance (freeze / reboot / redeploy) | node-problem-detector events (AKS and others) |
| Repeated readiness / liveness probe failures | `Unhealthy` events (3+ failures) |
| cert-manager: certificate **not renewing on time**, expired, not ready; issuer not ready | Certificate / Issuer / ClusterIssuer status |
| Helm release failed or stuck in `pending-*` | Helm release secrets' labels (payload never read) |
| Ingress never got an address | ingress status (wrong class, controller down, or ignored by NGINX — with the reason) |

Alerts are deduplicated, state-based ones resolve on their own when the condition clears, and you can **snooze** any alert (default 4h) or **mute** it for 1, 7, 30, 90 or any number of days up to a year, or for good, with an optional reason. When a mute ends and the problem is still there, the alert is listed and counted again. The Alerts page hides snoozed alerts until the snooze ends; turn on **Show snoozed** to list them too. **Show muted** lists the muted problems that are still going on, with a button to unmute each one. Muted alerts are never counted and never notify you.

## Doctor checks

Services with no pods · ingresses pointing at missing services/ports or empty services · ingresses using a missing IngressClass · Gateway API gateways that aren't accepted/programmed or use a missing GatewayClass · routes that aren't accepted, attach to a missing gateway, or send traffic to a missing service, port or empty service · NGINX mergeable ingresses that are silently ignored (minions without a master, empty masters, hosts claimed twice — this also catches cert-manager HTTP-01 solvers that can never succeed) · disruption budgets that never let a node drain finish (every pod must stay up, or a rule ties their pods to one node; system namespaces are left out, and so are pods that can't move only because the cluster has a single worker node) · HPAs targeting missing workloads · Released/Failed PersistentVolumes · bound PVCs no pod mounts · leftover failed/evicted pods · pods without a controller · nodes whose kernel has a flaw attackers are known to use, once their Linux distribution has released a fixed one.

The kernel check compares each node's exact kernel with the version its distribution fixed the flaw in, so fixes backported to older kernels count as fixed. It uses CISA's [list of exploited flaws](https://www.cisa.gov/known-exploited-vulnerabilities-catalog) and [OSV](https://osv.dev), downloaded at most once a day; no cluster data is sent. It can judge Ubuntu, and Debian from 13 on; other systems aren't checked.

A finding you're leaving as it is on purpose (say, an unused claim kept so a workload can scale back up quickly) can be **ignored** for good or **snoozed** for 1, 7, 30, 90 or any number of days, each with an optional note saying why — from its row on the Doctor page or from the finding's drawer. It then stops showing and counting: the Doctor page, the sidebar, the menu bar panel and the buddy's badge leave it out. The **Ignored and snoozed** list on the Doctor page shows each one with who acknowledged it and when, the note, and when a snooze ends, with **Un-ignore** / **End snooze**. A snoozed finding comes back by itself when the snooze ends. A finding is known by its cluster, check and object (kind, namespace, name), so it stays acknowledged across checkups and restarts; the same object turning up under another check is a new finding. Acknowledgements are kept with the app's settings on this computer; nothing changes on the cluster. For AI tools, the MCP `get_doctor_report` tool lists them apart from the findings, each with its state (ignored, or snoozed until when), the note, who and when, and `list_acknowledged_findings` lists just them, by cluster and state.

## Updates

k8s-buddy asks GitHub once an hour whether a newer release is out (Settings → Updates turns that off) and
says so in the alert panel and in Settings. Nothing is downloaded or installed until you press **Update
now**. It then downloads this computer's file from the release, checks it, installs it and starts again.
Your settings and history stay.

- **What it checks:** the file's SHA-256 against the one GitHub lists for it and, on macOS and Windows, that
  k8s-buddy's developer signed it. It also starts the new program once to see that it runs here (not with
  the Windows installer). If anything is off, the version you have stays.
- **Windows:** installed with the MSI, the new one is installed the same way, and Windows asks for
  permission. If you say no, the version you have starts again. Unpacked from the zip, the program is
  replaced where it is.
- **macOS:** the app is replaced where it is. Run from the disk image, it asks you to move it to
  Applications first.
- **Linux:** the program is replaced where it is.

Where k8s-buddy may not change its own folder (`/usr/local/bin`, say), it tells you and shows only
**Download**, to install it yourself.

## Install / run (macOS)

Requires Go 1.27+ and Xcode command line tools.

```bash
make app            # builds dist/k8s-buddy.app (menu bar app, no Dock icon)
open dist/k8s-buddy.app
```

Or run from a terminal:

```bash
make run            # native UI
make headless       # no native UI; prints a URL to open the UI in a browser (on Windows: k8s-buddy --headless --open)
```

Flags: `--kubeconfig PATH`, `--data-dir DIR`, `--headless`, `-v`.

A kubeconfig path, from the flag or from **Settings**, may start with `~` or use `$HOME` and other environment variables: k8s-buddy expands them when it saves the path, and Settings shows the file it reads.

Settings and history live in `~/Library/Application Support/k8s-buddy/`. Stale contexts you want to keep in your kubeconfig can be unchecked in **Settings**.

Kubeconfigs change: you pick another file, a tool rewrites it with fresh credentials, a context is renamed. k8s-buddy reads it again every 30 seconds and keeps up:

- **A context that leaves the kubeconfig** stays on the overview for 30 minutes, marked "Not in your kubeconfig", still watched with the details it had and with its alerts. If it comes back in that time, nothing restarts and nothing notifies again. After that it's let go.
- **What you set for a context** (unchecked, muted alerts and OOM kills, ignored Doctor findings, tags, log namespaces) is kept for 90 days after it leaves, so switching to another kubeconfig and back loses nothing.
- **The same context with a new server address or credentials** reconnects with them and keeps its alerts; the ones that are gone clear once it has synced.
- **The same cluster under another context name** is recognised by the UID of its `kube-system` namespace, which stays the same however you reach the cluster. When a context leaves and another one leads to the same cluster, its settings, alerts, usage history and collected logs move to the new name, and back again if the old name returns. k8s-buddy remembers which kubeconfig entry led to which cluster, so a returning entry is recognised before it connects, and when its account may not read `kube-system`. Two contexts in the kubeconfig at once for one cluster (an admin and a read-only one) stay separate.

Kubeconfig exec plugins (`az`/`kubelogin`, `aws`, `gke-gcloud-auth-plugin`, `doctl`, …) work when launched from Finder too: the app borrows your login shell's `PATH`.

### Windows

The installer (MSI) or the zip from the releases runs the same app: the floating buddy, the alert
panel, the overview window and a tray icon with the same menu (click it for the alerts, right-click
for the menu). The windows are WebView2, which Windows 11 and up-to-date Windows 10 already have;
without the WebView2 runtime k8s-buddy says so, offers Microsoft's download page and quits (it
doesn't open in a browser instead). Closing the
overview keeps k8s-buddy running in the tray; quit from the tray icon's menu. Settings and history
live in `%AppData%\k8s-buddy\`, with the app's log, `k8s-buddy.log`: it starts over past 5 MB, keeps
the previous one as `k8s-buddy.log.1`, and never records the app's access token.

### Linux

The tarball from the releases (or `make run`) shows the floating buddy, the alert panel, the overview
window and a tray icon with the same menu. It needs GTK 4 and WebKitGTK 6.0, which current desktops have
or can install: `libgtk-4-1 libwebkitgtk-6.0-4` on Debian and Ubuntu, `gtk4 webkitgtk6.0` on Fedora,
`gtk4 webkitgtk-6.0` on Arch. The buddy uses X11, also on a Wayland desktop (through XWayland): Wayland
doesn't let an app place its own windows. Without XWayland there is no buddy, only the panel, the
overview and the tray icon; GNOME shows tray icons with its AppIndicator extension.

Ubuntu 24.04 lets a program start the sandbox its windows run in only when it has an AppArmor profile
(26.04 already has one that covers k8s-buddy). Without it k8s-buddy offers to add one when it starts:
Ubuntu asks for an administrator's password, and k8s-buddy starts over with its windows. Until then it
opens in the browser and prints the command (with `sudo`) that does the same. The profile
(`/etc/apparmor.d/k8s-buddy`) names the program's location, so k8s-buddy asks again after you move it.

Without a desktop session or those libraries k8s-buddy runs as with `--headless`: it logs the address to
open in a browser. The released binary needs glibc; on Alpine, build it yourself with a plain
`CGO_ENABLED=0 go build ./cmd/k8s-buddy` (no windows of its own). Settings and history live in
`~/.config/k8s-buddy/`.

## Releases

Push a version tag and the [release workflow](.github/workflows/release.yml) does the rest:

```bash
git tag v0.2.0 && git push origin v0.2.0
```

It publishes a signed and notarized macOS DMG (universal), Windows zips signed with Azure Trusted Signing,
Linux tarballs and `SHA256SUMS.txt`. Tags with a suffix (`v0.3.0-rc.1`) become pre-releases.

The macOS part is tested, built and signed on the project owner's own Mac, a runner labeled
`k8s-buddy-release`. It refuses every job but this one from a `v*` tag, so never use that label in another
workflow. A fork needs a runner of its own there, or `macos-latest`.

Signing setup (maintainers): repository variables hold the non-secret IDs (`AC_TEAM_ID`,
`MACOS_SIGNING_IDENTITY`, `AZURE_*`); `packaging/macos/set-signing-secrets.sh` stores the Developer ID
certificate and notarization credentials as secrets; Windows signs through OIDC from the `release`
environment, trusted by a federated credential on the Entra app. Any signing step whose secrets are
missing is skipped, so unsigned releases still build.

## Testing against a throwaway cluster

`testdata/demo/` contains deliberately broken workloads that trip every detector and doctor check:

```bash
docker run -d --name k8s-buddy-k3s --privileged -p 127.0.0.1:16443:6443 rancher/k3s:v1.33.5-k3s1 server --tls-san 127.0.0.1
docker exec k8s-buddy-k3s cat /etc/rancher/k3s/k3s.yaml | sed 's/6443/16443/' > /tmp/k3s.yaml
KUBECONFIG=/tmp/k3s.yaml kubectl apply -f testdata/demo/broken.yaml
./bin/k8s-buddy --headless --kubeconfig /tmp/k3s.yaml --data-dir /tmp/buddy-demo
```

## How it works

```
kubeconfig ─▶ manager ─▶ one monitor per context (client-go informers + /version poll)
                              │ detectors (state sweeps every 20s + event handlers)
                              ▼
                        alert store (dedupe, snooze, mute, filters, history on disk)
                              │
            127.0.0.1 HTTP API + SSE (random port, per-launch token)
                              │
  native shell (Wails: WKWebView, WebView2 or WebKitGTK): buddy · alert panel · overview · menu bar/tray
```

- `internal/monitor` — informers, detectors, resources, doctor
- `internal/alert` — store and the `Filter` interface
- `internal/server` — local API and the embedded web UI
- `internal/ui` — the native shell on [Wails](https://wails.io) (`native_wails.go`), what each system needs beyond it (`wails_darwin.*`, `wails_windows.go`, `wails_linux.go`) and a headless fallback

## Roadmap

- **Bring your own model**: the `alert.Filter` interface is where an LLM can review deterministic alerts and drop noisy false alarms before they nudge you.
- Launch at login, notifications, more doctor checks, custom rules.

## Contributing

Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md). First-time contributors sign a
short [CLA](CLA.md) by posting a comment on their pull request.

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).
